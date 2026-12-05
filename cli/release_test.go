package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func TestSplitGoArgs(t *testing.T) {
	cases := []struct {
		name    string
		in      []string
		wf, go_ []string
	}{
		{"no separator", []string{"release", "-mode", "spa", "./app"}, []string{"release", "-mode", "spa", "./app"}, nil},
		{"separator splits", []string{"release", "./app", "--", "-o", "x"}, []string{"release", "./app"}, []string{"-o", "x"}},
		{"nothing after separator", []string{"release", "--"}, []string{"release"}, []string{}},
		// 只在第一个 -- 处切，之后的 -- 属于 go build（例如传给被构建程序的参数分隔符）。
		{"only first separator", []string{"release", "--", "-tags", "a", "--", "b"}, []string{"release"}, []string{"-tags", "a", "--", "b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wf, goArgs := splitGoArgs(c.in)
			if !reflect.DeepEqual(wf, c.wf) {
				t.Errorf("wf = %q, want %q", wf, c.wf)
			}
			if !reflect.DeepEqual(goArgs, c.go_) {
				t.Errorf("goArgs = %#v, want %#v", goArgs, c.go_)
			}
		})
	}
}

func TestReleaseDevTag(t *testing.T) {
	cases := []struct {
		args []string
		dev  bool
	}{
		{[]string{"-tags", "dev"}, true},
		{[]string{"-tags=dev"}, true},
		{[]string{"--tags", "dev"}, true},
		{[]string{"--tags=dev"}, true},
		{[]string{"-tags=dynamic,dev"}, true},
		{[]string{"-tags=dev,dynamic"}, true},
		{[]string{"-tags=dynamic 'dev'"}, true},
		{[]string{"-o", "app", "-tags=sqlite,dev", "-ldflags", "-s -w"}, true},
		{nil, false},
		{[]string{"-tags", "dynamic"}, false},
		{[]string{"-tags=devtools,mydev"}, false},
		{[]string{"-tags=dev", "-tags=dynamic"}, false},
		{[]string{"-o", "-tags=dev"}, false},
	}
	for _, tc := range cases {
		tags, _ := buildTags(tc.args)
		if got := hasDevTag(tags); got != tc.dev {
			t.Errorf("%q: dev = %t, want %t", tc.args, got, tc.dev)
		}
	}
}

func TestReleaseReadsGoFlags(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("找不到 go 命令")
	}
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "web", "dist", "index.html"), "previous")
	goEnv := filepath.Join(root, "go.env")
	writeTestFile(t, goEnv, "GOFLAGS='-tags=dynamic dev'\n")
	t.Setenv("GOENV", goEnv)
	t.Setenv("GOFLAGS", "")
	if code := Run([]string{"release", root}); code != 2 {
		t.Fatalf("GOFLAGS 里的 dev tag 应拒绝，exit = %d", code)
	}
	if got := listNames(t, filepath.Join(root, "web")); !reflect.DeepEqual(got, []string{"dist"}) {
		t.Fatalf("拒绝后不应改动 web/: %v", got)
	}
	t.Setenv("GOFLAGS", "-tags=dev")
	if code := Run([]string{"release", root}); code != 2 {
		t.Fatalf("环境变量里的 dev tag 应拒绝，exit = %d", code)
	}
	tags, err := releaseTags(goBin, root, []string{"-tags=dynamic"})
	if err != nil || tags != "dynamic" {
		t.Fatalf("命令行 -tags 应覆盖 GOFLAGS，tags = %q, err = %v", tags, err)
	}
}

func TestNeedsInstall(t *testing.T) {
	web := t.TempDir()

	// 没有 lockfile：没法装，不需要装。
	if needsInstall(web, "wf_modules") {
		t.Fatal("没有 package-lock.json 时不应触发 install")
	}

	// 有 lockfile、依赖目录为空：需要。
	writeTestFile(t, filepath.Join(web, "package-lock.json"), "{}")
	if !needsInstall(web, "wf_modules") {
		t.Fatal("有 lockfile 且依赖目录不存在时应触发 install")
	}

	// 依赖目录已有内容（哪怕是 npm / pnpm 装的平铺 node_modules）：不碰。
	writeTestFile(t, filepath.Join(web, "node_modules", "react", "package.json"), "{}")
	if needsInstall(web, "node_modules") {
		t.Fatal("依赖目录有内容时不应再次 install")
	}
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestCheckDist(t *testing.T) {
	t.Run("missing dir is valid", func(t *testing.T) {
		if err := checkDist(filepath.Join(t.TempDir(), "dist")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("file instead of dir is an error", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "dist")
		writeTestFile(t, p, "x")
		if err := checkDist(p); err == nil {
			t.Fatal("非目录应报错")
		}
	})
	t.Run("symlink refused", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "dist")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Skipf("当前环境不能创建符号链接: %v", err)
		}
		if err := checkDist(link); err == nil {
			t.Fatal("符号链接应被拒绝")
		}
	})
}

func TestPublishDistRestoresPreviousOnFailure(t *testing.T) {
	root, temp := t.TempDir(), t.TempDir()
	dist := filepath.Join(root, "dist")
	writeTestFile(t, filepath.Join(dist, "index.html"), "previous")
	// 没有 staging 产物，第二次 rename 失败，旧 dist 必须恢复。
	if keep, err := publishDist(filepath.Join(temp, "missing"), dist); err == nil || keep {
		t.Fatalf("应报替换失败且成功恢复，keep = %t, err = %v", keep, err)
	}
	if got, err := os.ReadFile(filepath.Join(dist, "index.html")); err != nil || string(got) != "previous" {
		t.Fatalf("previous dist = %q, err = %v", got, err)
	}
}

// 选项解析：错误的用法必须在碰磁盘之前就拒绝。
func TestReleaseRejectsBadUsageBeforeTouchingDisk(t *testing.T) {
	newApp := func(t *testing.T) (root, stale string) {
		root = t.TempDir()
		writeTestFile(t, filepath.Join(root, "web", "src", "entry-client.tsx"), "document.title='x'\n")
		stale = filepath.Join(root, "web", "dist", "stale.html")
		writeTestFile(t, stale, "stale")
		return root, stale
	}

	cases := []struct {
		name string
		args func(root string) []string
		want int
	}{
		{"invalid frontend mode", func(r string) []string { return []string{"release", "-mode", "other", r} }, 2},
		{"dev tag in go build args", func(r string) []string { return []string{"release", "-mode", "spa", r, "--", "-tags", "dynamic,dev"} }, 2},
		{"dev tag, = form", func(r string) []string { return []string{"release", "-mode", "spa", r, "--", "-tags=dev"} }, 2},
		// wf dev 的选项在 release 里默默忽略会造成“构建成功但没带 tag”，所以直接拒绝。
		{"wf dev option -tags", func(r string) []string { return []string{"release", "-tags", "dynamic", r} }, 2},
		{"wf dev option -ldflags", func(r string) []string { return []string{"release", "-ldflags", "-s", r} }, 2},
		{"wf dev option -run", func(r string) []string { return []string{"release", "-run", "x", r} }, 2},
		{"wf dev option -watch", func(r string) []string { return []string{"release", "-watch", ".", r} }, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, stale := newApp(t)
			if got := Run(c.args(root)); got != c.want {
				t.Fatalf("exit = %d, want %d", got, c.want)
			}
			if _, err := os.Stat(stale); err != nil {
				t.Fatalf("拒绝之前不应已经清空 dist: %v", err)
			}
		})
	}

	t.Run("no web dir", func(t *testing.T) {
		if got := Run([]string{"release", t.TempDir()}); got != 1 {
			t.Fatalf("exit = %d, want 1", got)
		}
	})
}

// writeReleaseApp 在临时目录里建一个最小应用：//go:embed all:web/dist，运行时列出嵌入的文件。
// 它把“产物真的进了二进制”这件事变成可观察的输出。
func writeReleaseApp(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.mod"), "module example.com/relapp\n\ngo 1.21\n")
	writeTestFile(t, filepath.Join(root, "main.go"), `package main

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed all:web/dist
var dist embed.FS

func main() {
	_ = fs.WalkDir(dist, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			fmt.Println("EMBED", p)
		}
		return nil
	})
}
`)
	writeTestFile(t, filepath.Join(root, "web", "src", "entry-client.tsx"), "document.title = 'release-e2e'\n")
	writeTestFile(t, filepath.Join(root, "web", "dist", ".gitkeep"), "")
	return root
}

func embedded(t *testing.T, bin string) []string {
	t.Helper()
	var so, se bytes.Buffer
	cmd := exec.Command(bin)
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		t.Fatalf("运行 %s: %v\n%s", bin, err, se.String())
	}
	var out []string
	for _, line := range strings.Split(so.String(), "\n") {
		if f, ok := strings.CutPrefix(strings.TrimSpace(line), "EMBED "); ok {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func binName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// 端到端：旧产物被清掉、新产物被构建、二进制里嵌入的是新产物。
// 这正是“go build 之前必须先有产物”这个约束的验收。
func TestReleaseBuildsFrontendThenEmbedsIt(t *testing.T) {
	if testing.Short() {
		t.Skip("-short 跳过需要 go build 的集成测试")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("找不到 go 命令")
	}

	root := writeReleaseApp(t)
	// 模拟“上一次构建或开发期留下的过期产物”：不清理就会被一起嵌进二进制。
	writeTestFile(t, filepath.Join(root, "web", "dist", "stale.html"), "stale")
	writeTestFile(t, filepath.Join(root, "web", "dist", "pages", "removed-route.html"), "stale")

	bin := filepath.Join(t.TempDir(), binName("app"))
	if code := Run([]string{"release", "-mode", "spa", root, "--", "-o", bin}); code != 0 {
		t.Fatalf("release exit = %d", code)
	}

	got := embedded(t, bin)
	for _, want := range []string{"web/dist/.gitkeep", "web/dist/index.html", "web/dist/assets/client.js"} {
		found := false
		for _, g := range got {
			if g == want {
				found = true
			}
		}
		if !found {
			t.Errorf("二进制里缺少 %s，实际嵌入: %q", want, got)
		}
	}
	for _, g := range got {
		if strings.Contains(g, "stale") || strings.Contains(g, "removed-route") {
			t.Errorf("过期产物被嵌进了二进制: %s", g)
		}
	}
}

// 前端构建失败时：退出码非零，并且绝不执行 go build（否则会带着空 / 旧产物发版）。
func TestReleaseStopsWhenFrontendBuildFails(t *testing.T) {
	if testing.Short() {
		t.Skip("-short 跳过需要 go build 的集成测试")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("找不到 go 命令")
	}

	root := writeReleaseApp(t)
	web := filepath.Join(root, "web")
	writeTestFile(t, filepath.Join(web, "dist", "index.html"), "previous build")
	writeTestFile(t, filepath.Join(web, "src", "entry-client.tsx"), "const broken =\n")

	bin := filepath.Join(t.TempDir(), binName("app"))
	if code := Run([]string{"release", "-mode", "spa", root, "--", "-o", bin}); code == 0 {
		t.Fatal("前端构建失败时 release 应非零退出")
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("前端构建失败后不应产出二进制（err=%v）", err)
	}
	if got, err := os.ReadFile(filepath.Join(web, "dist", "index.html")); err != nil || string(got) != "previous build" {
		t.Fatalf("前端构建失败后应保留旧产物，index.html = %q, err = %v", got, err)
	}
	if got := listNames(t, web); !reflect.DeepEqual(got, []string{"dist", "src"}) {
		t.Fatalf("前端构建失败后应清理临时目录，web = %q", got)
	}
}

// 用了 -out 说明用户自己管理产物位置和 embed 路径：release 不替用户清空目录，
// 但前端产物必须在 go build 前落到应用嵌入的目录里。
func TestReleaseWithOutDoesNotCleanTheDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("-short 跳过需要 go build 的集成测试")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("找不到 go 命令")
	}

	root := writeReleaseApp(t)
	out := filepath.Join(root, "custom-dist")
	writeTestFile(t, filepath.Join(root, "main.go"), `package main

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed all:custom-dist
var dist embed.FS

func main() {
	_ = fs.WalkDir(dist, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			fmt.Println("EMBED", p)
		}
		return nil
	})
}
`)
	writeTestFile(t, filepath.Join(out, "hand-written.txt"), "mine")

	bin := filepath.Join(t.TempDir(), binName("app"))
	if code := Run([]string{"release", "-mode", "spa", "-out", out, root, "--", "-o", bin}); code != 0 {
		t.Fatalf("release exit = %d", code)
	}
	if _, err := os.Stat(filepath.Join(out, "hand-written.txt")); err != nil {
		t.Fatalf("-out 目录里用户自己的文件不应被删: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "index.html")); err != nil {
		t.Fatalf("产物应写到 -out 目录: %v", err)
	}
	got := embedded(t, bin)
	for _, want := range []string{
		"custom-dist/assets/client.js",
		"custom-dist/hand-written.txt",
		"custom-dist/index.html",
	} {
		found := false
		for _, file := range got {
			if file == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("二进制里缺少 %s", want)
		}
	}
}
