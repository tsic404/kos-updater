// Package updater_test drives the kos-updater product through its declared
// pages and its package artifact. The world below is in-process: a fake dynamic
// client for the kernel objects, the kernel's own install evaluation, an
// in-memory artifact store, and an injected preflight record source. Nothing
// here reaches a network, a device or a database.
package updater_test

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/identity"
	"github.com/tsic404/kosd/pkg/pages"
	pagescluster "github.com/tsic404/kosd/pkg/pages/cluster"
	"github.com/tsic404/kosd/pkg/upgrade"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// Clock is the moment a case reads at unless the case moves it.
var Clock = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// Owner is the account the cases read with.
var Owner = identity.Session{Username: "owner", Role: write.RoleOwner}

// Member is a signed-in account with the Member role.
var Member = identity.Session{Username: "member", Role: write.RoleMember}

// Guest is a signed-in account with the Guest role.
var Guest = identity.Session{Username: "guest", Role: write.RoleGuest}

// World is one cluster with the components installed into it.
type World struct {
	// Cluster is the object set the page sources read.
	Cluster dynamic.Interface
	// Artifacts serves the packages the installed components name; nil models a
	// distribution that exposes no package source.
	Artifacts extension.ArtifactSource
	// Registry is the contribution projection the install produced.
	Registry *extension.Registry
	// RecordSource is the control-plane preflight record source the page reads;
	// nil models a control plane with no record source wired.
	RecordSource updater.Preflights
	// ReadNow is the moment the product's reads observe; nil reads Clock.
	ReadNow func() time.Time
	// ShellNow is the moment the shell judges freshness by; nil reads Clock.
	ShellNow func() time.Time
}

// NewWorld builds an empty cluster with no installed component.
func NewWorld(t *testing.T) *World {
	t.Helper()
	return &World{Cluster: objectSet(t), Artifacts: extension.MemoryArtifacts{}}
}

// Install evaluates the install requests with the kernel's own rules, replaces
// the installed components with the outcome, and keeps the packages the
// components name available to the page.
func (w *World) Install(t *testing.T, requests ...extension.Request) {
	t.Helper()
	assessment := extension.Evaluate(requests)
	resource := kernelResource(t, "SystemComponent")

	existing, err := w.Cluster.Resource(resource).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list the installed components: %v", err)
	}
	for index := range existing.Items {
		name := existing.Items[index].GetName()
		if err := w.Cluster.Resource(resource).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
			t.Fatalf("clear component %q: %v", name, err)
		}
	}

	byName := make(map[string]extension.Request, len(requests))
	artifacts := extension.MemoryArtifacts{}
	for _, request := range requests {
		byName[request.Name] = request
		if request.Package != nil {
			artifacts[request.Package.Reference] = request.Package.Content
		}
	}
	for _, result := range assessment.Components {
		request, known := byName[result.Name]
		if !known {
			t.Fatalf("the install evaluation named unknown component %q", result.Name)
		}
		create(t, w.Cluster, resource, componentObject(t, request, result))
	}

	w.Registry = assessment.Registry
	w.Artifacts = artifacts
}

// PageShell wires the page shell over this world's contributions and readers.
func (w *World) PageShell(t *testing.T) *pages.Service {
	t.Helper()
	readings := &updater.Readings{
		Dynamic:   w.Cluster,
		Artifacts: w.Artifacts,
		Now:       w.readClock(),
	}
	readings.Preflights = w.RecordSource
	return pages.New(w.Registry, pages.Config{
		Readings: pages.Router{updater.Identifier: readings},
		Now:      w.shellClock(),
	})
}

// readClock is the clock the product's reads stamp values with.
func (w *World) readClock() func() time.Time {
	if w.ReadNow != nil {
		return w.ReadNow
	}
	return func() time.Time { return Clock }
}

// shellClock is the clock the shell measures freshness against.
func (w *World) shellClock() func() time.Time {
	if w.ShellNow != nil {
		return w.ShellNow
	}
	return func() time.Time { return Clock }
}

// StaticRecords serves a fixed record list, or a fixed failure, as the
// control-plane record source.
type StaticRecords struct {
	// Served is what the source returns.
	Served []upgrade.Record
	// Failure is returned instead of Served when set.
	Failure error
}

// Records implements updater.Preflights.
func (s *StaticRecords) Records(context.Context) ([]upgrade.Record, error) {
	if s.Failure != nil {
		return nil, s.Failure
	}
	return s.Served, nil
}

// AdvancingRecords serves one record per read, so a case can tell how many times
// one page read asked for the newest record. Two calls for one page read are two
// snapshots, which is what C-4 and C-5 forbid.
type AdvancingRecords struct {
	// Served is what each successive read returns; a read past the end returns
	// the last entry.
	Served []upgrade.Record
	// Calls counts the reads the page made.
	Calls int
}

// Records implements updater.Preflights.
func (r *AdvancingRecords) Records(context.Context) ([]upgrade.Record, error) {
	index := r.Calls
	r.Calls++
	if index >= len(r.Served) {
		index = len(r.Served) - 1
	}
	if index < 0 {
		return nil, nil
	}
	return []upgrade.Record{r.Served[index]}, nil
}

// IdentityRecords serves one record per page read and records the read identity
// each read saw. Every reader's first record request waits for all of them, so
// the reads overlap at the record item even when the case starts them by hand.
type IdentityRecords struct {
	// Readers is how many page reads the case starts at once; the barrier waits
	// for that many first reads. Zero waits for as many as Served holds.
	Readers int
	// Served are the records those reads receive, in arrival order. A read past
	// the end repeats the last entry.
	Served []upgrade.Record

	mu       sync.Mutex
	calls    int
	arrived  int
	gate     chan struct{}
	observed []IdentityObservation
}

// IdentityObservation is one record read as the source saw it.
type IdentityObservation struct {
	// ID is the page read identity the shell handed the reader.
	ID pages.ReadID
	// Live is whether the shell reported that read as still running.
	Live bool
	// Record is what this call served.
	Record upgrade.Record
}

// Records implements updater.Preflights.
func (r *IdentityRecords) Records(ctx context.Context) ([]upgrade.Record, error) {
	id, live := pages.ReadIdentity(ctx)
	r.mu.Lock()
	index := r.calls
	r.calls++
	readers := r.Readers
	if readers <= 0 {
		readers = len(r.Served)
	}
	if r.gate == nil {
		r.gate = make(chan struct{})
	}
	gate := r.gate
	first := index < readers
	if first {
		r.arrived++
		if r.arrived == readers {
			close(gate)
		}
	}
	record := upgrade.Record{}
	if len(r.Served) > 0 {
		if index >= len(r.Served) {
			index = len(r.Served) - 1
		}
		record = r.Served[index]
	}
	r.observed = append(r.observed, IdentityObservation{ID: id, Live: live, Record: record})
	r.mu.Unlock()
	// A read that never arrives would otherwise hang the case; the timeout turns
	// that into the assertion failure it is.
	if first {
		select {
		case <-gate:
		case <-time.After(5 * time.Second):
		}
	}
	if len(r.Served) == 0 {
		return nil, nil
	}
	return []upgrade.Record{record}, nil
}

// Observations returns the record reads in arrival order.
func (r *IdentityRecords) Observations() []IdentityObservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]IdentityObservation(nil), r.observed...)
}

// PlatformRecord builds one stored platform preflight record. declared and
// estimated are the two downtime fields the page presents; an empty estimated
// value models a preflight that made no estimate.
func PlatformRecord(id, target, declared, estimated string, affected []string, nodes []string, observed time.Time) upgrade.Record {
	return upgrade.Record{
		ID:         id,
		ObservedAt: observed,
		Request: upgrade.PreflightRequest{
			Kind:          upgrade.KindPlatform,
			TargetVersion: target,
			Downtime:      declared,
			Nodes:         nodes,
		},
		Result: upgrade.PreflightResult{
			TargetVersion:        target,
			DeclaredDowntime:     declared,
			EstimatedDowntime:    estimated,
			AffectedApplications: append([]string(nil), affected...),
		},
	}
}

// BlockedRecord builds one stored platform preflight record on the framework API
// version axis: the versions the target removes and the extensions that still
// declare them.
func BlockedRecord(id, target string, removed []string, dependents []upgrade.FrameworkDependent, declared, estimated string, affected []string, observed time.Time) upgrade.Record {
	record := PlatformRecord(id, target, declared, estimated, affected, nil, observed)
	record.Result.RemovedFrameworkVersions = append([]string(nil), removed...)
	record.Result.FrameworkDependents = append([]upgrade.FrameworkDependent(nil), dependents...)
	record.Result.IsBlocked = len(dependents) > 0
	return record
}

// ExtensionRecord builds one stored extension preflight record holding the
// contribution difference of every target.
func ExtensionRecord(id, declared, estimated string, components []upgrade.ComponentOutcome, observed time.Time) upgrade.Record {
	return upgrade.Record{
		ID:         id,
		ObservedAt: observed,
		Request: upgrade.PreflightRequest{
			Kind:     upgrade.KindExtension,
			Downtime: declared,
		},
		Result: upgrade.PreflightResult{
			DeclaredDowntime:  declared,
			EstimatedDowntime: estimated,
			Components:        append([]upgrade.ComponentOutcome(nil), components...),
		},
	}
}

// Product is the install request carrying this repository's own package
// artifact: the archive and digest updater.Build produced.
func Product(t *testing.T) extension.Request {
	t.Helper()
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the product package: %v", err)
	}
	return extension.Request{
		Name:    "kos-updater",
		Created: nextCreated(),
		Package: &extension.Package{
			Reference: "kos-updater-package",
			Digest:    pkg.Digest.String(),
			Content:   archive,
		},
	}
}

// Extension is the install request of one test extension with the given target
// framework range and no contribution of its own.
func Extension(t *testing.T, name, frameworkRange string) extension.Request {
	t.Helper()
	declaration := extension.Declaration{
		Identifier:       name,
		Version:          "1.0.0",
		FrameworkVersion: frameworkRange,
	}
	return installRequest(t, name, declaration)
}

// ExtensionRequiring is the install request of one test extension that declares
// a component dependency. The named components are not installed, so the
// kernel's own dependency evaluation leaves the extension with an unmet edge
// (KOSD-C-18, KOSD-C-28).
func ExtensionRequiring(t *testing.T, name, frameworkRange string, components ...string) extension.Request {
	t.Helper()
	requirements := make([]extension.ComponentRequirement, 0, len(components))
	for _, component := range components {
		requirements = append(requirements, extension.ComponentRequirement{Identifier: component})
	}
	declaration := extension.Declaration{
		Identifier:       name,
		Version:          "1.0.0",
		FrameworkVersion: frameworkRange,
		Dependencies:     extension.Dependencies{Components: requirements},
	}
	return installRequest(t, name, declaration)
}

// installRequest packs one declaration into the artifact the install request
// names and binds it to its digest (KOSD-C-17).
func installRequest(t *testing.T, name string, declaration extension.Declaration) extension.Request {
	t.Helper()
	archive, digest, err := extension.Pack(declaration, nil)
	if err != nil {
		t.Fatalf("pack the %s declaration: %v", name, err)
	}
	return extension.Request{
		Name:    name,
		Created: nextCreated(),
		Package: &extension.Package{
			Reference: name + "-package",
			Digest:    digest,
			Content:   archive,
		},
	}
}

// createdCounter orders install requests without depending on wall time.
var createdCounter int

// nextCreated returns the next install order.
func nextCreated() time.Time {
	createdCounter++
	return Clock.Add(time.Duration(createdCounter) * time.Second)
}

// componentObject is the SystemComponent one install request leaves behind: the
// package it names and the status the kernel's evaluation writes (C-17, C-28).
func componentObject(t *testing.T, request extension.Request, result extension.ComponentResult) map[string]any {
	t.Helper()
	pkg := map[string]any{}
	if request.Package != nil {
		pkg["reference"] = request.Package.Reference
		pkg["digest"] = request.Package.Digest
	}
	spec := map[string]any{"package": pkg}
	if request.IsDisabled {
		spec["disable"] = true
	}
	componentStatus := extension.StatusFor(result, nil)
	status, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&componentStatus)
	if err != nil {
		t.Fatalf("encode the status of component %q: %v", result.Name, err)
	}
	return map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.GroupVersion.Version,
		"kind":       "SystemComponent",
		"metadata": map[string]any{
			"name":   result.Name,
			"labels": map[string]any{"managed-by": "kos-updater"},
		},
		"spec":   spec,
		"status": status,
	}
}

// Capability is one capability a provider registers and the result KOS verified
// it with (C-09, C-10).
type Capability struct {
	Name    string
	Version string
	Scope   string
	State   string
}

// Provider writes one registered provider with its effective and verified
// capabilities.
func (w *World) Provider(t *testing.T, name string, capabilities ...Capability) {
	t.Helper()
	registered := make([]any, 0, len(capabilities))
	effective := make([]any, 0, len(capabilities))
	results := make([]any, 0, len(capabilities))
	for _, capability := range capabilities {
		registered = append(registered, map[string]any{
			"name": capability.Name, "version": capability.Version, "scope": capability.Scope,
			"caseSet": "cases", "caseSetDigest": "sha256:cases",
		})
		effective = append(effective, map[string]any{
			"name": capability.Name, "version": capability.Version, "scope": capability.Scope,
			"caseSet": "cases", "caseSetDigest": "sha256:cases",
		})
		results = append(results, map[string]any{
			"name": capability.Name, "version": capability.Version,
			"source": "KOS", "state": capability.State,
		})
	}
	create(t, w.Cluster, kernelResource(t, "Provider"), map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.GroupVersion.Version,
		"kind":       "Provider",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"version":        "1.2.0",
			"storageClasses": []any{},
			"capabilities":   registered,
		},
		"status": map[string]any{
			"health":                map[string]any{"state": string(v1beta1.HealthStateHealthy)},
			"effectiveCapabilities": effective,
			"capabilities":          results,
		},
	})
}

// Requirement is one capability edge an application definition declares (C-11).
type Requirement struct {
	Name    string
	Version string
	Scope   string
}

// ApplicationDefinition writes one definition with the package version and the
// capability requirements the gap and installable items compare.
func (w *World) ApplicationDefinition(t *testing.T, name, version string, requires ...Requirement) {
	t.Helper()
	declared := make([]any, 0, len(requires))
	for _, requirement := range requires {
		declared = append(declared, map[string]any{
			"name": requirement.Name, "version": requirement.Version, "scope": requirement.Scope,
		})
	}
	create(t, w.Cluster, kernelResource(t, "ApplicationDefinition"), map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.GroupVersion.Version,
		"kind":       "ApplicationDefinition",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"package":  map[string]any{"version": version},
			"requires": declared,
		},
	})
}

// Application writes one installed application that names a definition and is
// owned by the given account, so a session sees it only when it owns it (C-59).
func (w *World) Application(t *testing.T, namespace, name, definitionRef, owner string) {
	t.Helper()
	createIn(t, w.Cluster, namespace, kernelResource(t, "Application"), map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.GroupVersion.Version,
		"kind":       "Application",
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec":       map[string]any{"definitionRef": definitionRef, "owner": owner},
	})
}

// BlockedProvider writes one provider whose UpgradeBlocked condition is true
// and names one dependent object, so the component page's blocked item reads a
// stored condition rather than a fixture assertion (C-1, C-48).
func (w *World) BlockedProvider(t *testing.T, name, version, reason string) {
	t.Helper()
	create(t, w.Cluster, kernelResource(t, "Provider"), map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.GroupVersion.Version,
		"kind":       "Provider",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"version":        version,
			"storageClasses": []any{},
			"capabilities":   []any{},
		},
		"status": map[string]any{
			"health": map[string]any{"state": string(v1beta1.HealthStateHealthy)},
			"conditions": []any{map[string]any{
				"type": "UpgradeBlocked", "status": "True", "reason": reason,
				"message":            "仍有依赖者持有被撤下的能力",
				"lastTransitionTime": Clock.Format("2006-01-02T15:04:05Z"),
			}},
			"dependents": []any{map[string]any{
				"kind": "Application", "namespace": "team", "name": "shop",
			}},
		},
	})
}

// Node writes one node with the version fields the version item reads.
func (w *World) Node(t *testing.T, name, kubeletVersion, osImage string) {
	t.Helper()
	create(t, w.Cluster, schema.GroupVersionResource{Version: "v1", Resource: "nodes"}, map[string]any{
		"apiVersion": "v1",
		"kind":       "Node",
		"metadata":   map[string]any{"name": name},
		"status": map[string]any{
			"nodeInfo": map[string]any{"kubeletVersion": kubeletVersion, "osImage": osImage},
		},
	})
}

// ComponentOf reads one installed component object back from the cluster, so a
// case judges the projection against the stored object rather than a fixture.
func ComponentOf(t *testing.T, cluster dynamic.Interface, name string) v1beta1.SystemComponent {
	t.Helper()
	object, err := cluster.Resource(kernelResource(t, "SystemComponent")).
		Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read component %q: %v", name, err)
	}
	var component v1beta1.SystemComponent
	if failure := pagescluster.Decode(object.Object, &component); failure != nil {
		t.Fatalf("decode component %q: %s", name, failure.Message)
	}
	return component
}

// DeclaredRange reads the target framework range one installed component's
// package declares, through the object's package reference and the artifact
// store. A case judges the page against this stored declaration.
func DeclaredRange(t *testing.T, world *World, componentName string) string {
	t.Helper()
	component := ComponentOf(t, world.Cluster, componentName)
	reference := component.Spec.Package.Reference
	if reference == "" {
		t.Fatalf("component %q names no package", componentName)
	}
	content, err := world.Artifacts.Fetch(context.Background(), reference)
	if err != nil {
		t.Fatalf("read the package of component %q: %v", componentName, err)
	}
	artifact, err := extension.Read(content)
	if err != nil {
		t.Fatalf("read the package of component %q: %v", componentName, err)
	}
	loaded, err := artifact.Declaration.Load()
	if err != nil {
		t.Fatalf("load the declaration of component %q: %v", componentName, err)
	}
	return loaded.FrameworkVersion
}

// ReadPage renders one declared page for the session and fails the case when the
// shell refuses it.
func ReadPage(t *testing.T, shell *pages.Service, session identity.Session, id string) pages.Page {
	t.Helper()
	page, failure := shell.Read(context.Background(), session, id)
	if failure != nil {
		t.Fatalf("read page %q: %s (%s)", id, failure.Message, failure.Code)
	}
	return page
}

// ItemsByID projects one page the way the control-plane API serializes it and
// indexes its items by identity, so a case judges the projection a browser
// receives.
func ItemsByID(t *testing.T, page pages.Page) map[string]map[string]any {
	t.Helper()
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("encode page %q: %v", page.ID, err)
	}
	var projected map[string]any
	if err := json.Unmarshal(encoded, &projected); err != nil {
		t.Fatalf("decode page %q: %v", page.ID, err)
	}
	raw, ok := projected["items"].([]any)
	if !ok {
		t.Fatalf("page %q carries no items: %v", page.ID, projected)
	}
	items := make(map[string]map[string]any, len(raw))
	for index, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("page %q item %d is not an object: %v", page.ID, index, entry)
		}
		id, _ := item["id"].(string)
		if _, duplicated := items[id]; duplicated {
			t.Fatalf("page %q renders item %q twice", page.ID, id)
		}
		items[id] = item
	}
	return items
}

// ValueOf reads one projected item's value object.
func ValueOf(t *testing.T, items map[string]map[string]any, id string) map[string]any {
	t.Helper()
	item, found := items[id]
	if !found {
		t.Fatalf("the page has no item %q", id)
	}
	value, ok := item["value"].(map[string]any)
	if !ok {
		t.Fatalf("item %q value is not an object: %v", id, item["value"])
	}
	return value
}

// String reads a non-empty string field of one projected object.
func String(object map[string]any, key string) string {
	value, _ := object[key].(string)
	return value
}

// ListOf reads one array field of a projected object.
func ListOf(t *testing.T, object map[string]any, key string) []any {
	t.Helper()
	values, ok := object[key].([]any)
	if !ok {
		t.Fatalf("field %q is not a list: %v", key, object[key])
	}
	return values
}

// ObjectOf reads one nested object field, failing when it is absent.
func ObjectOf(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	raw, found := parent[key]
	if !found {
		t.Fatalf("field %q is absent: %v", key, parent)
	}
	object, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("field %q is not an object: %v", key, raw)
	}
	return object
}

// ObjectsOf indexes one projected object list by its name field.
func ObjectsOf(t *testing.T, entries []any) map[string]map[string]any {
	t.Helper()
	objects := make(map[string]map[string]any, len(entries))
	for index, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("entry %d is not an object: %v", index, raw)
		}
		key := String(entry, "name")
		if key == "" {
			key = String(entry, "capability")
		}
		objects[key] = entry
	}
	return objects
}

// SortedKeys returns a map's keys in order.
func SortedKeys[T any](entries map[string]T) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// StringsOf renders one projected list of strings, sorted so two sets compare
// independent of the order the encoder chose.
func StringsOf(t *testing.T, entries []any) []string {
	t.Helper()
	values := make([]string, 0, len(entries))
	for index, raw := range entries {
		value, ok := raw.(string)
		if !ok {
			t.Fatalf("list entry %d is not a string: %v", index, raw)
		}
		values = append(values, value)
	}
	sort.Strings(values)
	return values
}

// Equal compares two sorted string sets.
func Equal(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// Contains reports whether one value is in the set.
func Contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// ObservedAtOf reads one projected item's observation time.
func ObservedAtOf(t *testing.T, item map[string]any) time.Time {
	t.Helper()
	text := String(item, "observedAt")
	if text == "" {
		t.Fatalf("the item carries no observation time: %v", item)
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("the item's observation time %q is not a timestamp: %v", text, err)
	}
	return parsed.UTC()
}

// objectSet builds the fake dynamic client holding the kernel objects the cases
// shape. The scheme registers the objects as unstructured, so the fake stores
// exactly the JSON the page sources read.
func objectSet(t *testing.T) dynamic.Interface {
	t.Helper()
	scheme := runtime.NewScheme()
	lists := map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "nodes"}: "NodeList",
	}
	add := func(gvk schema.GroupVersionKind, resource string) {
		scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind(gvk.Kind+"List"), &unstructured.UnstructuredList{})
		lists[gvk.GroupVersion().WithResource(resource)] = gvk.Kind + "List"
	}
	add(schema.GroupVersionKind{Version: "v1", Kind: "Node"}, "nodes")
	for _, kind := range []string{"Application", "ApplicationDefinition", "Provider", "SystemComponent"} {
		resource, ok := api.ResourceName(kind)
		if !ok {
			t.Fatalf("kernel kind %q has no resource name", kind)
		}
		add(schema.GroupVersionKind{Group: api.Group, Version: v1beta1.GroupVersion.Version, Kind: kind}, resource)
	}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, lists)
}

// kernelResource resolves one kernel kind's resource.
func kernelResource(t *testing.T, kind string) schema.GroupVersionResource {
	t.Helper()
	resource, ok := api.ResourceName(kind)
	if !ok {
		t.Fatalf("kernel kind %q has no resource name", kind)
	}
	return schema.GroupVersionResource{Group: api.Group, Version: v1beta1.GroupVersion.Version, Resource: resource}
}

// createIn stores one namespaced object in the fake client.
func createIn(t *testing.T, cluster dynamic.Interface, namespace string, resource schema.GroupVersionResource, object map[string]any) {
	t.Helper()
	if _, err := cluster.Resource(resource).Namespace(namespace).Create(context.Background(), &unstructured.Unstructured{Object: object}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create %s in %s: %v", resource.Resource, namespace, err)
	}
}

// create stores one object in the fake client.
func create(t *testing.T, cluster dynamic.Interface, resource schema.GroupVersionResource, object map[string]any) {
	t.Helper()
	if _, err := cluster.Resource(resource).Create(context.Background(), &unstructured.Unstructured{Object: object}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create %s: %v", resource.Resource, err)
	}
}
