package updater_test

import (
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/pkg/extension"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// TestCapabilities__entries_equal_the_provider_registration_and_verification
// checks the component page's capability item against the Provider objects:
// the registered set and the stored verification results (C-1).
func TestCapabilities__entries_equal_the_provider_registration_and_verification(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Provider(t, "standard.example",
		Capability{Name: "storage.block", Version: "1", Scope: "node", State: "Verified"},
		Capability{Name: "network.route", Version: "2", Scope: "cluster", State: "Degraded"},
	)

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemCapabilities)
	entries := ObjectsOf(t, ListOf(t, value, "capabilities"))
	if len(entries) != 2 {
		t.Fatalf("the capability item lists %d capabilities, want the two registered: %v", len(entries), SortedKeys(entries))
	}
	for name, want := range map[string]Capability{
		"storage.block": {Name: "storage.block", Version: "1", Scope: "node", State: "Verified"},
		"network.route": {Name: "network.route", Version: "2", Scope: "cluster", State: "Degraded"},
	} {
		entry := entries[name]
		if entry == nil {
			t.Fatalf("the capability item does not list %q: %v", name, SortedKeys(entries))
		}
		if got := String(entry, "version"); got != want.Version {
			t.Fatalf("capability %q version = %q, want the registered %q", name, got, want.Version)
		}
		if got := String(entry, "state"); got != want.State {
			t.Fatalf("capability %q state = %q, want the stored verification result %q", name, got, want.State)
		}
		if got := String(entry, "scope"); got != want.Scope {
			t.Fatalf("capability %q scope = %q, want the registered %q", name, got, want.Scope)
		}
		if entry["effective"] != true {
			t.Fatalf("capability %q effective = %v, want the registered effective set", name, entry["effective"])
		}
	}
}

// TestCapabilities__status_only_registration_is_read_from_the_effective_set
// checks the fallback C-1 requires: a provider that carries its registered set
// only in status still contributes the same capability entry.
func TestCapabilities__status_only_registration_is_read_from_the_effective_set(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	create(t, world.Cluster, kernelResource(t, "Provider"), map[string]any{
		"apiVersion": apiGroupVersion(),
		"kind":       "Provider",
		"metadata":   map[string]any{"name": "status-only.example"},
		"spec": map[string]any{
			"version":        "1.2.0",
			"storageClasses": []any{},
			"capabilities":   []any{},
		},
		"status": map[string]any{
			"health": map[string]any{"state": "Healthy"},
			"effectiveCapabilities": []any{
				map[string]any{"name": "storage.block", "version": "1", "scope": "node", "caseSet": "cases", "caseSetDigest": "sha256:cases"},
			},
			"capabilities": []any{
				map[string]any{"name": "storage.block", "version": "1", "source": "KOS", "state": "Verified"},
			},
		},
	})

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemCapabilities)
	entries := ObjectsOf(t, ListOf(t, value, "capabilities"))
	entry := entries["storage.block"]
	if entry == nil {
		t.Fatalf("the status-only registration is missing from the capability item: %v", SortedKeys(entries))
	}
	if entry["effective"] != true {
		t.Fatalf("the status-only capability effective = %v, want true", entry["effective"])
	}
	if got := String(entry, "state"); got != "Verified" {
		t.Fatalf("the status-only capability state = %q, want the stored result", got)
	}
}

// TestCapabilities__unverified_capability_carries_no_verification_result checks
// that a registered capability with no verification result reports no invented
// state or source (C-1, C-10).
func TestCapabilities__unverified_capability_carries_no_verification_result(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	create(t, world.Cluster, kernelResource(t, "Provider"), map[string]any{
		"apiVersion": apiGroupVersion(),
		"kind":       "Provider",
		"metadata":   map[string]any{"name": "unverified.example"},
		"spec": map[string]any{
			"version":        "1.2.0",
			"storageClasses": []any{},
			"capabilities": []any{
				map[string]any{"name": "storage.block", "version": "1", "scope": "node", "caseSet": "cases", "caseSetDigest": "sha256:cases"},
			},
		},
		"status": map[string]any{
			"health": map[string]any{"state": "Healthy"},
			"effectiveCapabilities": []any{
				map[string]any{"name": "storage.block", "version": "1", "scope": "node", "caseSet": "cases", "caseSetDigest": "sha256:cases"},
			},
			"capabilities": []any{},
		},
	})

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemCapabilities)
	entry := ObjectsOf(t, ListOf(t, value, "capabilities"))["storage.block"]
	if entry == nil {
		t.Fatalf("the unverified capability is missing from the item: %v", value)
	}
	for _, key := range []string{"source", "state", "reason"} {
		if got := String(entry, key); got != "" {
			t.Fatalf("unverified capability %s = %q, want no verification result", key, got)
		}
	}
	if entry["failedCases"] != nil {
		t.Fatalf("unverified capability carries failed cases: %v", entry["failedCases"])
	}
}

// TestGaps__definitions_and_applications_report_unmet_requirements checks the
// computed gap item against the declared requirements: missing and unsatisfied
// stay apart, an application is judged through its definition, an application
// whose definition is unknown is skipped, and a session only sees the
// applications it may read (C-1, C-11, C-59).
func TestGaps__definitions_and_applications_report_unmet_requirements(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Provider(t, "standard.example", Capability{Name: "storage.block", Version: "1", Scope: "node", State: "Verified"})
	world.ApplicationDefinition(t, "cache", "1.0.0", Requirement{Name: "storage.block", Version: ">=1"})
	world.ApplicationDefinition(t, "shop", "1.0.0", Requirement{Name: "storage.snapshot", Version: ">=1"})
	world.Application(t, "team", "shop", "shop", "owner")
	world.Application(t, "team", "other-shop", "shop", "someone-else")
	world.Application(t, "team", "unknown", "absent-definition", "owner")
	world.Application(t, "team", "cache-app", "cache", "owner")

	definitions := ObjectsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemGaps), "definitions"))
	if got, want := SortedKeys(definitions), []string{"shop"}; !Equal(got, want) {
		t.Fatalf("definitions with a capability gap = %v, want %v", got, want)
	}
	gapList := ListOf(t, definitions["shop"], "gaps")
	if len(gapList) != 1 {
		t.Fatalf("the shop definition carries %d gaps, want the one missing capability: %v", len(gapList), gapList)
	}
	gap := gapList[0].(map[string]any)
	if got := String(gap, "kind"); got != "missing" {
		t.Fatalf("the shop gap kind = %q, want missing", got)
	}
	if got := String(gap, "requirement"); got != "storage.snapshot" {
		t.Fatalf("the shop gap names %q, want the unserved storage.snapshot", got)
	}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemGaps)
	applications := ObjectsOf(t, ListOf(t, value, "applications"))
	// The Owner reads every application; the one whose definition the
	// ApplicationDefinition list does not hold is skipped rather than judged.
	if got, want := SortedKeys(applications), []string{"other-shop", "shop"}; !Equal(got, want) {
		t.Fatalf("applications with a capability gap = %v, want %v", got, want)
	}
	if got := String(applications["shop"], "namespace"); got != "team" {
		t.Fatalf("gap application namespace = %q, want team", got)
	}

	// A Member does not read another account's application, so the same
	// cluster yields no application gap for that session while the computed
	// definition gap keeps its own answer (C-59).
	member := ItemsByID(t, ReadPage(t, world.PageShell(t), Member, updater.PageComponents))
	memberApplications := ListOf(t, ValueOf(t, member, updater.ItemGaps), "applications")
	if len(memberApplications) != 0 {
		t.Fatalf("Member sees %d application gaps for applications it may not read: %v", len(memberApplications), memberApplications)
	}
}

// TestInstallable__definition_is_installable_only_when_required_capabilities_are_served
// checks the computed installability rule: a missing required capability blocks
// the install, while a definition whose requirements are served stays
// installable (C-1, C-11).
func TestInstallable__definition_is_installable_only_when_required_capabilities_are_served(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Provider(t, "standard.example", Capability{Name: "storage.block", Version: "1", Scope: "node", State: "Verified"})
	world.ApplicationDefinition(t, "cache", "1.0.0", Requirement{Name: "storage.block", Version: ">=1"})
	world.ApplicationDefinition(t, "shop", "1.0.0", Requirement{Name: "storage.snapshot", Version: ">=1"})

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemInstallable)
	definitions := ObjectsOf(t, ListOf(t, value, "definitions"))
	if len(definitions) != 2 {
		t.Fatalf("the installable item lists %d definitions, want the two declared: %v", len(definitions), SortedKeys(definitions))
	}
	if definitions["shop"]["installable"] != false {
		t.Fatalf("the definition whose requirement no provider serves is installable = %v, want false", definitions["shop"]["installable"])
	}
	if definitions["cache"]["installable"] != true {
		t.Fatalf("the definition whose requirement is served is installable = %v, want true", definitions["cache"]["installable"])
	}
}

// TestInstallable__unreadable_requirement_marks_the_definition_invalid checks
// that a definition whose requirement cannot be judged is reported invalid
// instead of being silently judged installable (C-1, C-11).
func TestInstallable__unreadable_requirement_marks_the_definition_invalid(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.ApplicationDefinition(t, "broken", "1.0.0", Requirement{Name: "storage.block", Version: "!!"})

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemInstallable)
	entry := ObjectsOf(t, ListOf(t, value, "definitions"))["broken"]
	if entry == nil {
		t.Fatalf("the definition with an unreadable requirement is missing: %v", value)
	}
	if entry["installable"] != false {
		t.Fatalf("the unreadable definition is installable = %v, want false", entry["installable"])
	}
	if reason := String(entry, "invalid"); strings.TrimSpace(reason) == "" {
		t.Fatalf("the unreadable definition carries no invalid reason: %v", entry)
	}
}

// TestExtensionState__matches_the_stored_component_status_and_conditions checks
// the object-source item against the stored SystemComponent objects condition
// by condition, including the unmet dependency edge the kernel wrote (C-1,
// KOSD-C-18, KOSD-C-28).
func TestExtensionState__matches_the_stored_component_status_and_conditions(t *testing.T) {
	world := NewWorld(t)
	world.Install(t,
		Product(t),
		Extension(t, "compatible-ext", ">=1.0 <2.0"),
		ExtensionRequiring(t, "needy-ext", ">=1.0 <2.0", "absent-ext"),
	)

	states := ObjectsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemExtensionState), "components"))
	for name := range states {
		stored := ComponentOf(t, world.Cluster, name)
		if got, want := String(states[name], "phase"), stored.Status.Phase; got != want {
			t.Fatalf("component %q phase = %q, want the stored %q", name, got, want)
		}
		if got, want := states[name]["disabled"], stored.Spec.Disable; got != want {
			t.Fatalf("component %q disabled = %v, want the stored %v", name, got, want)
		}
		presented := conditionsOf(t, ListOf(t, states[name], "conditions"))
		if len(presented) != len(stored.Status.Conditions) {
			t.Fatalf("component %q presents %d conditions, want the stored %d: %v", name, len(presented), len(stored.Status.Conditions), presented)
		}
		for index, condition := range stored.Status.Conditions {
			entry := presented[index]
			if got := String(entry, "type"); got != condition.Type {
				t.Fatalf("component %q condition %d type = %q, want the stored %q", name, index, got, condition.Type)
			}
			if got := String(entry, "status"); got != string(condition.Status) {
				t.Fatalf("component %q condition %q status = %q, want the stored %q", name, condition.Type, got, condition.Status)
			}
			if got := String(entry, "reason"); got != condition.Reason {
				t.Fatalf("component %q condition %q reason = %q, want the stored %q", name, condition.Type, got, condition.Reason)
			}
			if got := String(entry, "message"); got != condition.Message {
				t.Fatalf("component %q condition %q message = %q, want the stored %q", name, condition.Type, got, condition.Message)
			}
		}
	}

	// The kernel wrote the unmet edge into the needy extension's
	// DependenciesMet condition; the page must carry that condition and its
	// dependency text, not only phase and disabled (C-1, KOSD-C-18).
	dependencyMissing := ComponentOf(t, world.Cluster, "needy-ext")
	unmet, found := conditionOf(dependencyMissing.Status.Conditions, extension.ConditionDependenciesMet)
	if !found {
		t.Fatalf("the kernel wrote no %s condition on the dependency-missing extension", extension.ConditionDependenciesMet)
	}
	if unmet.Status != metav1.ConditionFalse || unmet.Reason != extension.ReasonDependencyMissing {
		t.Fatalf("the dependency-missing condition = %s/%s, want %s/%s",
			unmet.Status, unmet.Reason, metav1.ConditionFalse, extension.ReasonDependencyMissing)
	}
	presented, found := presentedConditionOf(t, conditionsOf(t, ListOf(t, states["needy-ext"], "conditions")), extension.ConditionDependenciesMet)
	if !found {
		t.Fatalf("the page dropped the %s condition of the dependency-missing extension", extension.ConditionDependenciesMet)
	}
	if !strings.Contains(String(presented, "message"), "absent-ext") {
		t.Fatalf("the page dropped the missing dependency text: %v", presented)
	}
}

// TestBlockedProviders__match_the_stored_condition_and_dependents checks the
// provider blocked from upgrading and the objects holding it (C-1, C-48).
func TestBlockedProviders__match_the_stored_condition_and_dependents(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.BlockedProvider(t, "legacy.example", "1.2.0", "WithdrawalBlocked")

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemBlockedProviders)
	providers := ObjectsOf(t, ListOf(t, value, "providers"))
	if got, want := SortedKeys(providers), []string{"legacy.example"}; !Equal(got, want) {
		t.Fatalf("blocked providers = %v, want %v", got, want)
	}
	entry := providers["legacy.example"]
	if got := String(entry, "reason"); got != "WithdrawalBlocked" {
		t.Fatalf("blocked provider reason = %q, want the stored condition's", got)
	}
	dependents := ListOf(t, entry, "dependents")
	if len(dependents) != 1 {
		t.Fatalf("the blocked provider carries %d dependents, want the one stored: %v", len(dependents), dependents)
	}
	if got := String(dependents[0].(map[string]any), "name"); got != "shop" {
		t.Fatalf("dependent name = %q, want the stored shop", got)
	}
}

// TestVersions__report_the_served_apis_and_the_node_versions checks the version
// item's two axes: the KOS versions this control plane serves and the versions
// the cluster nodes report (C-2).
func TestVersions__report_the_served_apis_and_the_node_versions(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")

	clusters := map[string]map[string]any{}
	kos := map[string]any{}
	values := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemVersions)
	kos = ObjectOf(t, values, "kos")
	clusters = nodesOf(t, ObjectOf(t, values, "cluster"))

	if got := String(kos, "storageVersion"); got == "" {
		t.Fatalf("the version item carries no storage version: %v", kos)
	}
	if len(ListOf(t, kos, "apiVersions")) == 0 {
		t.Fatalf("the version item carries no served API version: %v", kos)
	}
	if got, want := StringsOf(t, ListOf(t, kos, "frameworkVersions")), sortedCopy(extension.SupportedFrameworks()); !Equal(got, want) {
		t.Fatalf("presented framework versions = %v, want the served set %v", got, want)
	}
	node := clusters["node-a"]
	if got := String(node, "kubeletVersion"); got != "v1.37.0" {
		t.Fatalf("presented kubelet version = %q, want v1.37.0", got)
	}
	if got := String(node, "osImage"); got != "KOS 1.1" {
		t.Fatalf("presented OS image = %q, want KOS 1.1", got)
	}
}

// TestCompatibility__conclusion_agrees_with_the_component_state_and_names_the_range
// checks each installed extension's declared range against the served framework
// version, and that the conclusion agrees with the stored component state
// (C-3).
func TestCompatibility__conclusion_agrees_with_the_component_state_and_names_the_range(t *testing.T) {
	const (
		compatibleRange   = ">=1.0 <2.0"
		incompatibleRange = ">=2.0 <3.0"
	)
	world := NewWorld(t)
	world.Install(t,
		Product(t),
		Extension(t, "compatible-ext", compatibleRange),
		Extension(t, "incompatible-ext", incompatibleRange),
	)

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility)
	if got := String(value, "frameworkVersion"); got != extension.FrameworkVersion {
		t.Fatalf("framework version = %q, want the served %q", got, extension.FrameworkVersion)
	}
	supported := StringsOf(t, ListOf(t, value, "supportedFrameworks"))
	if !Contains(supported, extension.FrameworkVersion) {
		t.Fatalf("supported frameworks = %v, want the served %q", supported, extension.FrameworkVersion)
	}

	entries := ComponentsOf(t, ListOf(t, value, "extensions"))
	expected := map[string]struct {
		identifier string
		conclusion string
		rangeText  string
	}{
		"compatible-ext":   {"compatible-ext", updater.ConclusionCompatible, compatibleRange},
		"incompatible-ext": {"incompatible-ext", updater.ConclusionIncompatible, incompatibleRange},
		"kos-updater":      {updater.Identifier, updater.ConclusionCompatible, updater.FrameworkVersion},
	}
	if got, want := SortedKeys(entries), SortedKeys(expected); !Equal(got, want) {
		t.Fatalf("judged extensions = %v, want %v", got, want)
	}

	// The component page reports the state the kernel stored for each installed
	// component; the update page's conclusion must agree with it for both
	// classes (C-3).
	states := ObjectsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)), updater.ItemExtensionState), "components"))

	for name, want := range expected {
		entry := entries[name]
		if got := String(entry, "identifier"); got != want.identifier {
			t.Fatalf("extension %q identifier = %q, want the packaged %q", name, got, want.identifier)
		}
		if got := String(entry, "frameworkVersion"); got != extension.FrameworkVersion {
			t.Fatalf("extension %q framework version = %q, want the served %q", name, got, extension.FrameworkVersion)
		}
		if got := String(entry, "conclusion"); got != want.conclusion {
			t.Fatalf("extension %q conclusion = %q, want %q for range %q", name, got, want.conclusion, want.rangeText)
		}
		if got := String(entry, "targetRange"); got != want.rangeText {
			t.Fatalf("extension %q target range = %q, want the packaged %q", name, got, want.rangeText)
		}
		// The stored declaration is the expectation, not the page's own claim.
		if got := DeclaredRange(t, world, name); got != want.rangeText {
			t.Fatalf("stored range of %q = %q, want %q", name, got, want.rangeText)
		}
		component := ComponentOf(t, world.Cluster, name)
		condition, found := conditionOf(component.Status.Conditions, extension.ConditionFrameworkCompatible)
		if !found {
			t.Fatalf("component %q carries no FrameworkCompatible condition", name)
		}
		if got, want := String(entry, "componentFrameworkCompatible"), string(condition.Status); got != want {
			t.Fatalf("extension %q condition = %q, want the stored %q", name, got, want)
		}
		if got, want := String(entry, "componentPhase"), component.Status.Phase; got != want {
			t.Fatalf("extension %q component phase = %q, want the stored %q", name, got, want)
		}

		// The component page must carry the same stored phase and condition,
		// so the two pages cannot disagree about one extension.
		state := states[name]
		if state == nil {
			t.Fatalf("the component page does not list %q: %v", name, SortedKeys(states))
		}
		if got, want := String(state, "phase"), component.Status.Phase; got != want {
			t.Fatalf("component page phase of %q = %q, want the stored %q", name, got, want)
		}
		if got, want := String(state, "phase"), String(entry, "componentPhase"); got != want {
			t.Fatalf("component page and update page disagree on %q: %q and %q", name, got, want)
		}
		stateCondition, found := presentedConditionOf(t, conditionsOf(t, ListOf(t, state, "conditions")), extension.ConditionFrameworkCompatible)
		if !found {
			t.Fatalf("the component page drops the %s condition of %q", extension.ConditionFrameworkCompatible, name)
		}
		if got, want := String(stateCondition, "status"), string(condition.Status); got != want {
			t.Fatalf("component page condition of %q = %q, want the stored %q", name, got, want)
		}

		if want.conclusion == updater.ConclusionIncompatible {
			if component.Status.Phase != extension.PhaseIncompatible {
				t.Fatalf("extension %q is judged incompatible but its component phase is %q", name, component.Status.Phase)
			}
			if reason := String(entry, "reason"); !strings.Contains(reason, want.rangeText) {
				t.Fatalf("extension %q reason %q does not name its range %q", name, reason, want.rangeText)
			}
		} else if reason := String(entry, "reason"); reason != "" {
			t.Fatalf("the compatible extension %q carries a reason %q", name, reason)
		}
	}
	if got := String(entries["incompatible-ext"], "componentPhase"); got != extension.PhaseIncompatible {
		t.Fatalf("the incompatible extension phase = %q, want %q", got, extension.PhaseIncompatible)
	}
	if got := String(entries["compatible-ext"], "componentPhase"); got == extension.PhaseIncompatible {
		t.Fatalf("the compatible extension is reported incompatible: %q", got)
	}
}

// TestCompatibility__empty_range_admits_the_served_version checks C-16's empty
// range rule: an extension that declares no range admits the served version.
func TestCompatibility__empty_range_admits_the_served_version(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t), Extension(t, "open-ext", ""))

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility)
	entry := ComponentsOf(t, ListOf(t, value, "extensions"))["open-ext"]
	if entry == nil {
		t.Fatalf("the extension with an empty range is missing")
	}
	if got := String(entry, "conclusion"); got != updater.ConclusionCompatible {
		t.Fatalf("empty range conclusion = %q, want %q", got, updater.ConclusionCompatible)
	}
	if got := String(entry, "targetRange"); got != "" {
		t.Fatalf("empty range presented as %q, want the declared empty range", got)
	}
}

// TestCompatibility__unparseable_range_is_incompatible_with_a_reason checks
// that a range that cannot be parsed draws no invented compatibility and names
// the unreadable range (C-3).
func TestCompatibility__unparseable_range_is_incompatible_with_a_reason(t *testing.T) {
	const brokenRange = "not-a-range"
	world := NewWorld(t)
	world.Install(t, Product(t), Extension(t, "broken-ext", brokenRange))

	entry := ComponentsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility), "extensions"))["broken-ext"]
	if entry == nil {
		t.Fatal("the extension with an unparseable range is missing")
	}
	if got := String(entry, "conclusion"); got != updater.ConclusionIncompatible {
		t.Fatalf("unparseable range conclusion = %q, want %q", got, updater.ConclusionIncompatible)
	}
	if reason := String(entry, "reason"); !strings.Contains(reason, brokenRange) {
		t.Fatalf("unparseable range reason %q does not name %q", reason, brokenRange)
	}
}

// TestCompatibility__unreadable_package_keeps_the_entry_and_invents_no_range
// checks that an extension whose package cannot be fetched keeps its entry, is
// marked unavailable with a reason, and reports no invented range or conclusion
// (C-3, C-7).
func TestCompatibility__unreadable_package_keeps_the_entry_and_invents_no_range(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t), Extension(t, "compatible-ext", ">=1.0 <2.0"))
	// One package disappears from the artifact store after the install.
	world.Artifacts = extension.MemoryArtifacts{}

	entry := ComponentsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility), "extensions"))["compatible-ext"]
	if entry == nil {
		t.Fatal("the extension whose package is unreadable is missing from the item")
	}
	if entry["available"] != false {
		t.Fatalf("the unreadable extension reports available = %v, want false", entry["available"])
	}
	if reason := String(entry, "reason"); strings.TrimSpace(reason) == "" {
		t.Fatal("the unreadable extension carries no reason")
	}
	if got := String(entry, "conclusion"); got != updater.ConclusionUnknown {
		t.Fatalf("the unreadable extension conclusion = %q, want %q", got, updater.ConclusionUnknown)
	}
	if got := String(entry, "targetRange"); got != "" {
		t.Fatalf("the unreadable extension reports the invented range %q", got)
	}
	if got := String(entry, "componentPhase"); got != extension.PhaseInstalled {
		t.Fatalf("the unreadable extension component phase = %q, want %q", got, extension.PhaseInstalled)
	}
}

// TestCompatibility__corrupt_package_content_is_unknown_with_a_reason checks
// that content the artifact reader rejects is reported as unknown rather than
// drawing a conclusion from partial data (C-3, C-7).
func TestCompatibility__corrupt_package_content_is_unknown_with_a_reason(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t), Extension(t, "corrupt-ext", ">=1.0 <2.0"))
	world.Artifacts = extension.MemoryArtifacts{"corrupt-ext-package": []byte("not a package archive")}

	entry := ComponentsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility), "extensions"))["corrupt-ext"]
	if entry == nil {
		t.Fatal("the extension whose package is corrupt is missing from the item")
	}
	if entry["available"] != false {
		t.Fatalf("the corrupt extension reports available = %v, want false", entry["available"])
	}
	if got := String(entry, "conclusion"); got != updater.ConclusionUnknown {
		t.Fatalf("the corrupt extension conclusion = %q, want %q", got, updater.ConclusionUnknown)
	}
	if got := String(entry, "targetRange"); got != "" {
		t.Fatalf("the corrupt extension reports the invented range %q", got)
	}
	if reason := String(entry, "reason"); strings.TrimSpace(reason) == "" {
		t.Fatal("the corrupt extension carries no reason")
	}
}

// TestCompatibility__component_without_a_package_is_skipped checks that an
// adopted component which names no package is not judged (C-3, C-17).
func TestCompatibility__component_without_a_package_is_skipped(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	create(t, world.Cluster, kernelResource(t, "SystemComponent"), map[string]any{
		"apiVersion": apiGroupVersion(),
		"kind":       "SystemComponent",
		"metadata":   map[string]any{"name": "adopted"},
		"spec":       map[string]any{"package": map[string]any{}},
		"status":     map[string]any{"phase": string(extension.PhaseInstalled)},
	})

	entries := ComponentsOf(t, ListOf(t, ValueOf(t,
		ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemCompatibility), "extensions"))
	if _, found := entries["adopted"]; found {
		t.Fatalf("the adopted component without a package is judged: %v", SortedKeys(entries))
	}
	if _, found := entries["kos-updater"]; !found {
		t.Fatalf("the product's own entry is missing: %v", SortedKeys(entries))
	}
}

// TestReadings__unknown_item_is_refused_as_a_missing_capability checks that the
// product refuses an item it does not declare instead of inventing a value
// (C-7).
func TestReadings__unknown_item_is_refused_as_a_missing_capability(t *testing.T) {
	world := NewWorld(t)
	readings := &updater.Readings{Dynamic: world.Cluster, Now: func() time.Time { return Clock }}
	_, failure := readings.Read(context.Background(), Owner, extension.PageItem{ID: "not-declared"})
	if failure == nil {
		t.Fatal("the undeclared item was read without a failure")
	}
	if failure.Code != controlplane.CodeCapabilityMissing {
		t.Fatalf("undeclared item failure code = %q, want %q", failure.Code, controlplane.CodeCapabilityMissing)
	}
}

// apiGroupVersion is the API version the fake client stores kernel objects
// under.
func apiGroupVersion() string {
	return api.Group + "/" + v1beta1.GroupVersion.Version
}

// conditionsOf indexes one projected condition list by the order the object
// stores it.
func conditionsOf(t *testing.T, entries []any) []map[string]any {
	t.Helper()
	conditions := make([]map[string]any, 0, len(entries))
	for index, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("condition %d is not an object: %v", index, raw)
		}
		conditions = append(conditions, entry)
	}
	return conditions
}

// presentedConditionOf finds one projected condition by type.
func presentedConditionOf(t *testing.T, conditions []map[string]any, conditionType string) (map[string]any, bool) {
	for _, condition := range conditions {
		if String(condition, "type") == conditionType {
			return condition, true
		}
	}
	return nil, false
}

// conditionOf finds one condition on a stored object by type.
func conditionOf(conditions []metav1.Condition, conditionType string) (metav1.Condition, bool) {
	for _, condition := range conditions {
		if condition.Type == conditionType {
			return condition, true
		}
	}
	return metav1.Condition{}, false
}
