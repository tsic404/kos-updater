// Package packagecontract drives the artifact this repository ships through the
// kernel's in-process install evaluation: one archive and digest produced by
// updater.Build, installed as a component, withdrawn and installed again. It is
// a package contract, not a formal installation of a distribution; the runtime
// installation stays an independent acceptance entry.
package packagecontract

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/identity"
	"github.com/tsic404/kosd/pkg/pages"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-updater/pkg/updater"
)

var (
	owner = identity.Session{Username: "owner", Role: write.RoleOwner}
	order = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
)

// fixedReadings answers every declared item with one present value, so the
// contract can read a page and judge its item identities without the product's
// cluster readers. The value shapes themselves are covered by the product's
// unit tests.
type fixedReadings struct{}

// Read implements pages.Readings.
func (fixedReadings) Read(context.Context, identity.Session, extension.PageItem) (pages.Reading, *controlplane.Error) {
	return pages.Reading{Value: map[string]any{"available": true}, ObservedAt: order}, nil
}

// TestLifecycle__built_package_installs_withdraws_and_reinstalls_the_declared_pages
// installs the same built archive and digest three times over: installed, the
// component is withdrawn, then the same artifact is installed again. Both pages
// are listed and readable with exactly the declared items before and after, the
// withdrawn pages are neither listed nor readable, and the other product and
// the kernel baseline keep their identities (KOSD-AC-72).
func TestLifecycle__built_package_installs_withdraws_and_reinstalls_the_declared_pages(t *testing.T) {
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the product package: %v", err)
	}
	product := extension.Request{
		Name:    "kos-updater",
		Created: order,
		Package: &extension.Package{
			Reference: "kos-updater-package",
			Digest:    pkg.Digest.String(),
			Content:   archive,
		},
	}
	other := otherProduct(t)

	// Installed: both pages listed and readable with the declared items, next to
	// the other product's page.
	installed := install(t, product, other)
	installedShell := shellOf(installed.Registry)
	installedPages := readDeclaredPages(t, installedShell)
	installedOther := summaryFacts(t, installedShell.List(owner), "other-page")
	installedBaseline := capabilityIdentities(installed.Registry)
	if classes := installed.Registry.ObjectClasses(); len(classes) != 0 {
		t.Fatalf("a page-only product declares object classes: %+v", classes)
	}

	// Withdrawn: the two pages are neither listed nor readable, the other
	// product keeps its page, and the kernel baseline keeps its identity.
	removed := install(t, other)
	removedShell := shellOf(removed.Registry)
	removedSummaries := summaryByID(removedShell.List(owner))
	for id := range installedPages {
		if _, found := removedSummaries[id]; found {
			t.Fatalf("the uninstalled page %q is still listed", id)
		}
		page, failure := removedShell.Read(context.Background(), owner, id)
		if failure == nil {
			t.Fatalf("the uninstalled page %q is still readable: %+v", id, page)
		}
		if failure.Code != controlplane.CodeNotFound {
			t.Fatalf("reading the uninstalled page %q failed with %q, want %q", id, failure.Code, controlplane.CodeNotFound)
		}
	}
	if got := summaryFacts(t, removedShell.List(owner), "other-page"); !equalStrings(got, installedOther) {
		t.Fatalf("uninstalling kos-updater changed the other product's page: %v, want %v", got, installedOther)
	}
	if got := capabilityIdentities(removed.Registry); !equalStrings(got, installedBaseline) {
		t.Fatalf("uninstalling changed the kernel capability baseline: %v, want %v", got, installedBaseline)
	}
	if got, want := capabilityIdentities(removed.Registry), capabilityIdentitiesOf(extension.BaselineCapabilities()); !equalStrings(got, want) {
		t.Fatalf("the remaining registry capabilities = %v, want the kernel baseline %v", got, want)
	}
	if classes := removed.Registry.ObjectClasses(); len(classes) != 0 {
		t.Fatalf("a page-only product declares object classes: %+v", classes)
	}

	// Reinstalled: the same artifact restores the same pages with the same
	// declared items.
	reinstalled := install(t, product, other)
	reinstalledShell := shellOf(reinstalled.Registry)
	restored := readDeclaredPages(t, reinstalledShell)
	for id, installedItems := range installedPages {
		restoredItems, found := restored[id]
		if !found {
			t.Fatalf("the reinstalled component did not restore page %q", id)
		}
		if !equalStrings(restoredItems, installedItems) {
			t.Fatalf("restored page %q carries %v, want the installed %v", id, restoredItems, installedItems)
		}
	}
	if got := summaryFacts(t, reinstalledShell.List(owner), "other-page"); !equalStrings(got, installedOther) {
		t.Fatalf("reinstalling kos-updater changed the other product's page: %v, want %v", got, installedOther)
	}
}

// TestInstall__digest_mismatch_contributes_nothing checks that a package whose
// artifact does not match the named digest installs nothing (KOSD-C-17).
func TestInstall__digest_mismatch_contributes_nothing(t *testing.T) {
	broken := product(t)
	broken.Package.Digest = "sha256:" + zeros()
	assessment := install(t, broken)
	if contributed := assessment.Registry.Pages(); len(contributed) != 0 {
		t.Fatalf("a digest mismatch contributed a page: %+v", contributed)
	}
}

// shellOf renders the registry's pages for the contract; the fixed readings
// answer every server-source item.
func shellOf(registry *extension.Registry) *pages.Service {
	return pages.New(registry, pages.Config{
		Readings: fixedReadings{},
		Now:      func() time.Time { return order },
	})
}

// readDeclaredPages lists and reads both pages, checks their item identities,
// and returns the identities in sorted order.
func readDeclaredPages(t *testing.T, shell *pages.Service) map[string][]string {
	t.Helper()
	summaries := summaryByID(shell.List(owner))
	read := make(map[string][]string, len(summaries))
	for id, declared := range map[string][]string{
		updater.PageComponents: updater.ComponentItems,
		updater.PageUpdates:    updater.UpdateItems,
	} {
		summary, found := summaries[id]
		if !found {
			t.Fatalf("the installed component did not contribute page %q: %v", id, sortedKeys(summaries))
		}
		listed := make([]string, 0, len(summary.Items))
		for _, item := range summary.Items {
			listed = append(listed, item.ID)
		}
		if !sameSet(listed, declared) {
			t.Fatalf("page %q lists items %v, want the declared %v", id, listed, declared)
		}

		page, failure := shell.Read(context.Background(), owner, id)
		if failure != nil {
			t.Fatalf("read the installed page %q: %s", id, failure.Message)
		}
		presented := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			presented = append(presented, item.ID)
		}
		if !sameSet(presented, declared) {
			t.Fatalf("page %q presents items %v, want the declared %v", id, presented, declared)
		}
		sort.Strings(presented)
		read[id] = presented
	}
	if len(summaries) != 3 {
		t.Fatalf("the install contributed %d pages, want the two owned plus the other product's: %v", len(summaries), sortedKeys(summaries))
	}
	if !summaries[updater.PageComponents].ReadOnly {
		t.Fatalf("the component page is not read-only after install: %+v", summaries[updater.PageComponents])
	}
	return read
}

// summaryFacts renders one page's contribution facts, with its item identities
// sorted, so two evaluations compare by identity rather than by count.
func summaryFacts(t *testing.T, summaries []pages.Summary, id string) []string {
	t.Helper()
	summary, found := summaryByID(summaries)[id]
	if !found {
		t.Fatalf("page %q is missing: %v", id, summaryByID(summaries))
	}
	facts := []string{summary.Title, summary.Location, summary.ReadOnlyReason}
	if summary.ReadOnly {
		facts = append(facts, "read-only")
	} else {
		facts = append(facts, "writable")
	}
	items := make([]string, 0, len(summary.Items))
	for _, item := range summary.Items {
		items = append(items, item.ID)
	}
	sort.Strings(items)
	return append(facts, items...)
}

// capabilityIdentities renders one registry's capabilities as name, version and
// scope, sorted.
func capabilityIdentities(registry *extension.Registry) []string {
	return capabilityIdentitiesOf(registry.Capabilities())
}

// capabilityIdentitiesOf renders one capability list as sorted identities.
func capabilityIdentitiesOf(capabilities []extension.Capability) []string {
	identities := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		identities = append(identities, capability.Name+"@"+capability.Version+"@"+string(capability.Scope))
	}
	sort.Strings(identities)
	return identities
}

// install runs the kernel's own install evaluation over the requests and
// returns the assessment.
func install(t *testing.T, requests ...extension.Request) extension.Assessment {
	t.Helper()
	for index := range requests {
		if requests[index].Created.IsZero() {
			requests[index].Created = order.Add(time.Duration(index) * time.Second)
		}
	}
	return extension.Evaluate(requests)
}

// product builds the install request carrying this repository's own artifact.
func product(t *testing.T) extension.Request {
	t.Helper()
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the product package: %v", err)
	}
	return extension.Request{
		Name: "kos-updater",
		Package: &extension.Package{
			Reference: "kos-updater-package",
			Digest:    pkg.Digest.String(),
			Content:   archive,
		},
	}
}

// otherProduct builds one unrelated page-only extension, so the cases can tell
// whether withdrawing kos-updater touches anything else.
func otherProduct(t *testing.T) extension.Request {
	t.Helper()
	declaration := extension.Declaration{
		Identifier:       "other-product",
		Version:          "1.0.0",
		FrameworkVersion: ">=1.0 <2.0",
		Contributions: extension.Contributions{
			Pages: []extension.Page{{
				ID:             "other-page",
				Title:          "其他产品",
				Location:       "panel",
				ReadOnly:       true,
				ReadOnlyReason: "本页只读",
				Items: []extension.PageItem{{
					ID: "other-item", Label: "其他项", Source: extension.PageSourceObject,
					Reference: "other-product/other-item",
				}},
			}},
		},
	}
	archive, digest, err := extension.Pack(declaration, nil)
	if err != nil {
		t.Fatalf("pack the other product: %v", err)
	}
	return extension.Request{
		Name: "other",
		Package: &extension.Package{
			Reference: "other-package",
			Digest:    digest,
			Content:   archive,
		},
	}
}

// summaryByID indexes one page list by identity.
func summaryByID(summaries []pages.Summary) map[string]pages.Summary {
	byID := make(map[string]pages.Summary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	return byID
}

// sameSet reports whether the two lists hold the same identities.
func sameSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	leftCopy := append([]string(nil), left...)
	rightCopy := append([]string(nil), right...)
	sort.Strings(leftCopy)
	sort.Strings(rightCopy)
	return equalStrings(leftCopy, rightCopy)
}

// equalStrings compares two ordered string lists.
func equalStrings(left, right []string) bool {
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

// sortedKeys returns a map's keys in order.
func sortedKeys[T any](entries map[string]T) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// zeros is a digest body that matches no artifact.
func zeros() string {
	return "0000000000000000000000000000000000000000000000000000000000000000"
}
