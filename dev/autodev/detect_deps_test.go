//go:build !dev

package autodev

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDepsEnabled(t *testing.T) {
	for _, v := range []string{"", "1", "yes", "AUTO"} {
		if !depsEnabled(v) {
			t.Errorf("depsEnabled(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"0", "OFF", " false ", "no", "disable", "disabled"} {
		if depsEnabled(v) {
			t.Errorf("depsEnabled(%q) = true, want false", v)
		}
	}
}

func TestWebDirForDeps(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	web := filepath.Join(app, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := webDirForDeps(app); got != web {
		t.Fatalf("webDirForDeps(app) = %q, want %q", got, web)
	}

	standalone := filepath.Join(root, "standalone-web")
	if err := os.MkdirAll(standalone, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(standalone, "package-lock.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := webDirForDeps(standalone); got != standalone {
		t.Fatalf("webDirForDeps(standalone) = %q, want %q", got, standalone)
	}

	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := webDirForDeps(empty); got != "" {
		t.Fatalf("webDirForDeps(empty) = %q, want empty", got)
	}
}

func TestDepsMissing(t *testing.T) {
	root := t.TempDir()

	if depsMissing(root) {
		t.Fatal("no lockfile should not trigger installation")
	}
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !depsMissing(root) {
		t.Fatal("lockfile without modules should trigger installation")
	}

	onlyStore := filepath.Join(root, "wf_modules", ".store")
	if err := os.MkdirAll(onlyStore, 0o755); err != nil {
		t.Fatal(err)
	}
	if !depsMissing(root) {
		t.Fatal("store-only wf_modules should not count as installed")
	}

	nodeModules := filepath.Join(root, "node_modules")
	if err := os.MkdirAll(filepath.Join(nodeModules, "react"), 0o755); err != nil {
		t.Fatal(err)
	}
	if depsMissing(root) {
		t.Fatal("flat node_modules should count as installed")
	}

	if err := os.RemoveAll(nodeModules); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(onlyStore, "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if depsMissing(root) {
		t.Fatal("wf_modules/.store/manifest.json should count as installed")
	}
}
