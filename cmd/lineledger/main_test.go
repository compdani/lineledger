package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWebAssetsMissingDirectoryIsDisabled(t *testing.T) {
	assets, err := webAssets(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatalf("webAssets() error = %v, want nil", err)
	}
	if assets != nil {
		t.Fatalf("webAssets() = %v, want nil", assets)
	}
}

func TestWebAssetsEmptyPathIsDisabled(t *testing.T) {
	assets, err := webAssets("")
	if err != nil {
		t.Fatalf("webAssets() error = %v, want nil", err)
	}
	if assets != nil {
		t.Fatalf("webAssets() = %v, want nil", assets)
	}
}

func TestEmptyWebDirServesEmbeddedAssets(t *testing.T) {
	assets, close, err := resolveWebFS("")
	if err != nil {
		t.Fatalf("resolveWebFS() error = %v", err)
	}
	if assets == nil {
		t.Fatal("resolveWebFS() = nil, want embedded SPA")
	}
	t.Cleanup(func() { _ = close() })
	body, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("read embedded index: %v", err)
	}
	if !bytes.Contains(body, []byte(`id="app"`)) {
		t.Fatalf("embedded index = %q, want the SPA root", body)
	}
}

func TestWebAssetsRejectsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "build")
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if _, err := webAssets(path); err == nil {
		t.Fatal("webAssets(file) succeeded, want error")
	}
}

func TestWebAssetsReturnsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	assets, err := webAssets(dir)
	if err != nil {
		t.Fatalf("webAssets() error = %v, want nil", err)
	}
	if assets == nil {
		t.Fatal("webAssets() = nil, want fs.FS")
	}
	t.Cleanup(func() { _ = assets.Close() })

	if _, err := fs.Stat(assets.FS(), "index.html"); err != nil {
		t.Fatalf("stat index through returned FS: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatalf("write outside fixture: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "outside.txt")); err != nil {
		t.Fatalf("create fixture symlink: %v", err)
	}
	if _, err := fs.ReadFile(assets.FS(), "outside.txt"); err == nil {
		t.Fatal("web asset root allowed reading a symlink outside the build directory")
	}
}
