package updater_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"sort"
	"testing"

	"github.com/tsic404/kos-sdk/packaging"

	"github.com/tsic404/kos-updater/pkg/updater"
)

// TestBuild__package_carries_only_the_manifest_and_digest_entries checks the
// archive structure the author SDK distributes: exactly the manifest and the
// digest entry, verified against the digest the product reports (SDK-C-4).
func TestBuild__package_carries_only_the_manifest_and_digest_entries(t *testing.T) {
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the extension package: %v", err)
	}
	verified, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		t.Fatalf("verify the built package: %v", err)
	}
	if len(verified.Assets) != 0 {
		t.Fatalf("the package carries assets the product did not declare: %+v", verified.Assets)
	}
	entries := entriesOf(t, archive)
	if len(entries) != 2 || entries[0] != packaging.ManifestEntry || entries[1] != packaging.DigestEntry {
		t.Fatalf("package entries = %v, want %q and %q", entries, packaging.ManifestEntry, packaging.DigestEntry)
	}
}

// TestBuild__manifest_carries_the_closed_field_set checks that the packaged
// declaration carries exactly the fields the kernel's closed set fixes
// (SDK-C-3).
func TestBuild__manifest_carries_the_closed_field_set(t *testing.T) {
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the extension package: %v", err)
	}
	checked, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		t.Fatalf("verify the built package: %v", err)
	}
	declared := projected(t, checked.Manifest)
	fields := make([]string, 0, len(declared))
	for field := range declared {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	want := []string{"configuration", "contributions", "dependencies", "frameworkVersion", "identifier", "permissions", "retention", "version"}
	if !Equal(fields, want) {
		t.Fatalf("manifest fields = %v, want the closed set %v", fields, want)
	}
}

// TestBuild__manifest_equals_the_declaration checks that the package ships the
// declaration this repository declares: its identity, both versions, and the
// contribution table the kernel loads (C-17, C-18).
func TestBuild__manifest_equals_the_declaration(t *testing.T) {
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the extension package: %v", err)
	}
	checked, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		t.Fatalf("verify the built package: %v", err)
	}
	declared := projected(t, checked.Manifest)
	declaration := updater.Declaration()
	for _, scalar := range []struct {
		field string
		got   any
		want  any
	}{
		{"identifier", declared["identifier"], declaration.Identifier},
		{"version", declared["version"], declaration.Version},
		{"frameworkVersion", declared["frameworkVersion"], declaration.FrameworkVersion},
	} {
		if scalar.got != scalar.want {
			t.Fatalf("packaged %s = %v, want the declared %v", scalar.field, scalar.got, scalar.want)
		}
	}
	shipped, ok := declared["contributions"].(map[string]any)
	if !ok {
		t.Fatalf("packaged contributions are not an object: %v", declared["contributions"])
	}
	var pages any
	if err := json.Unmarshal(mustJSON(t, declaration.Contributions.Pages), &pages); err != nil {
		t.Fatalf("decode the declared pages: %v", err)
	}
	if !sameJSON(t, shipped["pages"], pages) {
		t.Fatalf("packaged pages = %v, want the declared ones %v", shipped["pages"], pages)
	}
}

// TestBuild__declares_exactly_the_component_and_update_pages checks that the
// package ships the two pages the product owns and no other page (C-1, C-2).
func TestBuild__declares_exactly_the_component_and_update_pages(t *testing.T) {
	pkg, archive, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the extension package: %v", err)
	}
	checked, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		t.Fatalf("verify the built package: %v", err)
	}
	declared := projected(t, checked.Manifest)
	contributions := declared["contributions"].(map[string]any)
	pageIDs := make([]string, 0)
	for _, raw := range contributions["pages"].([]any) {
		page, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("packaged page is not an object: %v", raw)
		}
		pageIDs = append(pageIDs, page["id"].(string))
	}
	sort.Strings(pageIDs)
	want := []string{updater.PageComponents, updater.PageUpdates}
	if !Equal(pageIDs, want) {
		t.Fatalf("packaged pages = %v, want %v", pageIDs, want)
	}
}

// TestBuild__digest_changes_with_the_ui_assets checks that the package digest
// covers the UI assets the caller supplies as well as the manifest (SDK-C-4).
func TestBuild__digest_changes_with_the_ui_assets(t *testing.T) {
	plain, _, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the bare package: %v", err)
	}
	first, _, err := updater.Build([]packaging.Asset{{Path: packaging.AssetPrefix + "updater.js", Content: []byte("v1")}})
	if err != nil {
		t.Fatalf("build the package with one asset: %v", err)
	}
	second, _, err := updater.Build([]packaging.Asset{{Path: packaging.AssetPrefix + "updater.js", Content: []byte("v2")}})
	if err != nil {
		t.Fatalf("build the package with a changed asset: %v", err)
	}
	if plain.Digest == first.Digest {
		t.Fatal("adding a UI asset did not change the package digest")
	}
	if first.Digest == second.Digest {
		t.Fatal("changing a UI asset did not change the package digest")
	}
}

// TestBuild__first_and_third_party_packages_share_the_entry_layout checks that
// the package the product ships has the structure a third-party extension gets
// from the same SDK path (SDK-C-4).
func TestBuild__first_and_third_party_packages_share_the_entry_layout(t *testing.T) {
	_, firstParty, err := updater.Build(nil)
	if err != nil {
		t.Fatalf("build the product package: %v", err)
	}
	_, thirdParty, err := packaging.Pack(map[string]any{
		"identifier": "third-party-demo", "version": "1.0.0", "frameworkVersion": ">=1.0 <2.0",
		"contributions": map[string]any{"pages": []any{map[string]any{"id": "demo"}}},
		"dependencies":  map[string]any{},
		"permissions":   []any{},
		"configuration": map[string]any{},
		"retention":     []any{},
	}, nil)
	if err != nil {
		t.Fatalf("pack the third-party declaration: %v", err)
	}
	firstEntries := entriesOf(t, firstParty)
	thirdEntries := entriesOf(t, thirdParty)
	if !Equal(firstEntries, thirdEntries) {
		t.Fatalf("first-party entries = %v, third-party entries = %v", firstEntries, thirdEntries)
	}
}

// TestManifest__undeclared_lists_ship_as_empty_arrays checks that a list the
// product declares none of still appears as a present empty array, as the
// kernel's closed field set requires (KOSD-C-18).
func TestManifest__undeclared_lists_ship_as_empty_arrays(t *testing.T) {
	manifest, err := updater.Manifest()
	if err != nil {
		t.Fatalf("render the manifest: %v", err)
	}
	for _, field := range []string{"permissions", "retention"} {
		value, present := manifest[field]
		if !present {
			t.Fatalf("manifest field %q is absent, want an empty array", field)
		}
		list, ok := value.([]any)
		if !ok {
			t.Fatalf("manifest field %q is %T, want an array", field, value)
		}
		if len(list) != 0 {
			t.Fatalf("manifest field %q = %v, want an empty array", field, list)
		}
	}
}

// mustJSON renders one value as its JSON encoding.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode the declared value: %v", err)
	}
	return encoded
}

// projected renders one value as the JSON a package carries.
func projected(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode the packaged value: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode the packaged value: %v", err)
	}
	return decoded
}

// entriesOf lists the archive entry names in order.
func entriesOf(t *testing.T, archive []byte) []string {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("open the package archive: %v", err)
	}
	defer reader.Close()
	tarReader := tar.NewReader(reader)
	entries := make([]string, 0)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read the package archive: %v", err)
		}
		entries = append(entries, header.Name)
	}
	return entries
}

// sameJSON compares two decoded JSON values by their canonical encoding.
func sameJSON(t *testing.T, left, right any) bool {
	t.Helper()
	leftBytes, err := json.Marshal(left)
	if err != nil {
		t.Fatalf("encode the packaged value: %v", err)
	}
	rightBytes, err := json.Marshal(right)
	if err != nil {
		t.Fatalf("encode the declared value: %v", err)
	}
	return bytes.Equal(leftBytes, rightBytes)
}

// zeros is a digest body that matches no artifact.
func zeros() string {
	return "0000000000000000000000000000000000000000000000000000000000000000"
}
