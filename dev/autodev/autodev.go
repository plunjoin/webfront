//go:build !dev

package autodev

// autodev.go：默认（非 dev）构建里的启动器。-tags dev 构建不编译本文件，所以
// dev 版本里这个包是空的，不会递归。

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
)

// init 放在包初始化阶段而不是 dev.Handler 里：应用的 main 在调用 dev.Handler 之前
// 往往已经打开数据库、读完配置甚至占了端口，那时再换进程会重复这些副作用，
// 也可能让新进程因端口被占而起不来。
func init() {
	if !enabled(os.Getenv(envName)) {
		return
	}
	exe, err := os.Executable()
	if err != nil || !underGoRun(exe) {
		return
	}
	// 路径符合 go run 的输出布局。无法重新运行时，提示显式的开发命令。
	p, why := newPlan()
	if p == nil {
		fmt.Fprintln(os.Stderr, "[wf autodev] 未接管（按普通构建运行，没有 HMR）："+why)
		return
	}
	os.Exit(p.run())
}

// plan 是接管后要执行的那条命令。
type plan struct {
	goBin string
	args  []string
}

// newPlan 组装 `go run -tags <tags>,dev <pkg> <args...>`。
// 返回 nil 时 why 是要告诉用户的原因。
func newPlan() (p *plan, why string) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return nil, "读不到构建信息，无法确定包路径；改用 `go run -tags dev .`"
	}
	pkg := bi.Path
	if pkg == "" || pkg == "command-line-arguments" {
		return nil, "这次 go run 带的是 .go 文件列表，找不到包路径来重建 dev 版本；改用 `go run .` 或 `go run -tags dev .`"
	}
	if bi.Main.Version != "(devel)" {
		return nil, "自动接管仅支持本地模块中的 `go run .`；请切换到应用目录"
	}
	wd, err := os.Getwd()
	if err != nil || !inModule(wd) {
		return nil, "当前目录不在 Go 模块内，包 " + pkg + " 无法从这里解析；请 cd 进模块再 go run，或直接用 `go run -tags dev`"
	}
	goBin := findGo()
	if goBin == "" {
		return nil, "找不到 go 命令，无法重建 dev 版本；请改用 `go run -tags dev .`"
	}
	// 依赖缺失时先装好，再把 dev 构建需要的 -tags dev 交给子进程。
	// DevServer 启动时就会读取 manifest 建立 import map，所以安装必须发生在重建之前。
	if depsEnabled(os.Getenv(depsEnv)) && depsMissing(webDirForDeps(wd)) {
		if err := installDeps(goBin, wd); err != nil {
			fmt.Fprintln(os.Stderr, "[wf autodev] 自动安装依赖失败；请手动执行 `go run ./cmd/wf install`，或设置 WF_AUTODEV_DEPS=0 后重试:", err)
			os.Exit(1)
		}
	}
	return &plan{goBin: goBin, args: devArgs(pkg, bi.Settings, os.Args[1:])}, ""
}

// installDeps 在独立进程里用 lockfile 物化依赖。安装器不能 import 进本包：
// 那会把 esbuild / goja 链进每个默认构建的应用。
func installDeps(goBin, wd string) error {
	web := webDirForDeps(wd)
	if web == "" {
		return nil
	}
	pkg := installerPkg()
	if pkg == "" {
		return fmt.Errorf("无法确定 webfront 模块路径；请用 `go run ./cmd/wf install` 手动安装")
	}
	modules := "wf_modules"
	for _, name := range []string{"wf_modules", "node_modules"} {
		if _, err := os.Stat(filepath.Join(web, name, ".store", "manifest.json")); err == nil {
			modules = name
			break
		}
	}
	fmt.Fprintf(os.Stderr, "[wf autodev] 检测到前端依赖缺失，按 package-lock.json 安装到 %s\n", modules)
	cmd := exec.Command(goBin, "run", pkg+"/dev/autodev/installcmd", web, modules)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "[wf autodev] 前端依赖已就绪")
	return nil
}

// findGo 先走 PATH（GOTOOLCHAIN 切换版本时 PATH 上的 go 会自己转交给对应工具链），
// 找不到再退回编译时记录的 GOROOT：用绝对路径 /opt/go/bin/go run . 启动时 PATH 里可能没有 go。
func findGo() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	if root := runtime.GOROOT(); root != "" {
		p := filepath.Join(root, "bin", name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// run 执行 plan 并返回应当使用的退出码。
//
// 子进程继承 stdin / stdout / stderr 与工作目录（应用里的 ./web 等相对路径与
// 直接 go run 时一致）。WF_DEV=1 与 wf dev 注入的一致（开发态错误页）；WF_AUTODEV=0
// 是双保险：dev 版本里本包本来就是空的，这里再保证无论如何不会递归。
func (p *plan) run() int {
	fmt.Fprintln(os.Stderr, "[wf autodev] 检测到 go run，改以 dev 模式运行（-tags dev，前端 HMR）；WF_AUTODEV=0 关闭")

	cmd := exec.Command(p.goBin, p.args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "WF_DEV=1", envName+"=0")

	// Ctrl-C 会同时送达整个前台进程组，子进程自己会退出。这里先接管中断信号再启动
	// 子进程：本进程不会比子进程先走，终端提示符也不会抢在子进程收尾日志之前出现。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "[wf autodev] 启动 go 失败: %v\n", err)
		return 1
	}
	if err := cmd.Wait(); err == nil {
		return 0
	}
	if code := cmd.ProcessState.ExitCode(); code > 0 {
		return code
	}
	return 1
}
