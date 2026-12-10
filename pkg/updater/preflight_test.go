package updater_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/pages"
	"github.com/tsic404/kosd/pkg/upgrade"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// TestPreflight__before_any_record_both_items_stay_unavailable_with_a_reason
// checks that both record-backed items stay on the page with an unavailable
// value and a reason of their own when no record exists (C-4, C-7).
func TestPreflight__before_any_record_both_items_stay_unavailable_with_a_reason(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	world.RecordSource = &StaticRecords{}

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	if len(items) != len(updater.UpdateItems) {
		t.Fatalf("update page carries %d items, want the %d the contract declares: %v", len(items), len(updater.UpdateItems), SortedKeys(items))
	}
	for _, id := range []string{updater.ItemPreflight, updater.ItemBlockedUpgrades} {
		value := ValueOf(t, items, id)
		if value["available"] != false {
			t.Fatalf("item %q before any record reports available = %v, want false", id, value["available"])
		}
		if reason := String(value, "reason"); len(reason) == 0 {
			t.Fatalf("item %q before any record carries no reason: %v", id, value)
		}
		for _, key := range []string{"recordId", "declaredDowntime", "estimatedDowntime", "blocked"} {
			if raw, present := value[key]; present {
				t.Fatalf("item %q before any record presents %s = %v, want no value of its own", id, key, raw)
			}
		}
	}
}

// TestPreflight__after_a_record_presents_affected_applications_and_downtime
// checks that the presented affected applications, declared and estimated
// downtime equal the stored record (C-4).
func TestPreflight__after_a_record_presents_affected_applications_and_downtime(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	record := PlatformRecord("record-platform", "v1.38.0", "20m", "18m",
		[]string{"team/cache", "team/shop"}, []string{"node-a"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemPreflight)
	if value["available"] != true {
		t.Fatalf("the preflight item is unavailable after a record: %v", value)
	}
	if got := String(value, "recordId"); got != record.ID {
		t.Fatalf("preflight item record = %q, want the stored %q", got, record.ID)
	}
	if got, want := StringsOf(t, ListOf(t, value, "affectedApplications")), record.Result.AffectedApplications; !Equal(got, want) {
		t.Fatalf("presented affected applications = %v, want the record's %v", got, want)
	}
	if got, want := String(value, "declaredDowntime"), record.Result.DeclaredDowntime; got != want {
		t.Fatalf("presented declared downtime = %q, want the record's %q", got, want)
	}
	if got, want := String(value, "estimatedDowntime"), record.Result.EstimatedDowntime; got != want {
		t.Fatalf("presented estimated downtime = %q, want the record's %q", got, want)
	}
	if got, want := String(value, "targetVersion"), record.Result.TargetVersion; got != want {
		t.Fatalf("presented target version = %q, want the record's %q", got, want)
	}
}

// TestPreflight__a_record_without_an_estimate_presents_no_zero_downtime checks
// C-8's rule that an estimate the preflight never made is not presented as
// zero, and that the node target version and the removed framework API version
// stay on their own axes.
func TestPreflight__a_record_without_an_estimate_presents_no_zero_downtime(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	// The node axis moves to v1.38.0; the framework axis removes 1.0. The two
	// values differ, so the case can tell which axis the page used.
	record := BlockedRecord("record-no-estimate", "v1.38.0", []string{"1.0"},
		[]upgrade.FrameworkDependent{
			{Component: "legacy-ext", Identifier: "legacy-ext", FrameworkVersion: ">=1.0 <2.0"},
		}, "20m", "", []string{"team/shop"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	preflight := ValueOf(t, items, updater.ItemPreflight)
	if got := String(preflight, "declaredDowntime"); got != "20m" {
		t.Fatalf("presented declared downtime = %q, want the record's 20m", got)
	}
	if raw, present := preflight["estimatedDowntime"]; present {
		t.Fatalf("a record without an estimate presents estimatedDowntime = %v, want the field absent rather than zero", raw)
	}
	if got := String(preflight, "targetVersion"); got != "v1.38.0" {
		t.Fatalf("presented target version = %q, want the node axis value v1.38.0", got)
	}

	blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
	if got, want := StringsOf(t, ListOf(t, blocked, "removedFrameworkVersions")), []string{"1.0"}; !Equal(got, want) {
		t.Fatalf("presented removed framework versions = %v, want the framework axis value %v", got, want)
	}
	if _, present := blocked["targetVersion"]; present {
		t.Fatalf("the blocked item presents a node target version: %v", blocked)
	}
	if _, present := preflight["removedFrameworkVersions"]; present {
		t.Fatalf("the preflight item presents the framework axis: %v", preflight)
	}
}

// TestPreflight__extension_upgrade_presents_the_contribution_difference checks
// C-4's third presented value: an extension upgrade reports each target's
// contribution difference, and the page shows exactly what the record stored.
func TestPreflight__extension_upgrade_presents_the_contribution_difference(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	record := ExtensionRecord("record-extension", "5m", "5m", []upgrade.ComponentOutcome{{
		Component: "kos-updater",
		From:      "kos-updater-package",
		To:        "kos-updater-next",
		Changes: []extension.ContributionChange{{
			Class:   "pages",
			Removed: []string{"updates"},
			Added:   []string{"settings"},
		}},
	}}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemPreflight)
	if value["available"] != true {
		t.Fatalf("the preflight item is unavailable after an extension record: %v", value)
	}
	presented := ComponentsOf(t, ListOf(t, value, "components"))
	if len(presented) != 1 {
		t.Fatalf("presented components = %v, want the one target the record holds", SortedKeys(presented))
	}
	target := presented["kos-updater"]
	if target == nil {
		t.Fatal("the page does not present the record's component")
	}
	recorded := record.Result.Components[0]
	if got, want := String(target, "from"), recorded.From; got != want {
		t.Fatalf("presented from = %q, want the record's %q", got, want)
	}
	if got, want := String(target, "to"), recorded.To; got != want {
		t.Fatalf("presented to = %q, want the record's %q", got, want)
	}
	changes := ListOf(t, target, "changes")
	if len(changes) != len(recorded.Changes) {
		t.Fatalf("presented changes = %v, want the record's %+v", changes, recorded.Changes)
	}
	change := changes[0].(map[string]any)
	if got, want := String(change, "class"), recorded.Changes[0].Class; got != want {
		t.Fatalf("presented change class = %q, want %q", got, want)
	}
	if got, want := StringsOf(t, ListOf(t, change, "removed")), recorded.Changes[0].Removed; !Equal(got, want) {
		t.Fatalf("presented removed = %v, want %v", got, want)
	}
	if got, want := StringsOf(t, ListOf(t, change, "added")), recorded.Changes[0].Added; !Equal(got, want) {
		t.Fatalf("presented added = %v, want %v", got, want)
	}
}

// TestPreflight__missing_record_source_states_the_reason checks that a control
// plane with no record source keeps the item on the page and states why it
// carries no value (C-7).
func TestPreflight__missing_record_source_states_the_reason(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemPreflight)
	if value["available"] != false {
		t.Fatalf("the item with no record source reports available = %v, want false", value["available"])
	}
	if reason := String(value, "reason"); len(reason) == 0 {
		t.Fatalf("the item with no record source carries no reason: %v", value)
	}
}

// TestPreflight__record_source_failure_states_the_reason checks that a record
// source that fails is reported as unreadable rather than as an empty preflight
// (C-7).
func TestPreflight__record_source_failure_states_the_reason(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.RecordSource = &StaticRecords{Failure: errors.New("预检库不可用")}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemPreflight)
	if value["available"] != false {
		t.Fatalf("the item with a failing source reports available = %v, want false", value["available"])
	}
	if reason := String(value, "reason"); len(reason) == 0 {
		t.Fatalf("the item with a failing source carries no reason: %v", value)
	}
}

// TestPreflight__upgrade_run_is_presented_with_nodes_and_differences checks that
// the upgrade write which referenced a record is presented with its node
// outcomes and differences (C-88).
func TestPreflight__upgrade_run_is_presented_with_nodes_and_differences(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	record := PlatformRecord("record-upgrade", "v1.38.0", "20m", "20m", []string{"team/shop"}, []string{"node-a"}, Clock)
	record.Upgrade = &upgrade.UpgradeRun{
		RecordID:    record.ID,
		StartedAt:   Clock,
		UpdatedAt:   Clock.Add(time.Minute),
		Differences: []string{"node-a 目标版本与记录不同"},
		Nodes: []upgrade.NodeUpgrade{{
			Node: "node-a", Version: "v1.38.0", Result: "restored",
		}},
	}
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	value := ValueOf(t, ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)), updater.ItemPreflight)
	run := ObjectOf(t, value, "upgrade")
	if got, want := StringsOf(t, ListOf(t, run, "differences")), record.Upgrade.Differences; !Equal(got, want) {
		t.Fatalf("presented differences = %v, want the record's %v", got, want)
	}
	var node map[string]any
	for _, raw := range ListOf(t, run, "nodes") {
		entry := raw.(map[string]any)
		if String(entry, "node") == "node-a" {
			node = entry
		}
	}
	if node == nil {
		t.Fatalf("the upgrade run omits node-a: %v", run["nodes"])
	}
	if got, want := String(node, "version"), "v1.38.0"; got != want {
		t.Fatalf("node version = %q, want %q", got, want)
	}
	if got, want := String(node, "result"), "restored"; got != want {
		t.Fatalf("node result = %q, want %q", got, want)
	}
}

// TestPreflightAndBlocked__stale_marker_follows_the_record_observation_time
// checks that both record-backed items keep the record's observation time and
// only pass the shared freshness bound when that time does (C-4, C-7,
// KOSD-C-13).
func TestPreflightAndBlocked__stale_marker_follows_the_record_observation_time(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	record := BlockedRecord("record-age", "v1.38.0", []string{"1.0"},
		[]upgrade.FrameworkDependent{{Component: "legacy-ext", Identifier: "legacy-ext", FrameworkVersion: ">=1.0 <2.0"}},
		"20m", "20m", []string{"team/shop"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	fresh := Clock.Add(controlplane.StaleThreshold)
	world.ReadNow = func() time.Time { return fresh }
	world.ShellNow = func() time.Time { return fresh }
	inside := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	for _, id := range []string{updater.ItemPreflight, updater.ItemBlockedUpgrades} {
		item := inside[id]
		if item["stale"] != false {
			t.Fatalf("item %q inside the freshness bound is marked stale: %v", id, item)
		}
		if got := ObservedAtOf(t, item); !got.Equal(record.ObservedAt) {
			t.Fatalf("item %q observed at %s, want the record's %s", id, got, record.ObservedAt)
		}
	}

	// One second past the bound the same items stay on the page, keep the
	// record's observation time and carry the marker; a read that stamped its own
	// clock would move the observation time forward and never mark them.
	stale := Clock.Add(controlplane.StaleThreshold + time.Second)
	world.ReadNow = func() time.Time { return stale }
	world.ShellNow = func() time.Time { return stale }
	after := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	for _, id := range []string{updater.ItemPreflight, updater.ItemBlockedUpgrades} {
		item := after[id]
		if item["stale"] != true {
			t.Fatalf("item %q past the freshness bound is not marked stale: %v", id, item)
		}
		if got := ObservedAtOf(t, item); !got.Equal(record.ObservedAt) {
			t.Fatalf("item %q observed at %s, want the record's %s", id, got, record.ObservedAt)
		}
		// Stale is not unavailable: the item keeps the value it observed, with
		// the record identity and the fields that tell the two items apart
		// (C-4, C-7).
		value := ValueOf(t, after, id)
		if value["available"] != true {
			t.Fatalf("item %q past the freshness bound reports available = %v, want the observed value", id, value["available"])
		}
		if got, want := String(value, "recordId"), record.ID; got != want {
			t.Fatalf("item %q past the freshness bound presents record %q, want %q", id, got, want)
		}
		switch id {
		case updater.ItemPreflight:
			if got, want := String(value, "targetVersion"), record.Result.TargetVersion; got != want {
				t.Fatalf("the stale preflight item presents target %q, want the record's %q", got, want)
			}
			if got, want := StringsOf(t, ListOf(t, value, "affectedApplications")), record.Result.AffectedApplications; !Equal(got, want) {
				t.Fatalf("the stale preflight item presents applications %v, want the record's %v", got, want)
			}
			if got, want := String(value, "declaredDowntime"), record.Result.DeclaredDowntime; got != want {
				t.Fatalf("the stale preflight item presents downtime %q, want the record's %q", got, want)
			}
		case updater.ItemBlockedUpgrades:
			if value["blocked"] != true {
				t.Fatalf("the stale blocked item reports blocked = %v, want the stored conclusion", value["blocked"])
			}
			if got, want := StringsOf(t, ListOf(t, value, "removedFrameworkVersions")), record.Result.RemovedFrameworkVersions; !Equal(got, sortedCopy(want)) {
				t.Fatalf("the stale blocked item presents removed versions %v, want the record's %v", got, want)
			}
			if got, want := SortedKeys(dependentsOf(t, ListOf(t, value, "dependents"))), []string{"legacy-ext"}; !Equal(got, want) {
				t.Fatalf("the stale blocked item presents dependents %v, want %v", got, want)
			}
		}
	}
}

// TestPreflightAndBlocked__one_page_read_asks_the_record_source_once checks that
// one page read resolves one record for both items, so a record written between
// the two item reads cannot make the page show two upgrade plans (C-4, C-5).
func TestPreflightAndBlocked__one_page_read_asks_the_record_source_once(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	first := PlatformRecord("record-first", "v1.38.0", "20m", "20m", []string{"team/shop"}, []string{"node-a"}, Clock)
	second := PlatformRecord("record-second", "v1.39.0", "30m", "30m", []string{"team/cache"}, []string{"node-a"}, Clock)
	if first.ID == second.ID {
		t.Fatal("the two records share an identity, so the case would prove nothing")
	}
	source := &AdvancingRecords{Served: []upgrade.Record{first, second}}
	world.RecordSource = source

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	if source.Calls != 1 {
		t.Fatalf("one page read asked the record source %d times, want one shared snapshot", source.Calls)
	}
	preflight := ValueOf(t, items, updater.ItemPreflight)
	blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
	if got, want := String(preflight, "recordId"), first.ID; got != want {
		t.Fatalf("the preflight item presents record %q, want the first read's %q", got, want)
	}
	if got, want := String(blocked, "recordId"), first.ID; got != want {
		t.Fatalf("the blocked item presents record %q, want the same %q", got, want)
	}
	if got, want := String(preflight, "targetVersion"), first.Result.TargetVersion; got != want {
		t.Fatalf("the preflight item presents target %q, want the first record's %q", got, want)
	}
	if got, want := String(preflight, "declaredDowntime"), first.Result.DeclaredDowntime; got != want {
		t.Fatalf("the preflight item presents downtime %q, want the first record's %q", got, want)
	}
}

// TestPreflightAndBlocked__concurrent_reads_on_one_context_keep_their_own_record
// checks that two reads sharing one caller context but carrying their own read
// identity never swap records (C-4, C-5, KOSD-C-53).
func TestPreflightAndBlocked__concurrent_reads_on_one_context_keep_their_own_record(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	first := PlatformRecord("record-first", "v1.38.0", "20m", "20m", []string{"team/shop"}, []string{"node-a"}, Clock)
	second := PlatformRecord("record-second", "v1.39.0", "30m", "30m", []string{"team/cache"}, []string{"node-a"}, Clock)
	if first.ID == second.ID {
		t.Fatal("the two records share an identity, so the case would prove nothing")
	}
	source := &IdentityRecords{Served: []upgrade.Record{first, second}}
	world.RecordSource = source

	shell := world.PageShell(t)
	shared := context.Background()
	rendered := make([]pages.Page, 2)
	failures := make([]string, 2)
	var wait sync.WaitGroup
	for index := range rendered {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			page, failure := shell.Read(shared, Owner, updater.PageUpdates)
			if failure != nil {
				failures[index] = failure.Message
				return
			}
			rendered[index] = page
		}(index)
	}
	wait.Wait()
	for index, failure := range failures {
		if failure != "" {
			t.Fatalf("concurrent read %d failed: %s", index, failure)
		}
	}

	observed := source.Observations()
	if len(observed) != len(rendered) {
		t.Fatalf("two concurrent page reads asked the record source %d times, want one each", len(observed))
	}
	for index, observation := range observed {
		if !observation.Live {
			t.Fatalf("record read %d outside a live page read, so it cannot be grouped (record %q)", index, observation.Record.ID)
		}
	}
	if observed[0].ID == observed[1].ID {
		t.Fatalf("two concurrent reads share page read identity %d, so their records cannot be separated", observed[0].ID)
	}

	seen := make(map[string]bool, len(rendered))
	for index, page := range rendered {
		items := ItemsByID(t, page)
		preflight := ValueOf(t, items, updater.ItemPreflight)
		blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
		record := String(preflight, "recordId")
		if record != first.ID && record != second.ID {
			t.Fatalf("read %d presents record %q, want one of the two stored", index, record)
		}
		if got := String(blocked, "recordId"); got != record {
			t.Fatalf("read %d mixes records: the preflight item shows %q, the blocked item %q", index, record, got)
		}
		if got := String(preflight, "targetVersion"); got != first.Result.TargetVersion && got != second.Result.TargetVersion {
			t.Fatalf("read %d presents target %q from neither stored record", index, got)
		}
		if seen[record] {
			t.Fatalf("both concurrent reads present record %q, want each read its own", record)
		}
		seen[record] = true
	}
}

// TestPreflightAndBlocked__read_outside_a_page_read_does_not_group checks the
// safe fallback: a reader the shell did not hand a live read identity reads the
// record per item instead of guessing a group (C-4, C-5).
func TestPreflightAndBlocked__read_outside_a_page_read_does_not_group(t *testing.T) {
	world := NewWorld(t)
	world.Install(t, Product(t))
	first := PlatformRecord("record-first", "v1.38.0", "20m", "20m", []string{"team/shop"}, []string{"node-a"}, Clock)
	second := PlatformRecord("record-second", "v1.39.0", "30m", "30m", []string{"team/cache"}, []string{"node-a"}, Clock)
	source := &AdvancingRecords{Served: []upgrade.Record{first, second}}

	readings := &updater.Readings{Dynamic: world.Cluster, Artifacts: world.Artifacts, Preflights: source, Now: func() time.Time { return Clock }}
	ctx := context.Background()
	for _, item := range updater.Declaration().Contributions.Pages[1].Items {
		if _, failure := readings.Read(ctx, Owner, item); failure != nil {
			t.Fatalf("read item %q: %s", item.ID, failure.Message)
		}
	}
	if source.Calls != 2 {
		t.Fatalf("two record-backed items outside a page read asked the source %d times, want one each", source.Calls)
	}
}

// TestBlockedUpgrades__lists_the_recorded_dependents_and_offers_no_continue_entry
// checks the record-to-page half of UPDATER-AC-29: the exact removed framework
// versions and the exact dependents the record holds, and only the two control
// plane writes as entries (C-5, C-6).
func TestBlockedUpgrades__lists_the_recorded_dependents_and_offers_no_continue_entry(t *testing.T) {
	world := NewWorld(t)
	world.Install(t,
		Product(t),
		Extension(t, "legacy-ext", ">=1.0 <2.0"),
		Extension(t, "surviving-ext", ">=1.0 <3.0"),
	)
	world.Node(t, "node-a", "v1.37.0", "KOS 1.1")
	dependents := []upgrade.FrameworkDependent{
		{Component: "legacy-ext", Identifier: "legacy-ext", FrameworkVersion: ">=1.0 <2.0"},
		{Component: "legacy-ext-two", Identifier: "legacy-ext-two", FrameworkVersion: ">=1.0 <1.5"},
	}
	record := BlockedRecord("record-blocked", "v1.38.0", []string{"1.0"}, dependents, "20m", "20m", []string{"team/shop"}, Clock)
	world.RecordSource = &StaticRecords{Served: []upgrade.Record{record}}

	page := ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates)
	items := ItemsByID(t, page)
	blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
	if blocked["available"] != true || blocked["blocked"] != true {
		t.Fatalf("the blocked item does not report the stored block: %v", blocked)
	}
	if got, want := String(blocked, "recordId"), record.ID; got != want {
		t.Fatalf("blocked item record = %q, want the stored %q", got, want)
	}
	if got, want := StringsOf(t, ListOf(t, blocked, "removedFrameworkVersions")),
		append([]string(nil), record.Result.RemovedFrameworkVersions...); !Equal(got, sortedCopy(want)) {
		t.Fatalf("presented removed framework versions = %v, want the record's %v", got, want)
	}
	presented := dependentsOf(t, ListOf(t, blocked, "dependents"))
	if got, want := SortedKeys(presented), []string{"legacy-ext", "legacy-ext-two"}; !Equal(got, want) {
		t.Fatalf("presented dependents = %v, want the record's %v", got, want)
	}
	for _, dependent := range dependents {
		entry := presented[dependent.Component]
		if got, want := String(entry, "identifier"), dependent.Identifier; got != want {
			t.Fatalf("dependent %q identifier = %q, want the record's %q", dependent.Component, got, want)
		}
		if got, want := String(entry, "frameworkVersion"), dependent.FrameworkVersion; got != want {
			t.Fatalf("dependent %q range = %q, want the record's %q", dependent.Component, got, want)
		}
	}

	// The only entries are C-6's two control-plane writes, both POST, and no
	// item carries its own entry.
	wantActions := map[string]string{
		updater.ActionPreflight: "/api/v1/upgrade-preflights",
		updater.ActionUpgrade:   "/api/v1/upgrade-requests",
	}
	if len(page.Actions) != len(wantActions) {
		t.Fatalf("the blocked page offers %d actions, want only the two control-plane writes: %v", len(page.Actions), page.Actions)
	}
	for _, action := range page.Actions {
		path, known := wantActions[action.ID]
		if !known {
			t.Fatalf("the blocked page offers action %q, which is not one of the two writes", action.ID)
		}
		if action.Entry.Path != path || action.Entry.Method != "POST" {
			t.Fatalf("action %q = %s %s, want POST %s", action.ID, action.Entry.Method, action.Entry.Path, path)
		}
	}
	for _, item := range page.Items {
		if item.Entry != nil {
			t.Fatalf("item %q carries its own entry %+v, so the page offers more than the two writes", item.ID, item.Entry)
		}
	}
}

// TestUpdatePage__blocked_preflight_names_removed_frameworks_and_dependents
// checks the update page from the version item down to a blocked preflight: the
// impact and the block come from one record, with the record's identity on both
// items (C-4, C-5, C-8).
func TestUpdatePage__blocked_preflight_names_removed_frameworks_and_dependents(t *testing.T) {
	world := blockedWorld(t)
	record := world.RecordSource.(*StaticRecords).Served[0]

	items := ItemsByID(t, ReadPage(t, world.PageShell(t), Owner, updater.PageUpdates))
	blocked := ValueOf(t, items, updater.ItemBlockedUpgrades)
	preflight := ValueOf(t, items, updater.ItemPreflight)

	if got, want := String(blocked, "recordId"), record.ID; got != want {
		t.Fatalf("blocked item presents record %q, want %q", got, want)
	}
	if got, want := String(preflight, "recordId"), record.ID; got != want {
		t.Fatalf("preflight item presents record %q, want the same %q", got, want)
	}
	if got := String(blocked, "recordId"); got != String(preflight, "recordId") {
		t.Fatalf("the two record-backed items present different records: %q and %q", String(blocked, "recordId"), got)
	}
	if got, want := StringsOf(t, ListOf(t, blocked, "removedFrameworkVersions")),
		append([]string(nil), record.Result.RemovedFrameworkVersions...); !Equal(got, sortedCopy(want)) {
		t.Fatalf("presented removed framework versions = %v, want the record's %v", got, want)
	}
	presented := dependentsOf(t, ListOf(t, blocked, "dependents"))
	for _, dependent := range record.Result.FrameworkDependents {
		entry := presented[dependent.Component]
		if entry == nil {
			t.Fatalf("the page omits the dependent %q: %v", dependent.Component, SortedKeys(presented))
		}
		if got, want := String(entry, "identifier"), dependent.Identifier; got != want {
			t.Fatalf("dependent %q identifier = %q, want %q", dependent.Component, got, want)
		}
	}

	if got, want := StringsOf(t, ListOf(t, preflight, "affectedApplications")), record.Result.AffectedApplications; !Equal(got, want) {
		t.Fatalf("presented affected applications = %v, want the record's %v", got, want)
	}
	if got, want := String(preflight, "declaredDowntime"), record.Result.DeclaredDowntime; got != want {
		t.Fatalf("presented declared downtime = %q, want %q", got, want)
	}
	if got, want := String(preflight, "estimatedDowntime"), record.Result.EstimatedDowntime; got != want {
		t.Fatalf("presented estimated downtime = %q, want %q", got, want)
	}
}

// ComponentsOf indexes one presented component list by component; a component
// presented twice is a failure, since one installed extension must yield one
// entry.
func ComponentsOf(t *testing.T, entries []any) map[string]map[string]any {
	t.Helper()
	components := make(map[string]map[string]any, len(entries))
	for index, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("component %d is not an object: %v", index, raw)
		}
		component := String(entry, "component")
		if component == "" {
			t.Fatalf("component %d names no component: %v", index, entry)
		}
		if _, duplicate := components[component]; duplicate {
			t.Fatalf("component %q is presented twice", component)
		}
		components[component] = entry
	}
	return components
}
