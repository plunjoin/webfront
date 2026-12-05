package autodev

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
)

func TestEnabled(t *testing.T) {
	for _, v := range []string{"", "1", "on", "true", "yes", "anything"} {
		if !enabled(v) {
			t.Errorf("enabled(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"0", "off", "OFF", "false", "False", "no", " 0 ", "disable", "disabled"} {
		if enabled(v) {
			t.Errorf("enabled(%q) = true, want false", v)
		}
	}
}

// underGoRun 的误判代价远大于漏判（误判 = 线上进程悄悄变成 dev），所以这里反例比正例多。
func TestUnderGoRun(t *testing.T) {
	hex64 := "cd" + strings.Repeat("ab", 31)

	yes := []string{
		// 首次构建：go run 的临时目录
		"/tmp/go-build1234567/b001/exe/app",
		"/var/folders/xy/abc/T/go-build987654321/b001/exe/webfront-basic",
		"C:/Users/ADMINI~1/AppData/Local/Temp/go-build3687834676/b001/exe/cachetest.exe",
		// 后续运行：可执行文件缓存
		"/home/u/.cache/go-build/cd/" + hex64 + "-d/app",
		"C:/Users/Administrator/AppData/Local/go-build/cd/" + hex64 + "-d/cachetest.exe",
	}
	for _, p := range yes {
		if !underGoRun(filepath.FromSlash(p)) {
			t.Errorf("underGoRun(%q) = false, want true", p)
		}
	}

	no := []string{
		"",
		"app",
		"relative/exe/app",
		// 正常部署、go build -o、go install
		"/usr/local/bin/app",
		"/srv/app/app",
		"/home/u/go/bin/app",
		"C:/Program Files/app/app.exe",
		// go test 的测试二进制在 go-build*/b*/ 下，但不在 exe/ 里
		"/tmp/go-build123/b001/app.test",
		// 目录名像但不完整
		"/tmp/go-build/b001/exe/app",    // go-build 后没有数字
		"/tmp/go-build123/bxyz/exe/app", // b 后不是数字
		"/tmp/go-build123/001/exe/app",  // 缺 b 前缀
		"/tmp/go-build123/b001/bin/app", // 不是 exe
		"/tmp/go-build123/b001/exe",     // exe 本身是文件名
		"/srv/app/go-buildX/b001/exe/app",
		// 缓存路径的各种不完整形态
		"/opt/cd/" + hex64 + "/app",                    // 没有 -d
		"/opt/cd/" + hex64[:63] + "-d/app",             // 长度 63
		"/opt/cd/" + hex64 + "0-d/app",                 // 长度 65
		"/opt/cd/" + strings.ToUpper(hex64) + "-d/app", // 大写
		"/opt/c/" + hex64 + "-d/app",                   // 上一级不是 2 位
		"/opt/cdx/" + hex64 + "-d/app",
		"/opt/ab/" + hex64 + "-d/app",                      // 桶名与哈希前两位不一致
		"/opt/zz/" + hex64 + "-d/app",                      // 上一级不是十六进制
		"/opt/cd/" + strings.Repeat("gh12", 16) + "-d/app", // 内容不是十六进制
	}
	for _, p := range no {
		if underGoRun(filepath.FromSlash(p)) {
			t.Errorf("underGoRun(%q) = true, want false", p)
		}
	}
}

func TestDevArgs(t *testing.T) {
	const pkg = "example.com/app/cmd/server"

	t.Run("no settings", func(t *testing.T) {
		got := devArgs(pkg, nil, nil)
		want := []string{"run", "-tags", "dev", pkg}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("tags and flags forwarded, program args last", func(t *testing.T) {
		settings := []debug.BuildSetting{
			{Key: "-buildmode", Value: "exe"},
			{Key: "-compiler", Value: "gc"},
			{Key: "-gcflags", Value: "all=-N -l"},
			{Key: "-ldflags", Value: "-s -w"},
			{Key: "-tags", Value: "dynamic, sqlite"},
			{Key: "-trimpath", Value: "true"},
			{Key: "CGO_ENABLED", Value: "0"},
			{Key: "vcs", Value: "git"},
		}
		got := devArgs(pkg, settings, []string{"serve", "--port=9000"})
		want := []string{
			"run", "-tags", "dynamic,sqlite,dev",
			"-gcflags=all=-N -l", "-ldflags=-s -w", "-trimpath",
			pkg, "serve", "--port=9000",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q\nwant %q", got, want)
		}
	})

	t.Run("dev tag not duplicated", func(t *testing.T) {
		got := devArgs(pkg, []debug.BuildSetting{{Key: "-tags", Value: "dev,dynamic"}}, nil)
		want := []string{"run", "-tags", "dev,dynamic", pkg}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("boolean flags only when true", func(t *testing.T) {
		got := devArgs(pkg, []debug.BuildSetting{
			{Key: "-race", Value: "true"},
			{Key: "-msan", Value: "false"},
			{Key: "-trimpath", Value: "false"},
		}, nil)
		want := []string{"run", "-tags", "dev", "-race", pkg}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("program args that look like flags are not parsed", func(t *testing.T) {
		got := devArgs(pkg, nil, []string{"-tags", "x", "--", "-v"})
		want := []string{"run", "-tags", "dev", pkg, "-tags", "x", "--", "-v"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestInModule(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	// 临时目录的某个祖先目录自己就是模块时，“不在模块内”这一半没法构造。
	if inModule(deep) {
		t.Skip("临时目录位于某个 Go 模块内，跳过“不在模块内”的断言")
	}

	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !inModule(deep) {
		t.Fatal("有 go.mod 的祖先目录下应该在模块内")
	}

	// go.work 也算（工作区模式）。
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.work"), []byte("go 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !inModule(ws) {
		t.Fatal("go.work 所在目录应该算在工作区内")
	}
}
