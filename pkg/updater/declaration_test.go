package updater_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// componentSources are the source types UPDATER-C-1 names for the component
// page's items, read off the contract rather than off the implementation.
var componentSources = map[string]string{
	updater.ItemCapabilities:     extension.PageSourceObject,
	updater.ItemGaps:             extension.PageSourceComputed,
	updater.ItemInstallable:      extension.PageSourceComputed,
	updater.ItemExtensionState:   extension.PageSourceObject,
	updater.ItemBlockedProviders: extension.PageSourceObject,
}

// updateSources are the source types UPDATER-C-2 names for the update page's
// items.
var updateSources = map[string]string{
	updater.ItemVersions:        extension.PageSourceComputed,
	updater.ItemPreflight:       extension.PageSourceDatabase,
	updater.ItemBlockedUpgrades: extension.PageSourceComputed,
	updater.ItemCompatibility:   extension.PageSourceComputed,
}

// sourceTypes are C-53's seven source types; an item declares exactly one.
var sourceTypes = map[string]bool{
	extension.PageSourceObject:   true,
	extension.PageSourceComputed: true,
	extension.PageSourceMetric:   true,
	extension.PageSourceProbe:    true,
	extension.PageSourceRead:     true,
	extension.PageSourceLocal:    true,
	extension.PageSourceDatabase: true,
}

// TestDeclaration__component_and_update_items_partition_the_declared_lists
// checks that the two pages carry each item once: the union is the declared
// lists and the intersection is empty (C-1, C-2).
func TestDeclaration__component_and_update_items_partition_the_declared_lists(t *testing.T) {
	pages := declarationPages(t)
	components := pageOf(t, pages, updater.PageComponents)
	updates := pageOf(t, pages, updater.PageUpdates)

	if got, want := itemIDs(components), updater.ComponentItems; !Equal(got, want) {
		t.Fatalf("component page items = %v, want the declared list %v", got, want)
	}
	if got, want := itemIDs(updates), updater.UpdateItems; !Equal(got, want) {
		t.Fatalf("update page items = %v, want the declared list %v", got, want)
	}

	seen := make(map[string]bool, len(components.Items)+len(updates.Items))
	for _, item := range append(append([]extension.PageItem{}, components.Items...), updates.Items...) {
		if seen[item.ID] {
			t.Fatalf("item %q appears on both pages, want each item on exactly one", item.ID)
		}
		seen[item.ID] = true
	}
	union := make([]string, 0, len(seen))
	for id := range seen {
		union = append(union, id)
	}
	want := append(append([]string{}, updater.ComponentItems...), updater.UpdateItems...)
	sort.Strings(union)
	sort.Strings(want)
	if !Equal(union, want) {
		t.Fatalf("declared items = %v, want %v", union, want)
	}
}

// TestDeclaration__each_item_declares_the_source_its_contract_names checks that
// every declared item carries exactly one of C-53's source types and the type
// its own contract names (C-1, C-2).
func TestDeclaration__each_item_declares_the_source_its_contract_names(t *testing.T) {
	pages := declarationPages(t)
	for pageID, expected := range map[string]map[string]string{
		updater.PageComponents: componentSources,
		updater.PageUpdates:    updateSources,
	} {
		page := pageOf(t, pages, pageID)
		if len(page.Items) != len(expected) {
			t.Fatalf("page %q carries %d items, want %d", pageID, len(page.Items), len(expected))
		}
		for _, item := range page.Items {
			want := expected[item.ID]
			if want == "" {
				t.Fatalf("page %q declares item %q the contract does not name", pageID, item.ID)
			}
			if item.Source == "" {
				t.Fatalf("item %q carries no source type", item.ID)
			}
			if !sourceTypes[item.Source] {
				t.Fatalf("item %q declares source %q, which is not one of C-53's seven", item.ID, item.Source)
			}
			if item.Source != want {
				t.Fatalf("item %q declares source %q, want the contract's %q", item.ID, item.Source, want)
			}
			if strings.TrimSpace(item.Reference) == "" {
				t.Fatalf("item %q carries no reference", item.ID)
			}
			if !strings.HasPrefix(item.Reference, updater.Identifier+"/") {
				t.Fatalf("item %q reference %q is not namespaced by the product", item.ID, item.Reference)
			}
		}
	}
}

// TestDeclaration__component_page_is_read_only_and_offers_no_entry checks that
// the component page states why it is read-only and carries no action (C-1,
// C-6).
func TestDeclaration__component_page_is_read_only_and_offers_no_entry(t *testing.T) {
	page := pageOf(t, declarationPages(t), updater.PageComponents)
	if !page.ReadOnly {
		t.Fatalf("the component page is not read-only: %+v", page)
	}
	if strings.TrimSpace(page.ReadOnlyReason) == "" {
		t.Fatalf("the read-only component page states no reason: %+v", page)
	}
	if len(page.Actions) != 0 {
		t.Fatalf("the read-only component page offers %d actions: %+v", len(page.Actions), page.Actions)
	}
	for _, item := range page.Items {
		if item.Action != "" {
			t.Fatalf("component item %q names action %q, want none", item.ID, item.Action)
		}
	}
}

// TestDeclaration__update_page_offers_exactly_the_two_owner_writes checks the
// update page's two control-plane writes and the role they require (C-6).
func TestDeclaration__update_page_offers_exactly_the_two_owner_writes(t *testing.T) {
	page := pageOf(t, declarationPages(t), updater.PageUpdates)
	if page.ReadOnly {
		t.Fatalf("the update page is read-only, so it offers no entry: %+v", page)
	}
	want := map[string]string{
		updater.ActionPreflight: "/api/v1/upgrade-preflights",
		updater.ActionUpgrade:   "/api/v1/upgrade-requests",
	}
	if len(page.Actions) != len(want) {
		t.Fatalf("the update page offers %d actions, want the two C-6 writes: %+v", len(page.Actions), page.Actions)
	}
	for _, action := range page.Actions {
		path, known := want[action.ID]
		if !known {
			t.Fatalf("the update page offers action %q, which is not one of C-6's two writes", action.ID)
		}
		if action.Method != "POST" {
			t.Fatalf("action %q method = %q, want POST", action.ID, action.Method)
		}
		if action.Path != path {
			t.Fatalf("action %q writes %q, want %q", action.ID, action.Path, path)
		}
		if action.RequiredRole != string(write.RoleOwner) {
			t.Fatalf("action %q requires role %q, want the Owner alone", action.ID, action.RequiredRole)
		}
	}
	for _, item := range page.Items {
		if strings.TrimSpace(item.Reason) == "" {
			t.Fatalf("read-only update item %q states no reason", item.ID)
		}
		if item.Action != "" {
			t.Fatalf("update item %q names action %q, want no item-level entry", item.ID, item.Action)
		}
	}
}

// declarationPages returns the two pages the product declares.
func declarationPages(t *testing.T) []extension.Page {
	t.Helper()
	declaration := updater.Declaration()
	if declaration.Identifier != updater.Identifier {
		t.Fatalf("declaration identifier = %q, want %q", declaration.Identifier, updater.Identifier)
	}
	if len(declaration.Contributions.Pages) != 2 {
		t.Fatalf("the declaration contributes %d pages, want the two it owns", len(declaration.Contributions.Pages))
	}
	return declaration.Contributions.Pages
}

// pageOf returns one declared page by identity.
func pageOf(t *testing.T, pages []extension.Page, id string) extension.Page {
	t.Helper()
	for _, page := range pages {
		if page.ID == id {
			return page
		}
	}
	t.Fatalf("the declaration has no page %q", id)
	return extension.Page{}
}

// itemIDs returns one page's item identities in declaration order.
func itemIDs(page extension.Page) []string {
	ids := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	return ids
}
