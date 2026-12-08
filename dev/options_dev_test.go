//go:build dev

package dev

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"
)

func TestDevAliasRootServesSharedDir(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "portal")
	shared := filepath.Join(tmp, "shared")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte(`{
  "compilerOptions": { "paths": { "@shared/*": ["../shared/*"] } }
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "util.ts"), []byte(`export const shared = "from-shared"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "logo.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.ts"), []byte(`export const main = 1`), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(tmp, "outside.txt")
	if err := os.WriteFile(outside, []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := NewDevServer(root, WithAliasRoot(tmp))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	h := ds.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `"@shared/": "/@fs/shared/"`) {
		t.Fatalf("import map 缺少 @shared/ 映射:\n%s", rec.Body.String())
	}

	// /@fs 仍优先按项目根解析，保证 /@fs/src/... 与 /src/... 一致。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/src/main.ts", nil))
	if rec.Code != http.StatusOK && rec.Code != http.StatusFound {
		t.Fatalf("GET /@fs/src/main.ts = %d: %s", rec.Code, rec.Body.String())
	}

	// 项目根找不到时回退到 aliasRoot，@shared/* 才能取到共享文件。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/shared/util.ts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /@fs/shared/util.ts = %d: %s", rec.Code, rec.Body.String())
	}

	// 共享目录中的静态资源也必须能从 /@wf/asset/ 回退到 aliasRoot。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@wf/asset/shared/logo.svg", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("GET /@wf/asset/shared/logo.svg = %d: %s", rec.Code, rec.Body.String())
	}

	// import 图与 serveFS 使用同一条 root → aliasRoot 解析链。
	imp := ds.resolveImport(root, "/@fs/shared/util.ts", api.ResolveJSImportStatement)
	if imp.Resolved != "shared/util.ts" || imp.External {
		t.Fatalf("/@fs/shared/util.ts import = %+v", imp)
	}

	// aliasRoot 之外的路径继续拒绝。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/../outside.txt", nil))
	if rec.Code == http.StatusOK {
		t.Fatal("GET /@fs/../outside.txt unexpectedly succeeded")
	}
}

func TestDevRejectsSymlinksOutsideRoots(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "portal")
	outside := filepath.Join(tmp, "outside")
	for _, dir := range []string{
		filepath.Join(root, "src"),
		filepath.Join(root, "public"),
		outside,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := []byte("TOP-SECRET-CONTENT")
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, secret, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{
		filepath.Join(root, "src", "leak.ts"),
		filepath.Join(root, "public", "leak.txt"),
		filepath.Join(root, "logo.svg"),
		filepath.Join(root, "fs-leak.txt"),
	} {
		if err := os.Symlink(secretPath, link); err != nil {
			t.Skipf("当前环境不能创建符号链接: %v", err)
		}
	}

	ds, err := NewDevServer(root)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	h := ds.Handler()

	for _, target := range []string{
		"/src/leak.ts",
		"/leak.txt",
		"/@wf/asset/logo.svg",
		"/@fs/fs-leak.txt",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if strings.Contains(rec.Body.String(), string(secret)) {
			t.Fatalf("GET %s 读到了项目根之外的符号链接目标 (%d)", target, rec.Code)
		}
	}
}
