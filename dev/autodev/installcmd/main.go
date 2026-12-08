// installcmd 是 autodev 专用的最小安装器入口。
//
// 它只链接标准库和 dev/autodev/installer，不会被应用直接 import。autodev 在
// 发现前端依赖缺失时执行 `go run <module>/dev/autodev/installcmd <webDir> <modules>`，
// 让默认生产二进制不必链接 esbuild / goja 这些只在安装和开发期需要的依赖。
package main

import (
	"fmt"
	"os"

	"github.com/plunjoin/webfront/dev/autodev/installer"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: installcmd <webDir> <modulesDir>")
		os.Exit(2)
	}
	if err := installer.InstallStore(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "install error:", err)
		os.Exit(1)
	}
}
