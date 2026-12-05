# basic —— 四形态最小示例

同一份前端工程（`web/`），用 build tag + 构建产物切出四种运行形态：

| 形态 | 命令 | 体积 | 说明 |
| --- | --- | --- | --- |
| 预渲染静态（SSG） | `wf release` | 约 7 MB | 提供预生成的 HTML，无需 JS 引擎 |
| 纯客户端 SPA | `wf release -mode spa` | 约 7 MB | `index.html` + History fallback，无需 JS 引擎 |
| 动态 SSR | `wf release -- -tags dynamic` | 约 16 MB | 带 goja，每请求实时渲染 |
| 开发服务器 | `go run .` 或 `wf dev` | 约 11.4 MB | esbuild 转译源码，WebSocket 推送 HMR 更新 |

## 开发

第一次使用时，在仓库根安装前端依赖。

```bash
go run ./cmd/wf install ./_examples/basic
```

在示例目录启动服务。

```bash
cd _examples/basic && go run .
```

打开 <http://localhost:8080>，编辑 `web/src/main.tsx` 的标题并保存。示例通过 `import.meta.hot.accept` 更新标题，浏览器保留当前文档。

`main.go` 空导入 `dev/autodev`，它根据 Go 临时目录或缓存的路径布局识别 `go run`，然后以 `-tags dev` 启动 `dev.Handler`。`web/dist/.gitkeep` 为第一次编译提供 embed 占位，生成的前端文件可以全部缺席。`go run -tags dev .` 可直接进入开发模式，即使 `dist/` 整个目录都不存在。`WF_AUTODEV=0` 禁用自动接管。

如需在 `.go` 改动时也自动重启，在仓库根使用以下命令。

```bash
go run ./cmd/wf dev ./_examples/basic
```

## 发布

在仓库根构建预渲染版。产出的 `app.exe` 位于 `_examples/basic/`，可单独部署。

```bash
go run ./cmd/wf release ./_examples/basic -- -ldflags "-s -w" -o app.exe
```

`release` 按需安装依赖，构建新的前端产物并更新 `web/dist`，最后执行 `go build`。纯客户端版在示例路径之前加 `-mode spa`，动态 SSR 版在 `--` 之后加 `-tags dynamic`。`-o` 的相对路径以示例目录为准。

Go 在加载包时解析 `//go:embed all:web/dist`。如果手动执行 `go build`，请先运行 `wf build` 生成产物。自己的项目可以用 `go get -tool github.com/plunjoin/webfront/cmd/wf` 登记 CLI，再用 `go tool wf release`。

## 目录

```
_examples/basic/
├── main.go              http 入口 + dev.Handler 接线（无 build tag）
├── embed.go             //go:build !dev       —— //go:embed all:web/dist
├── embed_dev.go         //go:build dev        —— 空 embed.FS（dev 不要求 dist）
├── engine_static.go     //go:build !dynamic   —— 不 import jsruntime
├── engine_dynamic.go    //go:build dynamic    —— jsruntime.New(ssr.js, 4)
└── web/
    ├── package.json / package-lock.json       —— 依赖清单（lockfile 驱动安装）
    ├── routes.json                            —— 预渲染路由 + Props
    └── src/
        ├── entry-server.tsx                   —— 导出 render(url, props)
        ├── entry-server.vue.tsx               —— 同一约定的 Vue 版本
        ├── entry-client.tsx                   —— hydrateRoot + __WF_DATA__
        ├── App.tsx / App.vue                  —— 组件
        └── main.tsx                           —— 开发态入口
```

## 为什么目录叫 `_examples` 而不是 `examples`

Go 工具链会跳过 `_` / `.` 开头的目录，所以 `go build ./...`、`go vet ./...` 只覆盖库本身，
不会因为示例依赖 `web/dist`（构建产物）而报错。在目录内部 `go build .` 照常工作。
