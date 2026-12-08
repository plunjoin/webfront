package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testConfigJSON = `{
  "frontends": [
    {
      "dir": "web/portal",
      "mode": "ssr",
      "modules": "wf_modules",
      "embed": { "package": "webui", "file": "web/embed_generated.go", "var": "PortalFS" }
    },
    {
      "dir": "web/admin",
      "mode": "spa",
      "base": "/admin",
      "modules": "wf_modules",
      "embed": { "package": "webui", "file": "web/embed_generated.go", "var": "AdminFS" }
    }
  ]
}
`

func writeConfig(t *testing.T, root, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "wf.config.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadProjectConfig(t *testing.T) {
	root := t.TempDir()
	cfg, ok, err := loadProjectConfig(root)
	if err != nil || ok || cfg != nil {
		t.Fatalf("no config: cfg=%v ok=%v err=%v", cfg, ok, err)
	}
	writeConfig(t, root, testConfigJSON)
	cfg, ok, err = loadProjectConfig(root)
	if err != nil || !ok || cfg == nil {
		t.Fatalf("load config: cfg=%v ok=%v err=%v", cfg, ok, err)
	}
	if len(cfg.Frontends) != 2 {
		t.Fatalf("frontends = %d, want 2", len(cfg.Frontends))
	}
	if cfg.Frontends[1].Base != "/admin" {
		t.Fatalf("admin base = %q", cfg.Frontends[1].Base)
	}
}

func TestCollectEmbedsGeneratesSharedFile(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, testConfigJSON)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	files, err := collectEmbeds(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("generated files = %d, want 1", len(files))
	}
	f := files[0]
	if len(f.Vars) != 2 {
		t.Fatalf("file = %+v", f)
	}
	vars := map[string]embedVarDecl{}
	for _, v := range f.Vars {
		vars[v.Name] = v
	}
	want := map[string]struct {
		path    string
		pattern string
	}{
		"AdminFS":  {"web/admin/dist", "web/admin/dist"},
		"PortalFS": {"web/portal/dist", "web/portal/dist"},
	}
	if len(vars) != len(want) {
		t.Fatalf("vars = %v, want %v", vars, want)
	}
	for name, expected := range want {
		v := vars[name]
		if v.Path != expected.path || len(v.Patterns) != 1 || v.Patterns[0] != expected.pattern {
			t.Fatalf("%s = %+v, want path=%q pattern=[%q]", name, v, expected.path, expected.pattern)
		}
	}
}

func TestRenderOverlayUsesRegisteredFS(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, testConfigJSON)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	files, err := collectEmbeds(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %d", len(files))
	}
	src := string(renderOverlayFile(files[0]))
	for _, want := range []string{
		"package webassets",
		`webfrontassets "` + webassetsImportPath + `"`,
		"var AdminFS embed.FS",
		"var PortalFS embed.FS",
		`webfrontassets "github.com/plunjoin/webfront/webassets"`,
		"fs.Sub(AdminFS,",
		"fs.Sub(PortalFS,",
		`webfrontassets.SetFS("web/admin/dist", AdminFSRoot)`,
		`webfrontassets.SetFS("web/portal/dist", PortalFSRoot)`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("overlay source missing %q:\n%s", want, src)
		}
	}
}

func TestPrepareOverlay(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, testConfigJSON)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "webassets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "webassets", "webassets.go"), []byte("package webassets\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"web/admin/dist", "web/portal/dist"} {
		full := filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "index.html"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	artifact, err := prepareOverlay(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(artifact.Path)) })
	data, err := os.ReadFile(artifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Replace map[string]string `json:"Replace"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Replace) != 1 {
		t.Fatalf("overlay replacements = %v", doc.Replace)
	}
	for _, replacement := range doc.Replace {
		src, err := os.ReadFile(replacement)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), `webfrontassets.SetFS("web/portal/dist", PortalFSRoot)`) {
			t.Fatalf("overlay file missing asset registration:\n%s", src)
		}
	}
}

func TestMergeOverlayArgsPreservesExistingOverlay(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing.json")
	if err := os.WriteFile(existing, []byte(`{"Replace":{"a.go":"a_render.go"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(root, "generated.json")
	artifact := &overlayArtifact{Path: generated}
	if err := os.WriteFile(generated, []byte(`{"Replace":{"b.go":"b_render.go"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	originalArgs := []string{"-o", "app", "-overlay", existing}
	args, restore, err := mergeOverlayArgs(originalArgs, artifact)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	wantArgs := []string{"-o", "app", "-overlay", filepath.ToSlash(filepath.Join(root, "merged-overlay.json"))}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("args = %q, want %q", args, wantArgs)
	}
	data, err := os.ReadFile(args[len(args)-1])
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Replace map[string]string `json:"Replace"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Replace["a.go"] != "a_render.go" || doc.Replace["b.go"] != "b_render.go" {
		t.Fatalf("merged replacements = %v", doc.Replace)
	}
	original, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(original) != `{"Replace":{"a.go":"a_render.go"}}` {
		t.Fatalf("original overlay was modified: %s", original)
	}
}

func TestMergeOverlayArgsInsertsFlagBeforePackages(t *testing.T) {
	root := t.TempDir()
	generated := filepath.Join(root, "generated.json")
	if err := os.WriteFile(generated, []byte(`{"Replace":{"b.go":"b_render.go"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact := &overlayArtifact{Path: generated}
	merged := filepath.ToSlash(filepath.Join(root, "merged-overlay.json"))

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "packages",
			args: []string{"-o", "app", "."},
			want: []string{"-overlay", merged, "-o", "app", "."},
		},
		{
			name: "go -C first",
			args: []string{"-C", "app", "-o", "app", "."},
			want: []string{"-C", "app", "-overlay", merged, "-o", "app", "."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, restore, err := mergeOverlayArgs(tc.args, artifact)
			if err != nil {
				t.Fatal(err)
			}
			defer restore()
			if !reflect.DeepEqual(args, tc.want) {
				t.Fatalf("args = %q, want %q", args, tc.want)
			}
		})
	}
}

func TestPrepareOverlayWithoutEmbedReturnsNil(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{"frontends":[{"dir":"web/portal"}]}`)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := prepareOverlay(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if artifact != nil {
		t.Fatalf("artifact = %+v, want nil", artifact)
	}
}

func TestLoadProjectConfigRejectsMultipleEmbedPatterns(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{
  "frontends": [
    { "dir": "web/portal", "embed": { "patterns": ["web/portal/dist", "web/portal/public"] } }
  ]
}`)
	if _, _, err := loadProjectConfig(root); err == nil || !strings.Contains(err.Error(), "只支持一个目录") {
		t.Fatalf("error = %v, want 单目录限制", err)
	}
}

func TestFrontendModulesFindsSharedDependencyDir(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, testConfigJSON)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "wf_modules")
	if err := os.MkdirAll(filepath.Join(shared, ".store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, ".store", "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := frontendModules(root, cfg.Frontends[0]); got != "../wf_modules" {
		t.Fatalf("shared modules = %q, want ../wf_modules", got)
	}
}

func TestOverlayPatternsAllowBuildWithoutDist(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{
  "frontends": [
    { "dir": "web/portal", "embed": { "package": "webui", "file": "web/embed_generated.go" } }
  ]
}`)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureOverlayPatterns(root, cfg); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(root, "web", "portal", "dist", ".gitkeep"),
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing %s: %v", filepath.ToSlash(p), err)
		}
		if info.IsDir() {
			t.Fatalf("%s is a directory", filepath.ToSlash(p))
		}
	}
}

func TestOverlayPatternsCreateConfiguredDirectory(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{
  "frontends": [
    { "dir": "web/portal", "embed": { "patterns": ["web/custom-dist"] } }
  ]
}`)
	cfg, _, err := loadProjectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureOverlayPatterns(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "web", "custom-dist", ".gitkeep")); err != nil {
		t.Fatalf("custom embed pattern directory missing placeholder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "web", "portal", "dist")); !os.IsNotExist(err) {
		t.Fatalf("frontend output dir should not be created for custom pattern: %v", err)
	}
}
