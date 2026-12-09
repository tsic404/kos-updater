package updater_test

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/identity"
	"github.com/tsic404/kosd/pkg/pages"
	"github.com/tsic404/kosd/pkg/upgrade"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// TestPageRead__items_carry_the_declared_source_and_no_extra_entry checks the
// page the shell renders: every declared item appears once with its contract
// source, and no item carries an entry of its own (C-1, C-2, C-6).
func TestPageRead__items_carry_the_declared_source_and_no_extra_entry(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	world.RecordSource = &StaticRecords{}
	shell := world.PageShell(t)

	for pageID, expected := range map[string]map[string]string{
		updater.PageComponents: componentSources,
		updater.PageUpdates:    updateSources,
	} {
		items := ItemsByID(t, ReadPage(t, shell, Owner, pageID))
		if len(items) != len(expected) {
			t.Fatalf("page %q carries %d items, want %d: %v", pageID, len(items), len(expected), SortedKeys(items))
		}
		for id, item := range items {
			if got := String(item, "source"); got != expected[id] {
				t.Fatalf("item %q source = %q, want the contract's %q", id, got, expected[id])
			}
			if _, found := item["entry"]; found {
				t.Fatalf("item %q carries its own entry %v, want none", id, item["entry"])
			}
			if action := String(item, "action"); action != "" {
				t.Fatalf("item %q names action %q, want none", id, action)
			}
		}
	}
}

// TestUpdatePage__owner_sees_the_preflight_and_upgrade_entries checks the two
// control-plane writes the Owner gets and that no item adds a third entry
// (C-6).
func TestUpdatePage__owner_sees_the_preflight_and_upgrade_entries(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.RecordSource = &StaticRecords{}
	page := ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)

	if page.ReadOnly {
		t.Fatalf("the update page is read-only, so it offers no entry at all: %+v", page)
	}
	want := map[string]string{
		updater.ActionPreflight: "/api/v1/upgrade-preflights",
		updater.ActionUpgrade:   "/api/v1/upgrade-requests",
	}
	if got := actionIDs(page); !Equal(got, SortedKeys(want)) {
		t.Fatalf("the Owner sees entries %v, want C-6's two %v", got, SortedKeys(want))
	}
	for _, action := range page.Actions {
		if got := action.Entry.Path; got != want[action.ID] {
			t.Fatalf("entry %q writes %q, want %q", action.ID, got, want[action.ID])
		}
		if action.Entry.Method != "POST" {
			t.Fatalf("entry %q method = %q, want POST", action.ID, action.Entry.Method)
		}
	}
	if len(page.Items) != len(updater.UpdateItems) {
		t.Fatalf("the update page carries %d items, want %d", len(page.Items), len(updater.UpdateItems))
	}
	for _, item := range page.Items {
		if item.Entry != nil {
			t.Fatalf("item %q carries its own entry %+v, want only the page-level entries", item.ID, item.Entry)
		}
	}
}

// TestUpdatePage__member_and_guest_see_the_items_without_the_write_entries
// checks that the same page renders for the other signed-in roles minus the two
// writes (C-6).
func TestUpdatePage__member_and_guest_see_the_items_without_the_write_entries(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.RecordSource = &StaticRecords{}
	shell := world.PageShell(t)
	for name, session := range map[string]identity.Session{
		"Member": Member,
		"Guest":  Guest,
	} {
		page := ReadPage(t, shell, session, updater.PageUpdates)
		if len(page.Actions) != 0 {
			t.Fatalf("%s sees %d entries on the update page, want none: %v", name, len(page.Actions), page.Actions)
		}
		if len(page.Items) != len(updater.UpdateItems) {
			t.Fatalf("%s sees %d items, want the %d the Owner sees", name, len(page.Items), len(updater.UpdateItems))
		}
		for _, item := range page.Items {
			if item.Entry != nil {
				t.Fatalf("%s sees item %q with entry %+v, want no entry", name, item.ID, item.Entry)
			}
		}
	}
}

// TestComponentPage__renders_every_declared_item_read_only checks the read-only
// component page as the shell renders it (C-1, C-6).
func TestComponentPage__renders_every_declared_item_read_only(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	page := ReadPage(t, world.PageShell(t), Owner, updater.PageComponents)

	if !page.ReadOnly {
		t.Fatalf("the component page is not read-only: %+v", page)
	}
	if strings.TrimSpace(page.ReadOnlyReason) == "" {
		t.Fatalf("the read-only component page states no reason: %+v", page)
	}
	if len(page.Actions) != 0 {
		t.Fatalf("the read-only component page offers %d entries: %v", len(page.Actions), page.Actions)
	}
	if len(page.Items) != len(updater.ComponentItems) {
		t.Fatalf("the component page carries %d items, want %d: %v", len(page.Items), len(updater.ComponentItems), page.Items)
	}
	for _, item := range page.Items {
		if item.Entry != nil {
			t.Fatalf("component item %q carries a modification entry: %+v", item.ID, item.Entry)
		}
		if item.Action != "" {
			t.Fatalf("component item %q names action %q, want none", item.ID, item.Action)
		}
	}
}

// TestPages__offer_no_force_eviction_entry checks that a platform upgrade which
// stops a node-local application is reported without offering a way to force
// the eviction (C-6).
func TestPages__offer_no_force_eviction_entry(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	record := PlatformRecord("record-a", "v1.38.0", "10m", "10m", []string{"team/shop"}, []string{"node-a"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	shell := world.PageShell(t)
	for _, read := range []struct {
		page    string
		session identity.Session
	}{
		{updater.PageUpdates, Owner},
		{updater.PageComponents, Owner},
	} {
		page := ReadPage(t, shell, read.session, read.page)
		for _, action := range page.Actions {
			if _, known := map[string]bool{
				updater.ActionPreflight: true,
				updater.ActionUpgrade:   true,
			}[action.ID]; !known {
				t.Fatalf("page %q offers entry %q, which C-6 does not give", read.page, action.ID)
			}
		}
		assertNoBannedEntry(t, read.page, page, []string{"force", "evict", "驱逐", "强制"})
	}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, shell, Owner, updater.PageUpdates)), updater.ItemPreflight)
	if got, want := StringsOf(t, ListOf(t, value, "affectedApplications")), record.Result.AffectedApplications; !Equal(got, want) {
		t.Fatalf("presented affected applications = %v, want the record's %v", got, want)
	}
}

// TestStaleSource__item_keeps_its_value_and_carries_the_marker checks that an
// item observed beyond the shared freshness bound stays on the page with its
// value and carries the stale marker (C-7, KOSD-C-13).
func TestStaleSource__item_keeps_its_value_and_carries_the_marker(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Provider(t, "standard.example", Capability{Name: "storage.block", Version: "1", Scope: "node", State: "Verified"})
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")

	fresh := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents))
	if fresh[updater.ItemCapabilities]["stale"] != false {
		t.Fatalf("a fresh read is marked stale: %v", fresh[updater.ItemCapabilities])
	}

	// The source was observed one minute beyond the shared threshold.
	world.ReadNow = func() time.Time { return Clock.Add(-(controlplane.StaleThreshold + time.Minute)) }
	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageComponents))

	if len(items) != len(updater.ComponentItems) {
		t.Fatalf("component page has %d items, want the %d the contract declares: %v", len(items), len(updater.ComponentItems), SortedKeys(items))
	}
	stale, found := items[updater.ItemCapabilities]
	if !found {
		t.Fatal("the stale item is missing from the page")
	}
	if stale["stale"] != true {
		t.Fatalf("the item past the freshness bound is not marked stale: %v", stale)
	}
	if stale["observedAt"] == nil {
		t.Fatalf("the stale item carries no observation time: %v", stale)
	}
	value := ValueOf(t, items, updater.ItemCapabilities)
	if value["available"] != true {
		t.Fatalf("the stale item reports available = %v, want the value it observed", value["available"])
	}
	capabilities := ListOf(t, value, "capabilities")
	if len(capabilities) != 1 {
		t.Fatalf("the stale item carries %d capabilities, want the one provider registered", len(capabilities))
	}
	entry := capabilities[0].(map[string]any)
	if got := String(entry, "capability"); got != "storage.block" {
		t.Fatalf("stale capability = %q, want the registered name", got)
	}
	if got := String(entry, "state"); got != "Verified" {
		t.Fatalf("stale capability state = %q, want the verification result", got)
	}
}

// TestUnobservableSource__item_stays_with_an_unavailable_value_and_reason
// checks that a source the distribution cannot observe keeps its item on the
// page with a reason, while the other items keep their own values (C-7).
func TestUnobservableSource__item_stays_with_an_unavailable_value_and_reason(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t), Extension(t, "compatible-ext", ">=1.0 <2.0"))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")

	// The distribution exposes no extension package source, so the framework
	// range of the installed extensions cannot be observed.
	world.Artifacts = nil

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	if len(items) != len(updater.UpdateItems) {
		t.Fatalf("update page has %d items, want the %d the contract declares: %v", len(items), len(updater.UpdateItems), SortedKeys(items))
	}
	value := ValueOf(t, items, updater.ItemCompatibility)
	if value["available"] != false {
		t.Fatalf("the unobservable item reports available = %v, want false", value["available"])
	}
	if reason := String(value, "reason"); strings.TrimSpace(reason) == "" {
		t.Fatalf("the unavailable item carries no reason: %v", value)
	}

	versions := ValueOf(t, items, updater.ItemVersions)
	if versions["available"] != true {
		t.Fatalf("the version item reports available = %v, want the read value", versions["available"])
	}
	kos := ObjectOf(t, versions, "kos")
	if got := String(kos, "storageVersion"); got == "" {
		t.Fatalf("the version item carries no storage version: %v", kos)
	}
	cluster := ObjectOf(t, versions, "cluster")
	if nodes := ListOf(t, cluster, "nodes"); len(nodes) != 1 {
		t.Fatalf("the version item lists %d nodes, want the one node", len(nodes))
	}
}

// TestUpdatePage__before_a_preflight_versions_read_and_impact_items_state_why_they_are_unavailable
// checks the page before any record: both record-backed items stay with an
// unavailable value and their own reason, the version item reads both axes, and
// no downtime is presented as zero (C-4, C-7, C-8).
func TestUpdatePage__before_a_preflight_versions_read_and_impact_items_state_why_they_are_unavailable(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	world.RecordSource = &StaticRecords{}

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	if len(items) != len(updater.UpdateItems) {
		t.Fatalf("update page carries %d items, want the %d the contract declares: %v", len(items), len(updater.UpdateItems), SortedKeys(items))
	}

	versions := ValueOf(t, items, updater.ItemVersions)
	if versions["available"] != true {
		t.Fatalf("the version item is unavailable before a preflight: %v", versions)
	}
	kos := ObjectOf(t, versions, "kos")
	if got := String(kos, "storageVersion"); got == "" {
		t.Fatalf("the version item carries no storage version: %v", kos)
	}
	if len(ListOf(t, kos, "apiVersions")) == 0 {
		t.Fatalf("the version item carries no served API version: %v", kos)
	}
	if got, want := StringsOf(t, ListOf(t, kos, "frameworkVersions")),
		sortedCopy(extension.SupportedFrameworks()); !Equal(got, want) {
		t.Fatalf("presented framework versions = %v, want the served set %v", got, want)
	}
	nodes := nodesOf(t, ObjectOf(t, versions, "cluster"))
	node, found := nodes["node-a"]
	if !found {
		t.Fatalf("the version item omits node-a: %v", SortedKeys(nodes))
	}
	if got := String(node, "kubeletVersion"); got != "v1.37.0" {
		t.Fatalf("presented kubelet version = %q, want v1.37.0", got)
	}
	if got := String(node, "osImage"); got != "KOS 1.1" {
		t.Fatalf("presented OS image = %q, want KOS 1.1", got)
	}

	for _, id := range []string{updater.ItemPreflight, updater.ItemBlockedUpgrades} {
		value := ValueOf(t, items, id)
		if value["available"] != false {
			t.Fatalf("item %q before any record reports available = %v, want false", id, value["available"])
		}
		if reason := strings.TrimSpace(String(value, "reason")); reason == "" {
			t.Fatalf("item %q before any record carries no reason: %v", id, value)
		}
		for _, key := range []string{"declaredDowntime", "estimatedDowntime"} {
			if raw, present := value[key]; present {
				t.Fatalf("item %q before any record presents %s = %v, want no downtime value rather than zero", id, key, raw)
			}
		}
	}
}

// TestUpdatePage__blocked_state_offers_no_continue_eviction_or_application_upgrade_entry
// checks that a blocked upgrade keeps its conclusion on the page and offers no
// entry beyond the two control-plane writes (C-5, C-6, C-8).
func TestUpdatePage__blocked_state_offers_no_continue_eviction_or_application_upgrade_entry(t *testing.T) {
	world := blockedWorld(t)
	shell := world.PageShell(t)

	updates := ReadPage(t, shell, Owner, updater.PageUpdates)
	assertOnlyTheTwoWrites(t, updates)
	assertNoBannedEntry(t, updater.PageUpdates, updates,
		[]string{"force", "evict", "驱逐", "强制", "applications", "appstore", "app-upgrade", "应用升级"})

	components := ReadPage(t, shell, Owner, updater.PageComponents)
	if len(components.Actions) != 0 {
		t.Fatalf("the read-only component page offers %d entries: %v", len(components.Actions), components.Actions)
	}
	assertNoBannedEntry(t, updater.PageComponents, components,
		[]string{"force", "evict", "驱逐", "强制", "applications", "appstore", "app-upgrade", "应用升级"})

	items := ItemsByID(t, updates)
	blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
	if blocked["blocked"] != true || len(ListOf(t, blocked, "dependents")) == 0 {
		t.Fatalf("the blocked page does not present the block and its dependents: %v", blocked)
	}
	if len(ListOf(t, blocked, "removedFrameworkVersions")) == 0 {
		t.Fatalf("the blocked page presents no removed framework version: %v", blocked)
	}
}

// TestUpdatePage__member_reads_the_blocked_conclusion_without_write_entries
// checks that a Member reads the same conclusion as the Owner with no write
// entry on the page or on an item (C-6, C-8).
func TestUpdatePage__member_reads_the_blocked_conclusion_without_write_entries(t *testing.T) {
	world := blockedWorld(t)
	shell := world.PageShell(t)

	ownerItems := ItemsByID(t, ReadPage(t, shell, Owner, updater.PageUpdates))
	memberPage := ReadPage(t, shell, Member, updater.PageUpdates)
	memberItems := ItemsByID(t, memberPage)
	if len(memberItems) != len(updater.UpdateItems) {
		t.Fatalf("Member sees %d update items, want the %d the Owner sees", len(memberItems), len(updater.UpdateItems))
	}

	ownerBlocked := ValueOf(t, ownerItems, updater.ItemBlockedUpgrades)
	memberBlocked := ValueOf(t, memberItems, updater.ItemBlockedUpgrades)
	if memberBlocked["available"] != true || memberBlocked["blocked"] != true {
		t.Fatalf("Member does not read the blocked conclusion: %v", memberBlocked)
	}
	if got, want := StringsOf(t, ListOf(t, memberBlocked, "removedFrameworkVersions")),
		StringsOf(t, ListOf(t, ownerBlocked, "removedFrameworkVersions")); !Equal(got, want) {
		t.Fatalf("Member sees removed framework versions %v, want the Owner's %v", got, want)
	}
	if got, want := SortedKeys(dependentsOf(t, ListOf(t, memberBlocked, "dependents"))),
		SortedKeys(dependentsOf(t, ListOf(t, ownerBlocked, "dependents"))); !Equal(got, want) {
		t.Fatalf("Member sees dependents %v, want the Owner's %v", got, want)
	}

	if len(memberPage.Actions) != 0 {
		t.Fatalf("Member sees %d write entries on the update page, want none: %v", len(memberPage.Actions), memberPage.Actions)
	}
	for _, item := range memberPage.Items {
		if item.Entry != nil {
			t.Fatalf("Member sees item %q with entry %+v, want no write entry", item.ID, item.Entry)
		}
	}
	assertNoBannedEntry(t, updater.PageUpdates, memberPage,
		[]string{"force", "evict", "驱逐", "强制", "applications", "appstore", "app-upgrade", "应用升级"})

	components := ReadPage(t, shell, Member, updater.PageComponents)
	if len(components.Actions) != 0 {
		t.Fatalf("Member sees %d entries on the read-only component page: %v", len(components.Actions), components.Actions)
	}
}

// blockedWorld installs the product beside one extension the target framework
// set strands and one it does not, and stores a blocked platform record naming
// the two axes with different values.
func blockedWorld(t *testing.T) *World {
	t.Helper()
	world := NewWorld(t)
	world.Install(t,
		Product(t),
		Extension(t, "legacy-ext", ">=1.0 <2.0"),
		Extension(t, "surviving-ext", ">=1.0 <3.0"),
	)
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	record := BlockedRecord("record-blocked", "v1.38.0", []string{"1.0"},
		[]upgrade.FrameworkDependent{
			{Component: "legacy-ext", Identifier: "legacy-ext", FrameworkVersion: ">=1.0 <2.0"},
		}, "20m", "20m", []string{"team/shop"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}
	return world
}

// assertOnlyTheTwoWrites checks that the page offers only C-6's two control
// plane writes as POST entries and no item-level entry.
func assertOnlyTheTwoWrites(t *testing.T, page pages.Page) {
	t.Helper()
	want := map[string]string{
		updater.ActionPreflight: "/api/v1/upgrade-preflights",
		updater.ActionUpgrade:   "/api/v1/upgrade-requests",
	}
	if len(page.Actions) != len(want) {
		t.Fatalf("the update page offers %d actions, want only the two control-plane writes: %v", len(page.Actions), page.Actions)
	}
	for _, action := range page.Actions {
		path, known := want[action.ID]
		if !known {
			t.Fatalf("the update page offers action %q, which is not one of the two writes", action.ID)
		}
		if action.Entry.Path != path {
			t.Fatalf("action %q writes %q, want %q", action.ID, action.Entry.Path, path)
		}
		if action.Entry.Method != "POST" {
			t.Fatalf("action %q method = %q, want POST", action.ID, action.Entry.Method)
		}
	}
	for _, item := range page.Items {
		if item.Entry != nil {
			t.Fatalf("item %q carries its own entry %+v, beyond the page's two writes", item.ID, item.Entry)
		}
	}
}

// assertNoBannedEntry scans every projected entry and item for a path or action
// naming a banned capability, so an entry added under another identity still
// fails.
func assertNoBannedEntry(t *testing.T, pageID string, page pages.Page, banned []string) {
	t.Helper()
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
			t.Fatalf("page %q offers entry %q at %q, which the contract forbids", pageID, action.ID, action.Entry.Path)
		}
	}
	for _, item := range page.Items {
		if item.Entry == nil {
			continue
		}
		if offends(item.Action, item.Entry.Path) {
			t.Fatalf("page %q item %q carries an entry at %q that the contract forbids", pageID, item.ID, item.Entry.Path)
		}
	}
}

// actionIDs renders one page's entry identities, sorted.
func actionIDs(page pages.Page) []string {
	ids := make([]string, 0, len(page.Actions))
	for _, action := range page.Actions {
		ids = append(ids, action.ID)
	}
	sort.Strings(ids)
	return ids
}

// nodesOf indexes the presented cluster nodes by name.
func nodesOf(t *testing.T, cluster map[string]any) map[string]map[string]any {
	t.Helper()
	nodes := make(map[string]map[string]any)
	for index, raw := range ListOf(t, cluster, "nodes") {
		node, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("node %d is not an object: %v", index, raw)
		}
		nodes[String(node, "name")] = node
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
		dependents[String(entry, "component")] = entry
	}
	return dependents
}

// sortedCopy returns a sorted copy of one string list.
func sortedCopy(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}
