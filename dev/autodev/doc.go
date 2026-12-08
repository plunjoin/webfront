// Package autodev 让 `go run .` 直接进入开发模式（DevServer + HMR）：不需要
// `-tags dev`，也不需要事先构建前端产物 dist。
//
// 用法：在应用的 main 包里空导入一次，其余接线（dev.Handler）保持不变：
//
//	import (
//		"github.com/plunjoin/webfront/dev"
//		_ "github.com/plunjoin/webfront/dev/autodev"
//	)
//
// 为什么需要它：DevServer（esbuild / fsnotify / websocket，约 +4.5MB）只编译进
// `-tags dev` 构建，生产二进制里没有。而 `go run .` 与 `go build` 用的是同一组默认
// tag，编译期区分不了它们——所以默认构建里放一个很小的启动器：进程最早期（包 init）
// 发现自己是被 `go run` 拉起的，就改为执行
//
//	go run -tags dev <本程序的包路径> <原参数>
//
// 并把退出码带回来。dev 构建里这个包是空的，不会递归。
//
// 接管前还会检查前端依赖：项目有 web/package-lock.json、却没有可用的 wf_modules
// 或 node_modules 时，autodev 会按 lockfile 自动安装，再重建 dev 版本。已有依赖不会
// 重复安装；安装失败会停止启动，不会退回没有 HMR 的生产形态。安装走独立的
// installcmd 子进程，默认生产二进制不会因此链接安装器 / esbuild / goja。
//
// Go 没有公开的启动方式标记。本包根据 Go 临时目录 / 可执行文件缓存的路径布局识别
// `go run .`，普通部署路径上的二进制走生产形态。若工具链改变布局，可用 `go run -tags dev .`。
//
// 开关与限制：
//   - WF_AUTODEV=0（或 off / false / no）关闭整个接管，按生产形态运行；
//   - WF_AUTODEV_DEPS=0（或 off / false / no）只关闭依赖自动安装，HMR 接管不受影响；
//   - `go run main.go` 这种带文件列表的写法无法定位包路径，不会接管（提示后按生产运行）；
//   - 只负责前端热更。改 .go 后需要重新运行；要自动重编译重启请用 `wf dev`；
//   - 默认构建仍会先编译一次（应用若 //go:embed dist，需要 dist 目录存在，提交 .gitkeep
//     即可），随后再编译 dev 版本；两次都走 Go 构建缓存，只有第一次慢。
package autodev
