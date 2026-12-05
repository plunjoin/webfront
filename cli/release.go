package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/plunjoin/webfront/compiler"
)

// frontendOpts 是 wf build / wf release 共用的前端选项。
type frontendOpts struct {
	modules   string
	split     bool
	prerender string
	base      string
	out       string
	mode      string
	noPublic  bool
}

// splitGoArgs 把第一个独立的 -- 之后的参数原样交给 go build。
func splitGoArgs(args []string) (wf, goArgs []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// buildTags 取最后一个 -tags。Go 的命令行选项覆盖 GOFLAGS 里的默认值。
func buildTags(args []string) (value string, found bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") {
			break
		}
		name, v, attached := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		name = strings.TrimPrefix(name, "-")
		switch name {
		case "tags":
			if !attached && i+1 < len(args) {
				i++
				v = args[i]
			}
			value, found = v, true
		case "C", "o", "p", "mod", "modfile", "overlay", "buildmode", "compiler",
			"asmflags", "gcflags", "gccgoflags", "ldflags", "installsuffix", "pgo",
			"pkgdir", "toolexec", "covermode", "coverpkg", "debug-actiongraph",
			"debug-runtime-trace", "debug-trace":
			if !attached {
				i++ // 这些选项的下一项是值，不是独立的 flag。
			}
		}
	}
	return value, found
}

// flagWords 按 Go 对 GOFLAGS 的规则拆分参数，支持用单引号或双引号包裹整项。
func flagWords(s string) ([]string, error) {
	const space = " \t\r\n"
	var words []string
	for s = strings.TrimLeft(s, space); s != ""; s = strings.TrimLeft(s, space) {
		if q := s[0]; q == '\'' || q == '"' {
			word, rest, ok := strings.Cut(s[1:], string(q))
			if !ok {
				return nil, fmt.Errorf("未闭合的引号 %c", q)
			}
			words, s = append(words, word), rest
			continue
		}
		i := strings.IndexAny(s, space)
		if i < 0 {
			return append(words, s), nil
		}
		words, s = append(words, s[:i]), s[i:]
	}
	return words, nil
}

func hasDevTag(value string) bool {
	if strings.ContainsAny(value, " '") {
		// Go 仍支持旧的空格分隔写法，例如 -tags 'dynamic dev'。
		tags, _ := flagWords(value)
		return slices.Contains(tags, "dev")
	}
	return slices.Contains(strings.Split(value, ","), "dev")
}

func releaseTags(goBin, root string, goArgs []string) (string, error) {
	if tags, ok := buildTags(goArgs); ok {
		return tags, nil
	}
	// go env 同时读取进程环境和 go env -w 写入的配置。
	cmd := exec.Command(goBin, "env", "GOFLAGS")
	cmd.Dir, cmd.Stderr = root, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	flags, err := flagWords(string(out))
	if err != nil {
		return "", err
	}
	tags, _ := buildTags(flags)
	return tags, nil
}

func needsInstall(webDir, modules string) bool {
	if _, err := os.Stat(filepath.Join(webDir, "package-lock.json")); err != nil {
		return false
	}
	return !hasInstalledDeps(webDir, modules)
}

// checkDist 拒绝替换链接或非目录文件。不存在的 dist 是正常的首次构建。
func checkDist(dir string) error {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s 必须是普通目录", filepath.ToSlash(dir))
	}
	return nil
}

// publishDist 用刚构建的产物替换 dist。替换失败时恢复上一份，恢复失败时保留备份目录。
func publishDist(staged, dist string) (keepBackup bool, err error) {
	if err := checkDist(dist); err != nil {
		return false, err
	}
	placeholder := filepath.Join(dist, ".gitkeep")
	if fi, err := os.Lstat(placeholder); err == nil {
		if !fi.Mode().IsRegular() {
			return false, fmt.Errorf("%s 必须是普通文件", filepath.ToSlash(placeholder))
		}
		if err := copyFile(placeholder, filepath.Join(staged, ".gitkeep"), fi.Mode().Perm()); err != nil {
			return false, err
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}

	previous := filepath.Join(filepath.Dir(staged), "previous")
	err = os.Rename(dist, previous)
	if os.IsNotExist(err) {
		return false, os.Rename(staged, dist)
	}
	if err != nil {
		return false, err
	}
	if err := os.Rename(staged, dist); err != nil {
		if restoreErr := os.Rename(previous, dist); restoreErr != nil {
			return true, fmt.Errorf("替换失败: %w；恢复失败: %v，旧产物保存在 %s", err, restoreErr, previous)
		}
		return false, err
	}
	return false, nil
}

// runRelease 在应用目录执行 go build。先完成前端构建，Go 加载包时才能嵌入新产物。
func runRelease(root string, fo frontendOpts, goArgs []string) int {
	if !validMode(fo.mode) {
		fmt.Fprintf(os.Stderr, "✗ 未知 -mode %q（可选 ssr / spa / template）\n", fo.mode)
		return 2
	}
	webDir := filepath.Join(root, "web")
	if st, err := os.Stat(webDir); err != nil || !st.IsDir() {
		fmt.Fprintf(os.Stderr, "✗ %s 下没有 web/：目录参数应指向含 main 包和 web/ 的应用目录\n", filepath.ToSlash(root))
		return 1
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗ 找不到 go 命令")
		return 1
	}
	tags, err := releaseTags(goBin, root, goArgs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗ 读取 GOFLAGS:", err)
		return 1
	}
	if hasDevTag(tags) {
		fmt.Fprintln(os.Stderr, "✗ release 的 go build 选项（含 GOFLAGS）带了 dev tag，会构建开发服务器")
		return 2
	}

	out := fo.out
	dist := filepath.Join(webDir, "dist")
	var keepBackup bool
	if out == "" {
		if err := checkDist(dist); err != nil {
			fmt.Fprintln(os.Stderr, "✗ 检查产物目录:", err)
			return 1
		}
		absWeb, err := filepath.Abs(webDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "✗ 定位前端目录:", err)
			return 1
		}
		stage, err := os.MkdirTemp(absWeb, ".wf-release-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "✗ 创建临时产物目录:", err)
			return 1
		}
		defer func() {
			if !keepBackup {
				if err := os.RemoveAll(stage); err != nil {
					fmt.Fprintln(os.Stderr, "⚠ 清理临时产物目录:", err)
				}
			}
		}()
		out = filepath.Join(stage, "dist")
	}

	modules := resolveModules(webDir, fo.modules)
	if needsInstall(webDir, modules) {
		fmt.Printf("[wf release] 安装依赖（package-lock.json → %s）\n", modules)
		if err := compiler.InstallStore(webDir, modules); err != nil {
			fmt.Fprintln(os.Stderr, "✗ install:", err)
			return 1
		}
	}
	fmt.Println("[wf release] 构建前端")
	if code := runBuild(root, modules, fo.split, fo.prerender, fo.base, out, fo.mode, fo.noPublic); code != 0 {
		return code
	}
	if fo.out == "" {
		keepBackup, err = publishDist(out, dist)
		if err != nil {
			fmt.Fprintln(os.Stderr, "✗ 替换产物目录:", err)
			return 1
		}
		fmt.Println("[wf release] 产物已更新:", filepath.ToSlash(dist))
	}

	fmt.Printf("[wf release] go build %s\n", strings.Join(goArgs, " "))
	cmd := exec.Command(goBin, append([]string{"build"}, goArgs...)...)
	cmd.Dir = root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "✗ go build:", err)
		return 1
	}
	fmt.Println("✅ release 完成")
	return 0
}
