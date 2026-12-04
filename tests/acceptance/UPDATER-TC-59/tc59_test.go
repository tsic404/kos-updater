// Package updatertc59 verifies the update page from the version view down to a
// compatibility block (UPDATER-AC-31, UPDATER-TC-59): before any preflight the
// version item reads and the two record-backed items stay with an unavailable
// value and a reason; a preflight blocked by an extension dependency names the
// removed framework API versions and the dependent extensions; while blocked
// the page offers no continue, force-eviction or application-upgrade entry; and
// a Member reads the same conclusion without any write entry.
//
// The page is a server-side projection (KOSD-C-53), so the values a narrow
// window renders are the values this package asserts; no viewport can change
// the set of items or entries the shell hands out. `make acceptance` and the
// repository's CI run this suite with the rest of the acceptance cases.
package updatertc59

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/pages"
	"github.com/tsic404/kosd/pkg/upgrade"

	"github.com/tsic404/kos-updater/pkg/updater"
	"github.com/tsic404/kos-updater/tests/acceptance/fixtures"
)

const (
	// strandedRange admits the served framework version and no target one, so
	// the extension depends on a version the platform upgrade removes (C-16).
	strandedRange = ">=1.0 <2.0"
	// survivingRange admits the target version as well, so the upgrade does not
	// strand the extension.
	survivingRange = ">=1.0 <3.0"
	// targetFramework is the framework API version set the upgrade moves to.
	targetFramework = "2.0"
)

// TestTC59BeforePreflightStatesWhyTheImpactIsUnavailable covers the first half
// of UPDATER-TC-59's scenario: from the update page before any preflight, the
// version item carries the versions and the impact items stay on the page with
// an unavailable value and a reason (C-4, C-7, C-8). The missing downtime
// estimate is omitted rather than shown as zero (C-8).
func TestTC59BeforePreflightStatesWhyTheImpactIsUnavailable(t *testing.T) {
	world := fixtures.NewWorld(t)
	world.Install(t, fixtures.Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")

	page := fixtures.ReadPage(t, world.PageShell(t), fixtures.Owner, updater.PageUpdates)
	items := fixtures.ItemsByID(t, page)
	if len(items) != len(updater.UpdateItems) {
		t.Fatalf("update page carries %d items, want the %d UPDATER-C-2 declares: %v",
			len(items), len(updater.UpdateItems), items)
	}

	// The version item is readable before a preflight: both version axes answer.
	versions := fixtures.ValueOf(t, items, updater.ItemVersions)
	if versions["available"] != true {
		t.Fatalf("the version item is unavailable before a preflight: %v", versions)
	}
	kos := objectOf(t, versions, "kos")
	if got := fixtures.String(kos, "storageVersion"); got == "" {
		t.Fatalf("the version item carries no storage version: %v", kos)
	}
	if len(fixtures.ListOf(t, kos, "apiVersions")) == 0 {
		t.Fatalf("the version item carries no served API version: %v", kos)
	}
	if got, want := stringsOf(t, fixtures.ListOf(t, kos, "frameworkVersions")), sortedCopy(extension.SupportedFrameworks()); !equal(got, want) {
		t.Fatalf("presented framework versions = %v, want the served set %v", got, want)
	}
	nodes := nodesOf(t, objectOf(t, versions, "cluster"))
	node, found := nodes["node-a"]
	if !found {
		t.Fatalf("the version item omits node-a: %v", nodes)
	}
	if got := fixtures.String(node, "kubeletVersion"); got != "v1.37.0" {
		t.Fatalf("presented kubelet version = %q, want v1.37.0", got)
	}
	if got := fixtures.String(node, "osImage"); got != "KOS 1.1" {
		t.Fatalf("presented OS image = %q, want KOS 1.1", got)
	}

	// No preflight has run: the impact and block items keep their place, state
	// that they carry no value and why (C-4, C-7, C-8).
	for _, id := range []string{updater.ItemPreflight, updater.ItemBlockedUpgrades} {
		value := fixtures.ValueOf(t, items, id)
		if value["available"] != false {
			t.Fatalf("item %q before any preflight reports available = %v, want false", id, value["available"])
		}
		if reason := strings.TrimSpace(fixtures.String(value, "reason")); reason == "" {
			t.Fatalf("item %q before any preflight carries no reason: %v", id, value)
		}
		// C-8: an estimate the preflight never made is not presented as zero.
		for _, key := range []string{"declaredDowntime", "estimatedDowntime"} {
			if raw, present := value[key]; present {
				t.Fatalf("item %q before any preflight presents %s = %v, want no downtime value rather than zero",
					id, key, raw)
			}
		}
	}
}

// TestTC59BlockedPreflightNamesRemovedFrameworksAndDependents covers the second
// half of UPDATER-TC-59's scenario: a preflight whose target framework set
// strands an installed extension names the removed framework API versions and
// the dependent extensions, and the page agrees with the stored record and with
// the declarations read from the installed packages (C-4, C-5, C-8).
func TestTC59BlockedPreflightNamesRemovedFrameworksAndDependents(t *testing.T) {
	world := blockedWorld(t)

	record := world.Preflight(t, upgrade.PreflightRequest{
		Kind:             upgrade.KindPlatform,
		TargetVersion:    "v1.38.0",
		FrameworkTargets: []string{targetFramework},
		Downtime:         "20m",
		Nodes:            []string{"node-a"},
	})
	if !record.Result.IsBlocked {
		t.Fatalf("the preflight did not record the extension block: %+v", record.Result)
	}

	// The expectations come from the served framework set and the packaged
	// declarations, not from the record or the page (C-16).
	removed := removedFrameworks()
	if got, want := sortedCopy(record.Result.RemovedFrameworkVersions), removed; !equal(got, want) {
		t.Fatalf("record removed framework versions = %v, want the served set minus the target %v", got, want)
	}
	expected := strandedDeclarations(t, world)
	if _, found := expected["legacy-ext"]; !found {
		t.Fatalf("the case built no stranded extension: %v", expected)
	}
	if _, found := expected["surviving-ext"]; found {
		t.Fatalf("the extension whose range admits the target version is stranded: %v", expected)
	}
	recorded := make(map[string]string, len(record.Result.FrameworkDependents))
	for _, dependent := range record.Result.FrameworkDependents {
		recorded[dependent.Component] = dependent.Identifier
	}
	if got := sortedKeys(recorded); !equal(got, sortedKeys(expected)) {
		t.Fatalf("record dependents = %v, want the stranded declarations %v", got, sortedKeys(expected))
	}

	page := fixtures.ReadPage(t, world.PageShell(t), fixtures.Owner, updater.PageUpdates)
	items := fixtures.ItemsByID(t, page)
	blocked := fixtures.ValueOf(t, items, updater.ItemBlockedUpgrades)
	if blocked["available"] != true {
		t.Fatalf("the blocked item is unavailable after a preflight: %v", blocked)
	}
	if blocked["blocked"] != true {
		t.Fatalf("the blocked item does not report the upgrade as blocked: %v", blocked)
	}
	if got := fixtures.String(blocked, "recordId"); got != record.ID {
		t.Fatalf("blocked item presents record %q, want the stored %q", got, record.ID)
	}
	if got, want := stringsOf(t, fixtures.ListOf(t, blocked, "removedFrameworkVersions")), removed; !equal(got, want) {
		t.Fatalf("presented removed framework versions = %v, want %v", got, want)
	}
	presented := dependentsOf(t, fixtures.ListOf(t, blocked, "dependents"))
	if got := sortedKeys(presented); !equal(got, sortedKeys(expected)) {
		t.Fatalf("presented dependents = %v, want the stranded declarations %v", got, sortedKeys(expected))
	}
	for component, entry := range presented {
		declared := expected[component]
		if got := strings.TrimSpace(fixtures.String(entry, "identifier")); got != declared.Identifier {
			t.Fatalf("dependent %q identifier = %q, want the packaged %q", component, got, declared.Identifier)
		}
		if got := fixtures.String(entry, "frameworkVersion"); got != declared.Range {
			t.Fatalf("dependent %q range = %q, want the packaged %q", component, got, declared.Range)
		}
	}

	// The same read presents the impact the preflight recorded: the affected
	// applications and the downtime, never a zero for an estimate it did not
	// make (C-4, C-8).
	preflight := fixtures.ValueOf(t, items, updater.ItemPreflight)
	if preflight["available"] != true {
		t.Fatalf("the preflight item is unavailable after a preflight: %v", preflight)
	}
	if got := fixtures.String(preflight, "recordId"); got != record.ID {
		t.Fatalf("preflight item presents record %q, want the stored %q", got, record.ID)
	}
	presentedApplications := stringsOf(t, fixtures.ListOf(t, preflight, "affectedApplications"))
	if got, want := presentedApplications, sortedCopy(record.Result.AffectedApplications); !equal(got, want) {
		t.Fatalf("presented affected applications = %v, want the record's %v", got, want)
	}
	if !contains(presentedApplications, "team/shop") {
		t.Fatalf("the page does not name the affected node-local application: %v", preflight)
	}
	if got, want := fixtures.String(preflight, "declaredDowntime"), "20m"; got != want {
		t.Fatalf("presented declared downtime = %q, want %q", got, want)
	}
	if got, want := fixtures.String(preflight, "estimatedDowntime"), record.Result.EstimatedDowntime; got != want || strings.TrimSpace(got) == "" {
		t.Fatalf("presented estimated downtime = %q, want the record's non-empty %q", got, want)
	}
	if got, want := fixtures.String(preflight, "targetVersion"), record.Result.TargetVersion; got != want {
		t.Fatalf("presented target version = %q, want the record's %q", got, want)
	}

	// One page read takes one record, so the impact and block items cannot show
	// two upgrade plans (C-4, C-5).
	if got, want := fixtures.String(blocked, "recordId"), fixtures.String(preflight, "recordId"); got != want {
		t.Fatalf("the two record-backed items present different records: %q and %q", got, want)
	}

	assertNoContinueEntry(t, page)
}

// TestTC59BlockedPageOffersNoContinueEvictOrApplicationUpgradeEntry covers the
// remaining presentation criteria of UPDATER-AC-31: while the upgrade is
// blocked, the only entries are C-6's two control-plane writes, and neither
// page offers a force-eviction or application-upgrade entry (C-5, C-6, C-8).
func TestTC59BlockedPageOffersNoContinueEvictOrApplicationUpgradeEntry(t *testing.T) {
	world := blockedWorld(t)
	record := world.Preflight(t, upgrade.PreflightRequest{
		Kind:             upgrade.KindPlatform,
		TargetVersion:    "v1.38.0",
		FrameworkTargets: []string{targetFramework},
		Downtime:         "20m",
		Nodes:            []string{"node-a"},
	})
	if !record.Result.IsBlocked {
		t.Fatalf("the preflight did not record the extension block: %+v", record.Result)
	}

	shell := world.PageShell(t)
	updates := fixtures.ReadPage(t, shell, fixtures.Owner, updater.PageUpdates)
	assertNoContinueEntry(t, updates)
	assertNoForceOrApplicationUpgradeEntry(t, updater.PageUpdates, updates)

	components := fixtures.ReadPage(t, shell, fixtures.Owner, updater.PageComponents)
	if len(components.Actions) != 0 {
		t.Fatalf("the read-only component page offers %d entries: %v", len(components.Actions), components.Actions)
	}
	assertNoForceOrApplicationUpgradeEntry(t, updater.PageComponents, components)

	// The block does not hide the impact: the page still names what the upgrade
	// removes and who keeps it blocked (C-5).
	items := fixtures.ItemsByID(t, updates)
	blocked := fixtures.ValueOf(t, items, updater.ItemBlockedUpgrades)
	if blocked["blocked"] != true || len(fixtures.ListOf(t, blocked, "dependents")) == 0 {
		t.Fatalf("the blocked page does not present the block and its dependents: %v", blocked)
	}
	if len(fixtures.ListOf(t, blocked, "removedFrameworkVersions")) == 0 {
		t.Fatalf("the blocked page presents no removed framework version: %v", blocked)
	}
}

// TestTC59MemberReadsTheBlockedConclusionWithoutWriteEntries covers the last
// step of UPDATER-TC-59's scenario: a Member reads the same conclusion the
// Owner sees, with no preflight or upgrade entry and no item-level write
// (C-6, C-8).
func TestTC59MemberReadsTheBlockedConclusionWithoutWriteEntries(t *testing.T) {
	world := blockedWorld(t)
	world.Preflight(t, upgrade.PreflightRequest{
		Kind:             upgrade.KindPlatform,
		TargetVersion:    "v1.38.0",
		FrameworkTargets: []string{targetFramework},
		Downtime:         "20m",
		Nodes:            []string{"node-a"},
	})

	shell := world.PageShell(t)
	owner := fixtures.ItemsByID(t, fixtures.ReadPage(t, shell, fixtures.Owner, updater.PageUpdates))
	memberPage := fixtures.ReadPage(t, shell, fixtures.Member, updater.PageUpdates)
	member := fixtures.ItemsByID(t, memberPage)

	if len(member) != len(updater.UpdateItems) {
		t.Fatalf("Member sees %d update items, want the %d the Owner sees: %v",
			len(member), len(updater.UpdateItems), member)
	}
	ownerBlocked := fixtures.ValueOf(t, owner, updater.ItemBlockedUpgrades)
	memberBlocked := fixtures.ValueOf(t, member, updater.ItemBlockedUpgrades)
	if memberBlocked["available"] != true || memberBlocked["blocked"] != true {
		t.Fatalf("Member does not read the blocked conclusion: %v", memberBlocked)
	}
	if got, want := stringsOf(t, fixtures.ListOf(t, memberBlocked, "removedFrameworkVersions")), stringsOf(t, fixtures.ListOf(t, ownerBlocked, "removedFrameworkVersions")); !equal(got, want) {
		t.Fatalf("Member sees removed framework versions %v, want the Owner's %v", got, want)
	}
	if got, want := sortedKeys(dependentsOf(t, fixtures.ListOf(t, memberBlocked, "dependents"))),
		sortedKeys(dependentsOf(t, fixtures.ListOf(t, ownerBlocked, "dependents"))); !equal(got, want) {
		t.Fatalf("Member sees dependents %v, want the Owner's %v", got, want)
	}

	// A Member gets no write entry: neither the page nor an item carries one.
	if len(memberPage.Actions) != 0 {
		t.Fatalf("Member sees %d write entries on the update page, want none: %v", len(memberPage.Actions), memberPage.Actions)
	}
	for _, item := range memberPage.Items {
		if item.Entry != nil {
			t.Fatalf("Member sees item %q with entry %+v, want no write entry", item.ID, item.Entry)
		}
	}
	assertNoForceOrApplicationUpgradeEntry(t, updater.PageUpdates, memberPage)

	components := fixtures.ReadPage(t, shell, fixtures.Member, updater.PageComponents)
	if len(components.Actions) != 0 {
		t.Fatalf("Member sees %d entries on the read-only component page: %v", len(components.Actions), components.Actions)
	}
	assertNoForceOrApplicationUpgradeEntry(t, updater.PageComponents, components)
}

// blockedWorld installs the product beside one extension the target framework
// set strands and one it does not, on a node whose platform preflight reports a
// node-local application.
func blockedWorld(t *testing.T) *fixtures.World {
	t.Helper()
	world := fixtures.NewWorld(t)
	world.Install(t,
		fixtures.Product(t),
		fixtures.Extension(t, "legacy-ext", strandedRange),
		fixtures.Extension(t, "surviving-ext", survivingRange),
	)
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	world.Platform = fixtures.ReportPlatform(upgrade.Report{Nodes: []upgrade.NodePlan{{
		Node:         "node-a",
		Applications: []string{"team/shop"},
		Volumes:      []string{"team/shop"},
	}}})
	return world
}

// declaredExtension is one installed extension's packaged identity and target
// framework range, read from the artifact the component names.
type declaredExtension struct {
	Component  string
	Identifier string
	Range      string
}

// strandedDeclarations reads every installed declaration and keeps the ones the
// target framework set strands, so the expectation comes from the packages
// rather than from the record or the page (C-16).
func strandedDeclarations(t *testing.T, world *fixtures.World) map[string]declaredExtension {
	t.Helper()
	removed := removedFrameworks()
	stranded := make(map[string]declaredExtension)
	for _, component := range world.Components(t) {
		declared := declarationOf(t, world, component)
		if dependsOnRemoved(declared.Range, removed) {
			stranded[component] = declared
		}
	}
	return stranded
}

// declarationOf reads one installed component's packaged declaration.
func declarationOf(t *testing.T, world *fixtures.World, componentName string) declaredExtension {
	t.Helper()
	component := fixtures.ComponentOf(t, world.Cluster, componentName)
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
	return declaredExtension{Component: componentName, Identifier: loaded.Identifier, Range: loaded.FrameworkVersion}
}

// removedFrameworks lists the served framework API versions the target set
// stops serving.
func removedFrameworks() []string {
	removed := make([]string, 0)
	for _, served := range extension.SupportedFrameworks() {
		if extension.SameFrameworkVersion(served, targetFramework) {
			continue
		}
		removed = append(removed, served)
	}
	sort.Strings(removed)
	return removed
}

// dependsOnRemoved applies C-16 to one declared range: it strands the upgrade
// when it admits a removed version and no target version.
func dependsOnRemoved(declared string, removed []string) bool {
	trimmed := strings.TrimSpace(declared)
	if trimmed == "" {
		return false
	}
	constraint, err := extension.ParseConstraint(trimmed)
	if err != nil {
		// An unreadable range cannot prove the extension survives the upgrade.
		return true
	}
	admitsRemoved := false
	for _, version := range removed {
		if constraint.Allows(version) {
			admitsRemoved = true
			break
		}
	}
	if !admitsRemoved {
		return false
	}
	return !constraint.Allows(targetFramework)
}

// assertNoContinueEntry checks that the page offers no way past the block: the
// only entries are C-6's two control-plane writes, and no item carries an entry
// of its own.
func assertNoContinueEntry(t *testing.T, page pages.Page) {
	t.Helper()
	want := map[string]string{
		updater.ActionPreflight: "/api/v1/upgrade-preflights",
		updater.ActionUpgrade:   "/api/v1/upgrade-requests",
	}
	if len(page.Actions) != len(want) {
		t.Fatalf("update page offers %d actions, want only the two C-6 writes: %v", len(page.Actions), page.Actions)
	}
	for _, action := range page.Actions {
		path, known := want[action.ID]
		if !known {
			t.Fatalf("update page offers action %q, which is not one of C-6's two writes", action.ID)
		}
		if action.Entry.Path != path {
			t.Fatalf("action %q writes %q, want %q", action.ID, action.Entry.Path, path)
		}
	}
	for _, item := range page.Items {
		if item.Entry != nil {
			t.Fatalf("item %q carries its own entry %+v, so the page offers more than C-6's two writes", item.ID, item.Entry)
		}
	}
}

// assertNoForceOrApplicationUpgradeEntry scans every projected entry and item
// for a force-eviction or application-upgrade path, so an entry added under
// another identity still fails (C-5, C-6).
func assertNoForceOrApplicationUpgradeEntry(t *testing.T, pageID string, page pages.Page) {
	t.Helper()
	banned := []string{"force", "evict", "驱逐", "强制", "applications", "appstore", "app-upgrade", "应用升级"}
	offends := func(values ...string) bool {
		for _, value := range values {
			for _, word := range banned {
				if strings.Contains(strings.ToLower(value), word) {
					return true
				}
			}
		}
		return false
	}
	for _, action := range page.Actions {
		if offends(action.ID, action.Entry.Path) {
			t.Fatalf("page %q offers entry %q at %q, which continues the block or moves an application",
				pageID, action.ID, action.Entry.Path)
		}
	}
	for _, item := range page.Items {
		if item.Entry == nil {
			continue
		}
		if offends(item.Action, item.Entry.Path) {
			t.Fatalf("page %q item %q carries an entry at %q that continues the block or moves an application",
				pageID, item.ID, item.Entry.Path)
		}
	}
}

// objectOf reads one nested object field, failing when it is absent.
func objectOf(t *testing.T, parent map[string]any, key string) map[string]any {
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

// nodesOf indexes the presented cluster nodes by name.
func nodesOf(t *testing.T, cluster map[string]any) map[string]map[string]any {
	t.Helper()
	nodes := make(map[string]map[string]any)
	for index, raw := range fixtures.ListOf(t, cluster, "nodes") {
		node, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("node %d is not an object: %v", index, raw)
		}
		nodes[fixtures.String(node, "name")] = node
	}
	return nodes
}

// dependentsOf indexes the presented dependents by component.
func dependentsOf(t *testing.T, entries []any) map[string]map[string]any {
	t.Helper()
	dependents := make(map[string]map[string]any, len(entries))
	for index, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("dependent %d is not an object: %v", index, raw)
		}
		dependents[fixtures.String(entry, "component")] = entry
	}
	return dependents
}

// sortedCopy returns a sorted copy of one string list.
func sortedCopy(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}

// sortedKeys returns a map's keys in order.
func sortedKeys[T any](entries map[string]T) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// stringsOf renders one projected list of strings, sorted.
func stringsOf(t *testing.T, entries []any) []string {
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

// contains reports whether one value is in the set.
func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// equal compares two sorted string sets.
func equal(left, right []string) bool {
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
