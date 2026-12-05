package autodev

// 端到端：真的用 `go run` / `go build` 跑 testdata/probe，验证两件事——
//   - go run 起的进程被换成 -tags dev 的版本（参数、退出状态都保留）；
//   - go build 出来的二进制、关闭开关、.go 文件列表写法都不会被接管。

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const probePkg = "./testdata/probe"

// probeEnv 给子进程的环境：去掉可能从外层继承的开关，再叠加测试自己的。
func probeEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, envName+"=") || strings.HasPrefix(kv, "WF_DEV=") || strings.HasPrefix(kv, "PROBE_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

// runCmd 运行命令并分别返回 stdout / stderr；超时直接失败，避免递归拉起进程时挂死 CI。
func runCmd(t *testing.T, env []string, name string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = env
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", name, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(3 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatalf("%s %v 超时\nstdout:\n%s\nstderr:\n%s", name, args, so.String(), se.String())
	}
	return so.String(), se.String(), err
}

func requireGo(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short 跳过需要 go run / go build 的集成测试")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("找不到 go 命令")
	}
}

// probeLine 取 probe 输出的那一行。
func probeLine(t *testing.T, stdout string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "PROBE ") {
			return strings.TrimSpace(line)
		}
	}
	t.Fatalf("stdout 里没有 PROBE 行:\n%s", stdout)
	return ""
}

func TestGoRunTakesOverIntoDev(t *testing.T) {
	requireGo(t)

	// 连续跑两次：第一次走 go-build 临时目录，第二次起 go run 会命中可执行文件缓存。
	// 两种路径都必须被识别。
	for i := 1; i <= 2; i++ {
		stdout, stderr, err := runCmd(t, probeEnv(), "go", "run", probePkg, "alpha", "--beta=2")
		if err != nil {
			t.Fatalf("第 %d 次 go run 失败: %v\nstdout:\n%s\nstderr:\n%s", i, err, stdout, stderr)
		}
		line := probeLine(t, stdout)
		for _, want := range []string{
			`flavor=dev`,                // 被换成了 -tags dev 的构建
			`wf_dev="1"`,                // 开发态错误页开关与 wf dev 一致
			`wf_autodev="0"`,            // 递归保险
			`args=["alpha" "--beta=2"]`, // 程序参数原样传递
		} {
			if !strings.Contains(line, want) {
				t.Fatalf("第 %d 次：输出缺少 %s\n%s\nstderr:\n%s", i, want, line, stderr)
			}
		}
		if !strings.Contains(stderr, "[wf autodev]") {
			t.Fatalf("第 %d 次：接管时应在 stderr 说明原因:\n%s", i, stderr)
		}
	}
}

// 用户写在 go run 上的 -tags / -ldflags 必须原样带进 dev 版本：
// `go run -tags dynamic .` 接管后不能悄悄丢掉 dynamic。
func TestGoRunTakeoverForwardsUserBuildFlags(t *testing.T) {
	requireGo(t)

	stdout, stderr, err := runCmd(t, probeEnv(), "go", "run",
		"-tags", "extra", "-ldflags", "-X main.stamp=from-user", probePkg)
	if err != nil {
		t.Fatalf("go run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	line := probeLine(t, stdout)
	for _, want := range []string{`flavor=dev`, `extra=on`, `stamp="from-user"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("dev 版本丢了用户的构建参数，缺少 %s:\n%s\nstderr:\n%s", want, line, stderr)
		}
	}
}

// 被接管的进程非零退出时，整条链路也必须非零退出（脚本 / CI 依赖退出码）。
// go run 自己不传递程序的具体退出码，只会打印 "exit status N"。
func TestGoRunTakeoverPropagatesFailure(t *testing.T) {
	requireGo(t)

	stdout, stderr, err := runCmd(t, probeEnv("PROBE_EXIT=7"), "go", "run", probePkg)
	if err == nil {
		t.Fatalf("子进程退出 7，外层 go run 却成功了\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if !strings.Contains(probeLine(t, stdout), "flavor=dev") {
		t.Fatalf("应已被接管:\n%s", stdout)
	}
	if !strings.Contains(stderr, "exit status 7") {
		t.Fatalf("stderr 里应有 dev 进程的 exit status 7:\n%s", stderr)
	}
}

func TestGoRunWithOptOutStaysProd(t *testing.T) {
	requireGo(t)

	for _, v := range []string{"0", "off"} {
		stdout, stderr, err := runCmd(t, probeEnv(envName+"="+v), "go", "run", probePkg)
		if err != nil {
			t.Fatalf("%s=%s: %v\nstderr:\n%s", envName, v, err, stderr)
		}
		line := probeLine(t, stdout)
		if !strings.Contains(line, "flavor=prod") || !strings.Contains(line, `wf_dev=""`) {
			t.Fatalf("%s=%s 时应按生产形态运行:\n%s", envName, v, line)
		}
		if strings.Contains(stderr, "[wf autodev]") {
			t.Fatalf("显式关闭时不应打印任何 autodev 提示:\n%s", stderr)
		}
	}
}

func TestBuiltBinaryOutsideGoCacheStaysProd(t *testing.T) {
	requireGo(t)

	bin := filepath.Join(t.TempDir(), "probe")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, _, err := runCmd(t, probeEnv(), "go", "build", "-o", bin, probePkg); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	stdout, stderr, err := runCmd(t, probeEnv(), bin, "x")
	if err != nil {
		t.Fatalf("运行构建产物: %v\nstderr:\n%s", err, stderr)
	}
	line := probeLine(t, stdout)
	for _, want := range []string{`flavor=prod`, `wf_dev=""`, `wf_autodev=""`, `args=["x"]`} {
		if !strings.Contains(line, want) {
			t.Fatalf("构建产物不应被接管，缺少 %s:\n%s", want, line)
		}
	}
	if strings.Contains(stderr, "[wf autodev]") {
		t.Fatalf("构建产物不应有任何 autodev 输出:\n%s", stderr)
	}
}

// `go run a.go b.go`（.go 文件列表）拿不到包路径：不接管，但必须说明原因，
// 不能让人以为 HMR 坏了。
func TestGoRunWithFileListExplainsWhyNotTakenOver(t *testing.T) {
	requireGo(t)

	stdout, stderr, err := runCmd(t, probeEnv(), "go", "run",
		filepath.Join("testdata", "probe", "main.go"),
		filepath.Join("testdata", "probe", "flavor_prod.go"),
		filepath.Join("testdata", "probe", "extra_off.go"))
	if err != nil {
		t.Fatalf("go run 文件列表: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(probeLine(t, stdout), "flavor=prod") {
		t.Fatalf("文件列表写法应按生产形态运行:\n%s", stdout)
	}
	if !strings.Contains(stderr, "[wf autodev] 未接管") || !strings.Contains(stderr, ".go 文件列表") {
		t.Fatalf("应说明为什么没有接管:\n%s", stderr)
	}
}
