package installer

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSafeStoreDirNameValid(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
	}{
		{"react", "18.3.1", "react@18.3.1"},
		{"@vue/compiler-sfc", "3.4.21", "@vue+compiler-sfc@3.4.21"},
		{"lodash.merge", "4.6.2", "lodash.merge@4.6.2"},
		{"pkg_name-1", "1.0.0-beta.1+build.5", "pkg_name-1@1.0.0-beta.1+build.5"},
	}
	for _, tt := range cases {
		t.Run(tt.name+"@"+tt.version, func(t *testing.T) {
			if got := StoreDirName(tt.name, tt.version); got != tt.want {
				t.Fatalf("StoreDirName = %q, want %q", got, tt.want)
			}
			got, err := safeStoreDirName(tt.name, tt.version)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("safeStoreDirName = %q, want %q", got, tt.want)
			}
			store := filepath.Join(t.TempDir(), ".store")
			dest, err := storePackagePath(store, tt.name, tt.version)
			if err != nil {
				t.Fatal(err)
			}
			if dest != filepath.Join(store, tt.want) {
				t.Fatalf("storePackagePath = %q", dest)
			}
		})
	}
}

func TestSafeStoreDirNameRejectsTraversal(t *testing.T) {
	cases := []struct {
		name    string
		version string
	}{
		{"", "1.0.0"},
		{"react", ""},
		{".", "1.0.0"},
		{"..", "1.0.0"},
		{"../evil", "1.0.0"},
		{"evil/../../outside", "1.0.0"},
		{"pkg/sub", "1.0.0"},
		{"@scope/../evil", "1.0.0"},
		{"@scope/name/extra", "1.0.0"},
		{"@scope/", "1.0.0"},
		{"@/name", "1.0.0"},
		{`evil\name`, "1.0.0"},
		{"/abs", "1.0.0"},
		{"react", "."},
		{"react", ".."},
		{"react", "../outside"},
		{"react", "1.0.0/../../outside"},
		{`evil`, `1.0.0\..\..\outside`},
		{"react", "/abs"},
		{`evil`, `C:\abs`},
		{"react", "1.0.0:stream"},
		{"react", " 1.0.0"},
		{"react", "1.0.0 "},
	}
	store := filepath.Join(t.TempDir(), ".store")
	for _, tt := range cases {
		t.Run(tt.name+"@"+tt.version, func(t *testing.T) {
			dir, err := safeStoreDirName(tt.name, tt.version)
			if err == nil {
				t.Fatalf("safeStoreDirName(%q, %q) = %q, want error", tt.name, tt.version, dir)
			}
			if dir != "" {
				t.Fatalf("safeStoreDirName returned %q with error", dir)
			}
			if dest, err := storePackagePath(store, tt.name, tt.version); err == nil {
				t.Fatalf("storePackagePath(%q, %q) = %q, want error", tt.name, tt.version, dest)
			}
		})
	}
}

func TestInstallStoreRejectsUnsafePackagePath(t *testing.T) {
	cases := []struct {
		name    string
		version string
	}{
		{"evil-pkg", "1.0.0/../../../outside"},
		{`..\..\outside`, "1.0.0"},
	}
	for _, tt := range cases {
		t.Run(strings.NewReplacer("/", "_", `\`, "_").Replace(tt.name)+"@"+tt.version, func(t *testing.T) {
			root := t.TempDir()
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				http.Error(w, "must not download invalid package", http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)

			writePackageLock(t, root, tt.name, tt.version, srv.URL+"/pkg.tgz", "")
			if err := InstallStore(root, "node_modules"); err == nil {
				t.Fatal("InstallStore should reject unsafe package name/version")
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("invalid package must be rejected before download, got %d requests", got)
			}

			store := filepath.Join(root, "node_modules", ".store")
			outside := filepath.Join(store, StoreDirName(tt.name, tt.version))
			rel, err := filepath.Rel(store, outside)
			if err != nil {
				t.Fatal(err)
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if _, err := os.Stat(outside); !os.IsNotExist(err) {
					t.Fatalf("unsafe package wrote outside store: %v", err)
				}
			}
			if _, err := os.Stat(store); !os.IsNotExist(err) {
				t.Fatalf("store should not be created for invalid lockfile: %v", err)
			}
		})
	}
}
