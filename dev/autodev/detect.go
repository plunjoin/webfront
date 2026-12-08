package autodev

// detect.go：判断“我是不是被 go run 拉起的”，以及拼出 dev 重建命令的纯函数。
//
// 没有 build tag：两种构建都编译，单元测试也就能在两种 tag 下都跑。真正接管进程的
// init 在 autodev.go（!dev）里。这里只依赖标准库，而且不起子进程、不读文件（inModule 除外，
// 它只在已经确认是 go run 之后才会被调用）——生产二进制里每次启动只会付出一次
// os.Executable 与几次字符串比较。

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// envName 是总开关：WF_AUTODEV=0 / off / false / no 关闭接管。
const envName = "WF_AUTODEV"

// enabled 解释开关的值；未设置（空串）视为开启。
func enabled(v string) bool {
	switch lowerTrim(v) {
	case "0", "off", "false", "no", "disable", "disabled":
		return false
	}
	return true
}

func lowerTrim(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

// containsTag 同时接受 Go 的新逗号分隔写法与旧的空格分隔写法。
func containsTag(value, tag string) bool {
	for _, t := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if t == tag {
			return true
		}
	}
	return false
}

// underGoRun 判断 exe 是不是 `go run` 产出并执行的可执行文件。
//
// go run 把程序放在两种位置之一（都只看目录结构，不依赖 GOCACHE / GOTMPDIR 在哪）：
//
//  1. 首次构建：<tmp>/go-build<数字>/b<数字>/exe/<name>
//  2. 命中可执行文件缓存（同样的源码第二次 go run 起）：
//     <GOCACHE>/<2 位十六进制>/<64 位十六进制>-d/<name>
//
// Go 未提供用于识别 go run 的公开标记，这个判断依赖工具链的目录布局。
// 普通构建输出目录不会匹配这两种布局。
func underGoRun(exe string) bool {
	p := strings.Split(filepath.ToSlash(exe), "/")
	n := len(p)
	if n < 4 {
		return false
	}
	// 1) go-build<数字>/b<数字>/exe/<name>
	if p[n-2] == "exe" && strings.HasPrefix(p[n-3], "b") && isDigits(p[n-3][1:]) &&
		strings.HasPrefix(p[n-4], "go-build") && isDigits(p[n-4][len("go-build"):]) {
		return true
	}
	// 2) <xx>/<64 hex>-d/<name>
	if hash, ok := strings.CutSuffix(p[n-2], "-d"); ok && isHex(hash, 64) {
		return p[n-3] == hash[:2]
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// devArgs 拼出 `go run` 的参数：把当前进程的构建设置（go run 会记在构建信息里）原样带过去，
// 再补上 dev tag。用户写 `go run -tags dynamic -race .`，dev 版本就是
// `go run -tags dynamic,dev -race <pkg>`。
//
// 只转发“用户在命令行上写的构建选项”；GOOS / CGO_ENABLED 这类环境量由子进程继承，
// 不在这里重复。
func devArgs(pkg string, settings []debug.BuildSetting, argv []string) []string {
	var (
		tags  []string
		flags []string
	)
	for _, s := range settings {
		switch s.Key {
		case "-tags":
			for _, t := range strings.Split(s.Value, ",") {
				if t = strings.TrimSpace(t); t != "" {
					tags = append(tags, t)
				}
			}
		case "-race", "-msan", "-asan", "-trimpath":
			if s.Value == "true" {
				flags = append(flags, s.Key)
			}
		case "-gcflags", "-asmflags", "-ldflags":
			if s.Value != "" {
				flags = append(flags, s.Key+"="+s.Value)
			}
		}
	}
	if !containsTag(strings.Join(tags, ","), "dev") {
		tags = append(tags, "dev")
	}
	args := []string{"run", "-tags", strings.Join(tags, ",")}
	args = append(args, flags...)
	args = append(args, pkg)
	return append(args, argv...)
}

// inModule 从 dir 向上找 go.mod / go.work。
// 找不到说明当前目录不在任何模块里（例如在别处用绝对路径 go run），此时包路径无法
// 从当前目录解析，重建会失败，不如不接管并说明原因。
func inModule(dir string) bool {
	for {
		for _, name := range []string{"go.mod", "go.work"} {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
				return true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
