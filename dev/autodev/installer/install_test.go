package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type tarFile struct {
	name string
	body []byte
}

func makeTarGz(t *testing.T, level int, files ...tarFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, level)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	for _, f := range files {
		hdr := &tar.Header{
			Name:     f.name,
			Mode:     0o644,
			Size:     int64(len(f.body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writePackageLock(t *testing.T, root, pkgName, version, resolved, integrity string) {
	t.Helper()
	lf := lockfile{
		LockfileVersion: 2,
		Packages: map[string]lockPackage{
			"": {
				Dependencies: map[string]string{pkgName: version},
			},
			"node_modules/" + pkgName: {
				Version:   version,
				Resolved:  resolved,
				Integrity: integrity,
			},
		},
	}
	b, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newPackageServer 按请求次数依次返回 bodies；请求超过 bodies 时重复最后一份。
func newPackageServer(t *testing.T, bodies ...[]byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(requests.Add(1))
		if len(bodies) == 0 {
			http.Error(w, "unexpected package request", http.StatusInternalServerError)
			return
		}
		idx := n - 1
		if idx >= len(bodies) {
			idx = len(bodies) - 1
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bodies[idx])
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func validPackageFiles(marker string) []tarFile {
	return []tarFile{
		{
			name: "package/package.json",
			body: []byte(`{"name":"demo-pkg","version":"1.0.0","main":"index.js","marker":"` + marker + `"}`),
		},
		{
			name: "package/index.js",
			body: []byte(`module.exports = "` + marker + `";` + "\n"),
		},
	}
}

func storePath(root, dirName string) string {
	return filepath.Join(root, "node_modules", ".store", dirName)
}

func assertNoExtractDirs(t *testing.T, storeDir string) {
	t.Helper()
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".wf-extract-") {
			t.Fatalf("extract temp dir was not cleaned up: %s", e.Name())
		}
	}
}

func TestInstallStoreCompleteInstall(t *testing.T) {
	root := t.TempDir()
	body := makeTarGz(t, gzip.DefaultCompression, validPackageFiles("complete")...)
	srv, requests := newPackageServer(t, body)
	writePackageLock(t, root, "demo-pkg", "1.0.0", srv.URL+"/demo.tgz", "")

	if err := InstallStore(root, "node_modules"); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected 1 download, got %d", got)
	}

	dest := storePath(root, StoreDirName("demo-pkg", "1.0.0"))
	b, err := os.ReadFile(filepath.Join(dest, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg map[string]any
	if err := json.Unmarshal(b, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg["marker"] != "complete" {
		t.Fatalf("package.json marker = %#v", pkg["marker"])
	}
	if _, err := os.Stat(filepath.Join(dest, "index.js")); err != nil {
		t.Fatal(err)
	}

	m, err := LoadProjectStoreManifest(filepath.Join(root, "node_modules", ".store"), root)
	if err != nil {
		t.Fatal(err)
	}
	if m.Root["demo-pkg"] != "1.0.0" {
		t.Fatalf("manifest root = %#v", m.Root)
	}
	assertNoExtractDirs(t, filepath.Join(root, "node_modules", ".store"))
}

func TestInstallStoreRetriesAfterTruncatedTarball(t *testing.T) {
	root := t.TempDir()
	largeJSON := `{"name":"retry-pkg","version":"1.0.0","main":"index.js","description":"` +
		strings.Repeat("x", 128*1024) + `"}`
	files := []tarFile{
		{name: "package/package.json", body: []byte(largeJSON)},
		{name: "package/index.js", body: []byte("module.exports = 1;\n")},
	}
	full := makeTarGz(t, gzip.NoCompression, files...)
	truncated := append([]byte(nil), full[:len(full)/2]...)

	// 先确认这份 fixture 确实会留下一个只有半截 package.json 的目录，
	// 也就是旧实现第二次启动时会误判为“已安装”的场景。
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractTarball(truncated, scratch); err == nil {
		t.Fatal("truncated tarball unexpectedly extracted successfully")
	}
	if _, err := os.Stat(filepath.Join(scratch, "package.json")); err != nil {
		t.Fatalf("fixture did not leave a partial package.json: %v", err)
	}

	srv, requests := newPackageServer(t, truncated, full)
	writePackageLock(t, root, "retry-pkg", "1.0.0", srv.URL+"/retry.tgz", "")

	if err := InstallStore(root, "node_modules"); err == nil {
		t.Fatal("first install with truncated tarball should fail")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected 1 download after first failure, got %d", got)
	}
	dest := storePath(root, StoreDirName("retry-pkg", "1.0.0"))
	if _, err := os.Stat(filepath.Join(dest, "package.json")); !os.IsNotExist(err) {
		t.Fatalf("failed install left a final package behind: %v", err)
	}
	assertNoExtractDirs(t, filepath.Join(root, "node_modules", ".store"))

	if err := InstallStore(root, "node_modules"); err != nil {
		t.Fatalf("second install should redownload and succeed: %v", err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("second install should download again, got %d requests", got)
	}
	b, err := os.ReadFile(filepath.Join(dest, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != largeJSON {
		t.Fatalf("second install did not publish the complete package.json (%d bytes)", len(b))
	}
	if _, err := os.Stat(filepath.Join(dest, "index.js")); err != nil {
		t.Fatal(err)
	}
	assertNoExtractDirs(t, filepath.Join(root, "node_modules", ".store"))
}

func TestInstallStoreReplacesIncompletePackage(t *testing.T) {
	root := t.TempDir()
	dest := storePath(root, StoreDirName("demo-pkg", "1.0.0"))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "package.json"), []byte(`{"broken":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "stale.txt"), []byte("old half package"), 0o644); err != nil {
		t.Fatal(err)
	}

	body := makeTarGz(t, gzip.DefaultCompression, validPackageFiles("replaced")...)
	srv, requests := newPackageServer(t, body)
	writePackageLock(t, root, "demo-pkg", "1.0.0", srv.URL+"/demo.tgz", "")

	if err := InstallStore(root, "node_modules"); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("incomplete package should be reinstalled, got %d downloads", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale half package was not removed: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg map[string]any
	if err := json.Unmarshal(b, &pkg); err != nil {
		t.Fatalf("published package.json is invalid: %v", err)
	}
	if pkg["marker"] != "replaced" {
		t.Fatalf("package.json marker = %#v", pkg["marker"])
	}
}

func TestInstallStoreSkipsCompletePackage(t *testing.T) {
	root := t.TempDir()
	dest := storePath(root, StoreDirName("demo-pkg", "1.0.0"))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "package.json"),
		[]byte(`{"name":"demo-pkg","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "index.js"), []byte("module.exports = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	body := makeTarGz(t, gzip.DefaultCompression, validPackageFiles("should-not-be-used")...)
	srv, requests := newPackageServer(t, body)
	writePackageLock(t, root, "demo-pkg", "1.0.0", srv.URL+"/demo.tgz", "")

	if err := InstallStore(root, "node_modules"); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("complete package should be skipped, got %d downloads", got)
	}
}

func TestExtractTarballRejectsPathTraversal(t *testing.T) {
	cases := []string{
		"package/../../escape.txt",
		"package//tmp/escape.txt",
	}
	for _, name := range cases {
		t.Run(strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "dest")
			if err := os.MkdirAll(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			body := makeTarGz(t, gzip.DefaultCompression, tarFile{
				name: name,
				body: []byte("escaped"),
			})
			if err := extractTarball(body, dest); err == nil {
				t.Fatalf("tarball entry %q should be rejected", name)
			}
			if _, err := os.Stat(filepath.Join(root, "escape.txt")); !os.IsNotExist(err) {
				t.Fatalf("tarball escaped destination: %v", err)
			}
		})
	}
}
