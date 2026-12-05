// 示例：单文件生产二进制（内嵌产物，零 Node、零 CGO）。
//
// 开发（不需要先构建 dist，改 web/src 即热更）：
//
//	go run ./cmd/wf install ./_examples/basic   → 一次性装依赖（等价 pnpm install）
//	go run .                                    → 在本目录执行；下面的 autodev 自动进入 dev 模式
//	wf dev                                      → 同上，且改 .go 自动重编译重启
//
// 发布（在仓库根执行）：
//
//	go run ./cmd/wf release ./_examples/basic -- -ldflags "-s -w" -o app.exe
//
// release 按需安装依赖、重建 web/dist，再执行 go build。wf 参数 -mode spa 可切换纯 SPA；
// 在 -- 之后加 -tags dynamic 则构建动态 SSR 版本。
//
// 手动两步也可以（wf build 再 go build）。go build 本身没有“构建前先跑一段命令”的
// 钩子，//go:embed 在加载包时就已展开，所以“发布时才构建前端”靠 wf release 保证顺序。
// 显式开发形态仍然可用：go run -tags dev .，或 go build -tags dev -o app.exe .（11.4MB）。
//
// 接线只有两处：
//   - dev.Handler：普通构建原样返回 fallback，-tags dev 构建由 DevServer 接管；
//   - 空导入 dev/autodev：go run 起的进程自动改以 -tags dev 重新运行；
//     首次编译仍需保留 web/dist/.gitkeep；WF_AUTODEV=0 可关闭自动接管。
//
// 默认构建不 import jsruntime / compiler，也不会因为 import dev 而带上
// esbuild / fsnotify / websocket（那些文件都带 //go:build dev）。
package main

import (
	"fmt"
	"net/http"

	"github.com/plunjoin/webfront"
	"github.com/plunjoin/webfront/dev"
	// go run 时自动进入 dev 模式，无需预构建前端。
	_ "github.com/plunjoin/webfront/dev/autodev"
)

func main() {
	mux := http.NewServeMux()
	// dev 构建：./web 的前端由 DevServer 接管；生产构建：fallback 原样返回。
	mux.Handle("/", dev.Handler("./web", prodHandler))
	fmt.Println("✅ webfront demo on http://localhost:8080")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		panic(err)
	}
}

// prodHandler 延迟到普通构建才执行：dev 构建里不会调用它，所以不要求
// web/dist 已经构建好（embed 声明也已拆到 !dev / dev 两个文件）。
func prodHandler() http.Handler {
	eng, err := newEngine()
	if err != nil {
		panic(err)
	}
	// 自动识别后的形态决定启动检查与页面分派。
	desc := modeDesc
	switch {
	case eng.Mode() == webfront.ModeSPA:
		desc = "纯客户端 SPA · 无 JS 引擎"
		if _, err := distFS.ReadFile("web/dist/index.html"); err != nil {
			fmt.Println("⚠ 二进制里没有 SPA 外壳 web/dist/index.html，请在仓库根目录运行发布构建")
			fmt.Println("   go run ./cmd/wf release -mode spa ./_examples/basic -- -o app.exe")
		}
	case eng.Static():
		if _, err := distFS.ReadDir("web/dist/pages"); err != nil {
			fmt.Println("⚠ 二进制里没有预渲染页面，请在仓库根目录运行发布构建")
			fmt.Println("   go run ./cmd/wf release ./_examples/basic -- -o app.exe")
		}
	}
	mux := http.NewServeMux()
	// 客户端产物从二进制内直接服务（gzip + ETag），磁盘上无需 web/dist
	mux.Handle("/assets/", eng.StaticHandler())
	if eng.Mode() == webfront.ModeSPA {
		// SPA：命中文件直出，未命中回 index.html（History fallback）。
		mux.Handle("/", eng)
	} else {
		// SSR / 静态：由业务侧决定每页的 Props。
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			_ = eng.Render(w, r, webfront.Page{
				URL: r.URL.Path,
				Props: map[string]any{
					"title": "webfront SSR Demo",
					"name":  "零 Node 世界",
					"path":  r.URL.Path,
				},
			})
		})
	}
	fmt.Println("   形态：" + desc)
	return mux
}
