package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsic404/kos-sdk/packaging"
)

// TestReadAssets__missing_directory_is_an_empty_asset_set checks that a host
// without a UI asset directory still produces a valid package: the product's
// pages are server-side projections and ship no client asset (C-18, C-53).
func TestReadAssets__missing_directory_is_an_empty_asset_set(t *testing.T) {
	assets, err := readAssets(filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatalf("read a missing assets directory: %v", err)
	}
	if len(assets) != 0 {
		t.Fatalf("a missing directory yielded %d assets: %+v", len(assets), assets)
	}
}

// TestReadAssets__path_that_is_not_a_directory_is_refused checks that a file
// named where the asset directory belongs is refused rather than read as one
// asset.
func TestReadAssets__path_that_is_not_a_directory_is_refused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assets")
	if err := os.WriteFile(path, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("write the file: %v", err)
	}
	if _, err := readAssets(path); err == nil {
		t.Fatal("reading a file as the assets directory succeeded")
	}
}

// TestReadAssets__nested_files_are_ordered_by_package_path checks that every
// file under the directory becomes one asset under the package prefix and that
// the set is ordered by its packaged path, so one input yields one digest.
func TestReadAssets__nested_files_are_ordered_by_package_path(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"b.js":            "b",
		"a/nested.js":     "nested",
		"a/deeper/one.js": "one",
	} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("create the asset directory: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write the asset: %v", err)
		}
	}

	assets, err := readAssets(root)
	if err != nil {
		t.Fatalf("read the assets directory: %v", err)
	}
	want := []string{
		packaging.AssetPrefix + "a/deeper/one.js",
		packaging.AssetPrefix + "a/nested.js",
		packaging.AssetPrefix + "b.js",
	}
	if len(assets) != len(want) {
		t.Fatalf("read %d assets, want %d: %+v", len(assets), len(want), assets)
	}
	for index, asset := range assets {
		if asset.Path != want[index] {
			t.Fatalf("asset %d path = %q, want %q", index, asset.Path, want[index])
		}
	}
}

// TestRun__writes_the_archive_and_the_declared_digest checks the pack entry
// end to end: the archive verifies against the digest file, and the UI asset
// the caller supplied rides along (KOSD-C-17, SDK-C-4).
func TestRun__writes_the_archive_and_the_declared_digest(t *testing.T) {
	root := t.TempDir()
	assetsDir := filepath.Join(root, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatalf("create the assets directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "updater.js"), []byte("v1"), 0o644); err != nil {
		t.Fatalf("write the UI asset: %v", err)
	}
	out := filepath.Join(root, "dist", "kos-updater.tar")

	if err := run(assetsDir, out, ""); err != nil {
		t.Fatalf("pack the extension: %v", err)
	}
	archive, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read the written archive: %v", err)
	}
	digestBytes, err := os.ReadFile(out + ".digest")
	if err != nil {
		t.Fatalf("read the default digest file: %v", err)
	}
	digest := strings.TrimSpace(string(digestBytes))
	verified, err := packaging.Verify(archive, packaging.Digest(digest))
	if err != nil {
		t.Fatalf("verify the written archive against %q: %v", digest, err)
	}
	if len(verified.Assets) != 1 || verified.Assets[0].Path != packaging.AssetPrefix+"updater.js" {
		t.Fatalf("written assets = %+v, want the one supplied asset", verified.Assets)
	}
}

// TestRun__refuses_an_assets_path_that_is_a_file checks that a misconfigured
// asset path fails the pack instead of writing a package with no assets.
func TestRun__refuses_an_assets_path_that_is_a_file(t *testing.T) {
	root := t.TempDir()
	assetsDir := filepath.Join(root, "assets")
	if err := os.WriteFile(assetsDir, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("write the file: %v", err)
	}
	out := filepath.Join(root, "dist", "kos-updater.tar")
	if err := run(assetsDir, out, ""); err == nil {
		t.Fatal("packing with a file as the assets path succeeded")
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a failed pack still wrote an archive")
	}
}
