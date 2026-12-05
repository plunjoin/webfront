// probe 是 autodev 端到端测试的被测程序：只报告“我是哪种构建、环境和参数是什么”。
// 它所在的 testdata 目录不会被 ./... 匹配，只有测试显式指定路径时才会编译。
package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"strconv"

	_ "github.com/plunjoin/webfront/dev/autodev"
)

// stamp 由测试通过 -ldflags "-X main.stamp=..." 注入，用来证明 ldflags 被带进了 dev 版本。
var stamp string

func main() {
	mainVer := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		mainVer = bi.Main.Version
	}
	fmt.Printf("PROBE flavor=%s extra=%s stamp=%q mainver=%q wf_dev=%q wf_autodev=%q args=%q\n",
		flavor, extra, stamp, mainVer, os.Getenv("WF_DEV"), os.Getenv("WF_AUTODEV"), os.Args[1:])
	if v := os.Getenv("PROBE_EXIT"); v != "" {
		n, _ := strconv.Atoi(v)
		os.Exit(n)
	}
}
