package installer

// install.go：纯 Go 的 lockfile 驱动安装器（§6 #2 落地形态）。
// 不做版本解析（交给 npm/pnpm 一次性生成 package-lock.json），只接管：
//   读 lockfile 的 resolved(URL) + integrity(sha512) → 下载 tarball → 校验 → 解压。
// 全程零 Node、零 CGO。
//
// 唯一布局（版本化 store）：
//   <modulesDir>/.store/<name>@<ver>/...          多版本共存，配合 StoreResolver
//   <modulesDir>/.store/manifests/<key>.json      每个工程自己的 root 依赖表
//   <modulesDir>/.store/manifest.json             所有工程合并版（兼容旧读取方）
// 构建时自动挂载 StoreResolver 解析，无需任何额外配置。

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type lockPackage struct {
	Version              string            `json:"version"`
	Resolved             string            `json:"resolved"`
	Integrity            string            `json:"integrity"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	Dev                  bool              `json:"dev"`
	Link                 bool              `json:"link"`
}

type lockfile struct {
	LockfileVersion int                    `json:"lockfileVersion"`
	Packages        map[string]lockPackage `json:"packages"`
}

func readLock(root string) (lockfile, error) {
	data, err := os.ReadFile(filepath.Join(root, "package-lock.json"))
	if err != nil {
		return lockfile{}, fmt.Errorf("read package-lock.json: %w", err)
	}
	var lf lockfile
	if err := json.Unmarshal(data, &lf); err != nil {
		return lockfile{}, fmt.Errorf("parse lockfile: %w", err)
	}
	if len(lf.Packages) == 0 {
		return lockfile{}, fmt.Errorf("lockfile has no packages (run `npm install` first)")
	}
	return lf, nil
}

// InstallStore 版本化 store 布局：<root>/<modulesDir>/.store/<name>@<ver>/ + manifest.json。
// 同一包的多个版本会分别落盘，manifest 记录"哪个包该用哪个版本"。
func InstallStore(root, modulesDir string) error {
	lf, err := readLock(root)
	if err != nil {
		return err
	}
	if modulesDir == "" {
		modulesDir = "node_modules"
	}
	storeDir := filepath.Join(root, modulesDir, ".store")

	// 1) 收集唯一 name@version → 下载源
	sources, err := collectPackageSources(lf, storeDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return err
	}

	client := &http.Client{Timeout: 60 * time.Second}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		done     int
		skipped  int
		firstErr error
	)
	sem := make(chan struct{}, 16)

	for _, s := range sources {
		if isCompletePackage(s.dest) {
			mu.Lock()
			skipped++
			mu.Unlock()
			continue
		}

		mu.Lock()
		if firstErr != nil {
			mu.Unlock()
			break
		}
		mu.Unlock()

		wg.Add(1)
		sem <- struct{}{}
		go func(s packageSource) {
			defer wg.Done()
			defer func() { <-sem }()

			mu.Lock()
			if firstErr != nil {
				mu.Unlock()
				return
			}
			mu.Unlock()

			if err := installPackage(client, s, storeDir); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("pkg %s: %w", s.dirName, err)
				}
				mu.Unlock()
				return
			}

			mu.Lock()
			done++
			mu.Unlock()
		}(s)
	}

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}

	// 2) 生成 manifest：root 依赖 + 每个包的依赖版本（向上查找确定可见版本）
	m := StoreManifest{
		Root:     map[string]string{},
		Packages: map[string]map[string]string{},
	}
	if rootPkg, ok := lf.Packages[""]; ok {
		for dep := range mergeDeps(rootPkg.Dependencies, rootPkg.DevDependencies) {
			if v, ok := visibleVersion(lf.Packages, "", dep); ok {
				m.Root[dep] = v
			}
		}
	}
	for key, p := range lf.Packages {
		if key == "" || p.Version == "" {
			continue
		}
		name := pkgNameFromKey(key)
		if name == "" {
			continue
		}
		deps := mergeDeps(p.Dependencies, p.OptionalDependencies)
		if len(deps) == 0 {
			continue
		}
		out := map[string]string{}
		for dep := range deps {
			if v, ok := visibleVersion(lf.Packages, key, dep); ok {
				out[dep] = v
			}
		}
		if len(out) > 0 {
			m.Packages[StoreDirName(name, p.Version)] = out
		}
	}
	// 每个工程各写一份 manifests/<key>.json，再合并出 manifest.json。
	// 多个工程共用同一个 store 时，先后 install 不再互相覆盖 root 依赖表。
	if err := SaveProjectStoreManifest(storeDir, root, m); err != nil {
		return err
	}
	fmt.Printf("✅ wf install(store): %d 包入 store, %d 已存在, manifest 覆盖 %d 个包\n",
		done, skipped, len(m.Packages))
	return nil
}

type packageSource struct {
	name      string
	version   string
	dirName   string
	dest      string
	resolved  string
	integrity string
}

// collectPackageSources 在写盘前完成所有 name/version 校验，并计算 store 内目标。
// 非法 lockfile 会直接失败，不会创建 store，也不会触发任何下载。
func collectPackageSources(lf lockfile, storeDir string) ([]packageSource, error) {
	seen := map[string]struct{}{}
	sources := make([]packageSource, 0, len(lf.Packages))
	for key, p := range lf.Packages {
		if key == "" || p.Version == "" || p.Resolved == "" || p.Link {
			continue
		}
		name := pkgNameFromKey(key)
		if name == "" {
			continue
		}
		dirName, err := safeStoreDirName(name, p.Version)
		if err != nil {
			return nil, fmt.Errorf("lockfile entry %q: %w", key, err)
		}
		if _, ok := seen[dirName]; ok {
			continue
		}
		dest, err := storePackagePath(storeDir, name, p.Version)
		if err != nil {
			return nil, fmt.Errorf("lockfile entry %q: %w", key, err)
		}
		seen[dirName] = struct{}{}
		sources = append(sources, packageSource{
			name:      name,
			version:   p.Version,
			dirName:   dirName,
			dest:      dest,
			resolved:  p.Resolved,
			integrity: p.Integrity,
		})
	}
	return sources, nil
}

func mergeDeps(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// pkgNameFromKey：lockfile 键 → 包名（最后一个 "node_modules/" 之后）。
func pkgNameFromKey(key string) string {
	const marker = "node_modules/"
	idx := strings.LastIndex(key, marker)
	if idx < 0 {
		return ""
	}
	return key[idx+len(marker):]
}

// visibleVersion：从 pkgPath 出发"向上查找"依赖 dep 的可见版本（npm 解析语义）。
func visibleVersion(pkgs map[string]lockPackage, pkgPath, dep string) (string, bool) {
	cur := pkgPath
	for {
		cand := "node_modules/" + dep
		if cur != "" {
			cand = cur + "/node_modules/" + dep
		}
		if p, ok := pkgs[cand]; ok && p.Version != "" {
			return p.Version, true
		}
		if cur == "" {
			break
		}
		if i := strings.LastIndex(cur, "/node_modules/"); i >= 0 {
			cur = cur[:i]
		} else if strings.HasPrefix(cur, "node_modules/") {
			cur = ""
		} else {
			cur = ""
		}
	}
	return "", false
}

// installPackage 先解压到 store 内的唯一临时目录，完整校验后再发布到最终目录。
// 任何失败都会由 defer 清掉临时目录，不会留下可被下次误判为完成的半包。
func installPackage(c *http.Client, s packageSource, storeDir string) error {
	if err := ensureWithinDir(storeDir, s.dest); err != nil {
		return err
	}
	if isCompletePackage(s.dest) {
		return nil
	}
	// 旧实现留下的半包可能在 package.json 存在但内容已截断；先移除再下载，
	// 即使本次下载失败也不会继续保留一个不可用的最终目录。
	if err := os.RemoveAll(s.dest); err != nil {
		return fmt.Errorf("remove incomplete package %q: %w", s.dest, err)
	}

	tmp, err := os.MkdirTemp(storeDir, ".wf-extract-*")
	if err != nil {
		return fmt.Errorf("create extract dir: %w", err)
	}
	defer os.RemoveAll(tmp)

	if err := downloadAndExtract(c, s.resolved, s.integrity, tmp); err != nil {
		return err
	}
	if err := validatePackageDir(tmp); err != nil {
		return fmt.Errorf("validate extracted package: %w", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return fmt.Errorf("chmod extract dir: %w", err)
	}
	return publishPackageDir(tmp, s.dest)
}

// publishPackageDir 把校验通过的临时目录原子地移动到 dest。
// Windows 的 rename 不能覆盖现有目录：若 dest 是半包，先删除再重试；
// 若是另一安装进程刚发布的完整包，则丢弃本次临时目录并视为成功。
func publishPackageDir(tmp, dest string) error {
	const attempts = 3
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if isCompletePackage(dest) {
			return nil
		}
		if err := os.RemoveAll(dest); err != nil {
			return fmt.Errorf("remove incomplete package %q: %w", dest, err)
		}
		if err := os.Rename(tmp, dest); err != nil {
			lastErr = err
			if isCompletePackage(dest) {
				return nil
			}
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("destination is not replaceable")
	}
	return fmt.Errorf("publish package to %q: %w", dest, lastErr)
}

// validatePackageDir 至少确认 package.json 是普通文件、可读且是合法 JSON 对象。
func validatePackageDir(dir string) error {
	pkgPath := filepath.Join(dir, "package.json")
	fi, err := os.Stat(pkgPath)
	if err != nil {
		return fmt.Errorf("read package.json: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("package.json is not a regular file")
	}
	b, err := os.ReadFile(pkgPath)
	if err != nil {
		return fmt.Errorf("read package.json: %w", err)
	}
	var pkg map[string]any
	if err := json.Unmarshal(b, &pkg); err != nil {
		return fmt.Errorf("parse package.json: %w", err)
	}
	if pkg == nil {
		return fmt.Errorf("package.json must be a JSON object")
	}
	return nil
}

// isCompletePackage 只把 package.json 可读且可解析的目录视为完整包。
func isCompletePackage(dir string) bool {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	return validatePackageDir(dir) == nil
}

func downloadAndExtract(c *http.Client, url, integrity, dest string) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := verifyIntegrity(body, integrity); err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	return extractTarball(body, dest)
}

// verifyIntegrity 校验 npm 的 "sha512-<base64>" 完整性声明。
func verifyIntegrity(body []byte, integrity string) error {
	if integrity == "" {
		return nil
	}
	parts := strings.SplitN(integrity, "-", 2)
	if len(parts) != 2 {
		return fmt.Errorf("unsupported integrity format: %q", integrity)
	}
	switch parts[0] {
	case "sha512":
		sum := sha512.Sum512(body)
		got := base64.StdEncoding.EncodeToString(sum[:])
		if got != parts[1] {
			return fmt.Errorf("integrity mismatch: expected %s, got %s", parts[1], got)
		}
	default:
		return fmt.Errorf("unsupported hash algo: %q", parts[0])
	}
	return nil
}

// extractTarball 解压 npm tarball（gzip + tar，顶层 "package/" 需剥离）。
func extractTarball(body []byte, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(hdr.Name, "package/")
		name = filepath.ToSlash(name)
		if name == "" {
			continue
		}
		// 防目录穿越：tarball 里的绝对路径 / ".." 不能落到 dest 之外。
		clean := filepath.Clean(filepath.FromSlash(name))
		if clean == "." {
			continue
		}
		if filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" ||
			strings.HasPrefix(clean, string(filepath.Separator)) || strings.HasPrefix(clean, "/") ||
			clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("tarball contains unsafe path: %q", hdr.Name)
		}
		// 符号链接/硬链接一律不落盘：npm 包用不到，且可能指向包外。
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			continue
		}
		out := filepath.Join(dest, clean)
		rel, err := filepath.Rel(dest, out)
		if err != nil || filepath.IsAbs(rel) || rel == ".." ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("tarball entry escapes destination: %q", hdr.Name)
		}
		if hdr.FileInfo().IsDir() {
			if err := os.MkdirAll(out, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			f.Close()
			return err
		}
		f.Close()
	}
	return nil
}
