# webfront

纯 Go 写的前端**编译器 + SSR 运行时**库。开发时热更新、构建时打包、生产时单二进制，**全链路零 Node、零 CGO**。

对标 Vite + Astro 的那一套，但跑在你的 Go 进程里：`import "github.com/plunjoin/webfront"`，把前端挂到已有的 `net/http` / Gin / Echo / Chi 路由上。

> **文档对应 v0.1.10（最新发布版）**：`-mode template`、`RenderTemplate*`、`SPAHandler()` 和自动 `Mode` 是 v0.1.2 新增；`@/` 与 `tsconfig` `paths` 别名、子目录 `package.json` 子路径解析是 v0.1.3 新增；v0.1.4 修复别名组件的 tsconfig JSX 设置，以及 `wf dev` 下 CommonJS 包的具名导入；v0.1.5 支持多工程共享 store、`dev.NewDevServer` 的挂载/外置选项与 `/@deps` CSS 子路径；v0.1.6 新增免 build tag 的 `dev.Handler`、独立 `dev/supervise` 与 `public/` 静态目录；v0.1.7 将 dev HMR 升级为协议 v2（模块图边界冒泡、批次/prune、说明符版本化），支持 Vue 组件级热替换、静态资源管线、`adapter` 扩展点与 `BuildProfile`；v0.1.8 新增 dev canonical URL 重定向、CSS `@import` 边界、开发态 SSR 热换、`RenderPage` / HTML 外壳 API，以及生产引擎的 `Page` 外壳字段与 `SetRenderer`；v0.1.9 新增 `wf release` 发布构建、`go run .` 自动开发模式与 release 暂存目录监听隔离；v0.1.10 新增 `wf.config.json` 多前端构建、`wf build` / `wf release` 配置模式、临时 `-overlay` 注入 embed 与 `webassets` 桥接、`wf sync`、共享别名根（`dev.WithAliasRoot` / `compiler.BuildProfile.AliasRoot`），以及 `go run .` 按 lockfile 自动安装依赖和示例 `PORT`。

```go
// 一行接入：Engine 就是 http.Handler
mux.Handle("/", engine)
```

| 特性 | 说明 |
| --- | --- |
| 零 Node.js | 编译 `.tsx` / `.vue`、打包、SSR、装依赖，全程没有 `node` 进程 |
| 零 CGO | `CGO_ENABLED=0` 可构建，Windows 上 `GOOS=linux go build` 直接出 Linux 二进制 |
| 单二进制 | 前端产物 `//go:embed` 进可执行文件，部署只需拷一个文件 |
| 可选引擎 | 不渲染动态页面就不链接 JS 引擎，二进制 7.0MB；要动态 SSR 才 +9.5MB |
| 框架无关 | 库本身不依赖任何 Web 框架（`go.mod` 只有 4 个直接依赖） |

## 文档

| 文档 | 内容 |
| --- | --- |
| [接入指南](docs/GUIDE.md) | 从零接进已有 Go 项目：SPA / 预渲染 / 动态 SSR / 模板引擎 / 混合部署 / Docker / 排错 |
| [API 契约](docs/API.md) | `ServeHTTP` / `Render` / `RenderHTML` 谁写响应、状态码、错误与缓存行为 |
| [架构设计](ARCHITECTURE.md) | 设计取舍与验证方法 |

> **只想把 React/Vue 当 Go 的模板引擎？** 不需要客户端入口 / hydration / `routes.json`：
> `go tool wf build -mode template` 只产 `ssr.js`，运行期 `eng.RenderTemplateTo(w, r, "Home", data)`
> 直接输出 HTML。见 [接入指南](docs/GUIDE.md) 开头。

---

## 四种形态，同一份代码

| 形态 | 构建 | 体积 | 适用 |
| --- | --- | --- | --- |
| **纯客户端 SPA** | `wf release -mode spa` | **约 7 MB** | 后台、工具型页面，路由和渲染都在浏览器 |
| **预渲染静态（SSG）** | `wf release` | **约 7 MB** | 内容站、文档、营销页，构建期出 HTML |
| **动态 SSR** | `wf release -- -tags dynamic` | **约 16 MB** | 需要按请求查库、按用户渲染的页面 |
| **开发服务器** | `go run .`（启用 `dev/autodev`）或 `wf dev` | 约 11.4 MB | 前端 HMR。`wf dev` 还会在 `.go` 改动时自动重启 |

> 四种形态共用同一个 `main.go`：静态 / SPA 走默认构建，动态 SSR 用 `-tags dynamic`，开发服务器用 `-tags dev`。静态与 SPA 的差别只在 `wf build` 的产物，`main.go` 按 `eng.Mode()` 自动分派。引擎有没有被链进二进制，由你 `import` 哪个包决定。
>
> **`Config.Mode` 可以省略**：有 `Renderer` 自动判为动态 SSR；`dist/pages/*.html` 存在自动判为预渲染；只有 `index.html` 自动判为 SPA。同一个 engine 想同时提供 SSR 和某个 SPA 子路径，把子路径挂到 `eng.SPAHandler()` 即可。

---

## 安装

```bash
go get github.com/plunjoin/webfront@v0.1.10

# 可选：把 CLI 固定成项目工具（推荐，版本随 go.mod 走，无需全局安装）
go get -tool github.com/plunjoin/webfront/cmd/wf

# 或者装成全局命令
go install github.com/plunjoin/webfront/cmd/wf@v0.1.10
```

在 Go 代码中引用：

```go
import "github.com/plunjoin/webfront"
```

要求 Go 1.27+（见 `go.mod`），无 C 工具链依赖，`CGO_ENABLED=0` 即可构建。

---

## 三步上手

### 1. 前端工程（标准 Vite 结构，只多一个约定）

```
web/
├── package.json          # 依赖清单，只用于生成 lockfile
├── package-lock.json     # wf install 读它
├── routes.json           # 可选：预渲染路由 + Props
└── src/
    ├── entry-server.tsx  # 约定：导出 render(url, props)
    ├── entry-client.tsx  # 浏览器端 hydration
    ├── App.tsx
    └── main.tsx          # 开发态入口
```

**唯一的约定**是 SSR 入口导出 `render(url, props)`：

```tsx
// web/src/entry-server.tsx
import React from 'react'
import { renderToString } from 'react-dom/server.browser'
import App from './App'

export function render(url: string, props: Record<string, any>) {
  const html = renderToString(<App {...props} />)
  const head = `<title>${props?.title || 'webfront'}</title>`
  return { html, head }
}
```

返回 Promise 也行（Vue 的 `renderToString` 就是异步的），库内部统一收口：

```tsx
// web/src/entry-server.vue.tsx
import { createSSRApp } from 'vue'
import { renderToString } from '@vue/server-renderer'
import App from './App.vue'

export async function render(url: string, props: Record<string, any>) {
  const app = createSSRApp(App, props)
  return { html: await renderToString(app), head: '<title>Vue</title>' }
}
```

客户端入口读 `__WF_DATA__` 做真 hydration（不是 `innerHTML` 覆盖）：

```tsx
// web/src/entry-client.tsx
import { hydrateRoot } from 'react-dom/client'
import App from './App'

const el = document.getElementById('__WF_DATA__')
const props = el ? JSON.parse(el.textContent || '{}') : {}
hydrateRoot(document.getElementById('root')!, <App {...props} />)
```

### 2. 构建前端产物（纯 Go，零 Node）

```bash
# 在含 web/ 的目录执行；依赖目录自动探测（wf_modules → node_modules）
go run ./cmd/wf install

# 打包 SSR + 客户端；web/routes.json 存在时自动预渲染
go run ./cmd/wf build
```

> 不是项目根目录时把路径当参数传：`go run ./cmd/wf build ./_examples/basic`。
> 所有参数都有默认值，`-modules` / `-prerender` 只在需要覆盖自动探测时才写。

> 上面是**在本仓库里**的写法。第三方项目把 `go run ./cmd/wf` 换成 `go tool wf`
> （先用 `go get -tool github.com/plunjoin/webfront/cmd/wf` 登记一次），见 [CLI](#cli) 一节。

产物：

```
web/dist/
├── ssr.js                        # IIFE，挂 globalThis.__WF_APP__ = { render }
├── assets/client.js              # 入口（几百字节）
├── assets/chunks/chunk-*.js      # React/Vue 等 vendor，content hash
├── pages/index.html              # 预渲染页面（存在 web/routes.json 时自动生成）
└── index.html                    # SPA 回退
```

### 3. 服务端

**静态形态**（不链接 JS 引擎）：

```go
//go:embed all:web/dist
var distFS embed.FS

func main() {
    eng, err := webfront.New(webfront.Config{
        EmbedFS: distFS, // dist 里有 pages/ → 自动判为预渲染
        DistDir: "web/dist",
    })
    if err != nil { panic(err) }

    mux := http.NewServeMux()
    mux.Handle("/assets/", eng.StaticHandler()) // gzip + ETag + 304
    mux.Handle("/", eng)                        // / 与 /about 取 dist/pages/*.html
    http.ListenAndServe(":8080", mux)
}
```

**动态 SSR 形态**（带 goja，按请求渲染）：

```go
//go:embed all:web/dist
var distFS embed.FS

func main() {
    ssr, _ := distFS.ReadFile("web/dist/ssr.js")
    pool, err := jsruntime.New(ssr, 4) // 4 台 VM，每台一次服务一个请求
    if err != nil { panic(err) }

    eng, err := webfront.New(webfront.Config{
        Renderer: pool, // ← 唯一区别：有 Renderer 就自动是动态 SSR
        EmbedFS:  distFS,
        DistDir:  "web/dist",
    })
    if err != nil { panic(err) }
    defer eng.Close()

    mux := http.NewServeMux()
    mux.Handle("/assets/", eng.StaticHandler())
    mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
        _ = eng.Render(w, r, webfront.Page{
            URL:   r.URL.Path,
            Props: map[string]any{"title": "首页", "user": currentUser(r)},
            Head:  webfront.Head{Title: "首页 - 我的站点", Description: "..."},
        })
    })
    http.ListenAndServe(":8080", mux)
}
```

> **`Renderer` 为 nil = 不链接 JS 引擎**，二进制里没有 goja。这是 6.89MB ↔ 15.62MB 的唯一开关；至于这份无引擎产物是预渲染还是纯 SPA，由 `dist` 里有没有 `pages/*.html` 自动决定。
>
> **最常用的三种配置**：
>
> | 想要 | 只需要写 |
> | --- | --- |
> | 动态 SSR | `Config{EmbedFS: distFS, DistDir: "web/dist", Renderer: pool}` |
> | 预渲染 / 纯 SPA | `Config{EmbedFS: distFS, DistDir: "web/dist"}`（有 `pages/` 是静态，只有 `index.html` 是 SPA） |
> | React/Vue 当模板引擎 | `Config{Renderer: pool}`（不需要 `EmbedFS`） |
>
> 需要钉死行为时再写 `Mode: webfront.ModeSSR` / `ModeSPA`；显式值永远优先于自动识别。

---

## 核心 API

### `webfront.Config`

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `RootDir` | `"./web"` | 前端工程目录（仅 `compiler.New` 用它构建 SSR，运行期不需要） |
| `BasePath` | `"/"` | 挂载前缀；设 `/site` 后页面查找、静态资源、脚本注入都会先剥/补前缀 |
| `Mode` | 自动 | 可省略。零值按产物识别：有 `Renderer` → `ModeSSR`；有 `pages/*.html` → `ModeSSR`（静态）；只有 `index.html` → `ModeSPA`。显式 `ModeSSR` / `ModeSPA` 可钉死行为（`ModeIslands` 仍退化为 SSR） |
| `Dev` | `false` | 开发态标记 |
| `EmbedFS` | `nil` | `//go:embed` 进来的产物 |
| `DistDir` | `"dist"` | 产物在 `EmbedFS` 里的子路径，**相对 EmbedFS 根**（如 `"web/dist"`） |
| `ServerEntry` | 自动探测 | `src/entry-server.{tsx,ts,jsx,js}`，以及 Vue 约定的 `entry-server.vue.*`（仅 `compiler.New` 构建 SSR 用） |
| `ModulesDir` | `"node_modules"` | 依赖目录名，可用 `"wf_modules"` |
| `Renderer` | `nil` | 有它 = 动态 SSR；为 `nil` = 不链接 JS 引擎，再按 `pages/` / `index.html` 自动区分静态与 SPA |
| `ClientScript` | `"<BasePath>/assets/client.js"` | 注入页面的脚本路径（有 `EmbedFS` 且存在 `assets/client.js` 时才默认注入）；以 `/` 开头时自动补 `BasePath`；设为 `"-"` 关闭 |

> 引擎池大小不在 `Config` 里：只有真正创建 VM 池的那一层才需要它 —— `compiler.New(cfg, vmPoolSize)`（自编译入口）或 `jsruntime.New(bundle, poolSize)`（生产入口，见上例）。

### `webfront.Engine`

| 方法 | 写响应？ | 行为 |
| --- | --- | --- |
| `ServeHTTP(w, r)` | 是 | 实现 `http.Handler`。有效模式为 SPA：命中嵌入文件直出，未命中回 `index.html`；SSR/静态：用默认 Props 调 `Render` |
| `SPAHandler() http.Handler` | 是 | 只做 SPA 文件服务 + `index.html` fallback，与 `Mode`/`Renderer` 无关。用于同一 engine 的 SPA 子路径 |
| `Mode() Mode` | 否 | `New` 解析后的有效模式（自动识别结果可见） |
| `Render(w, r, Page) error` | 是 | 动态：成功 200，失败自己写 500 并返回 err；静态：取 `pages/*.html`，未命中写 404 且**返回 nil** |
| `RenderHTML(url, Page) (string, error)` | 否 | 只返回完整 HTML；要求有 Renderer；**不剥 BasePath** |
| `RenderTemplate(name, data) (string, error)` | 否 | 把 `name` 当模板名；`data` 可为 struct / map / nil，自动 JSON 序列化 |
| `RenderTemplateTo(w, r, name, data) error` | 是 | 模板引擎版 `Render`：失败自己写 500，成功写 200 + HTML |
| `StaticHandler() http.Handler` | 是 | 服务 `EmbedFS` 产物（gzip 预压缩 + sha1 ETag + 304） |
| `Static() bool` | 否 | 是否没有 JS 渲染器（`Renderer == nil`）；自动 SPA 也可能为 true，判形态请用 `Mode()` |
| `Close() error` | 否 | 释放渲染器 |

> 精确语义（状态码、缓存头、错误响应、BasePath 规则）见 [API 契约](docs/API.md)。

### 接入时最容易踩的坑

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| SPA 首页正常，刷新 `/users` 404 | 用 `Render` 做 fallback | SPA 用 `ServeHTTP`（`mux.Handle("/", eng)`）或子路径用 `SPAHandler()` |
| SSR 正常，`/app/*` 却 404 | SPA 子路径没挂 handler | `mux.Handle("/app/", eng.SPAHandler())` |
| `Render` 返回 err 后自己写的 fallback 没生效 | `Render` 已经写了 500 | 自定义错误页改用 `RenderHTML` |
| `routes.json` 有内容，`dist/pages/` 却为空 | 字段写成了 `"url"` | 改成 `"path"` |
| `go build` 报 `pattern all:web/dist: no matching files found` | `dist` 为空 | 提交 `web/dist/.gitkeep`，用 `//go:embed all:...` |
| 子路径部署后 JS/CSS 404 | `-base` 与 `BasePath` 不一致 | 两边用同一个前缀 |
| `go run .../cmd/wf` 报 `missing go.sum entry` | 只 `go get` 了库 | `go get -tool .../cmd/wf` |

完整排错表见 [接入指南](docs/GUIDE.md)。

### `webfront.Renderer`（引擎抽象）

```go
type Renderer interface {
    RenderHTML(url string, propsJSON []byte) (html, head string, err error)
    Close() error
}
```

默认实现是 `jsruntime.New(ssrBundle, poolSize)`。内部预编译字节码 Program 并提供 5s 超时中断与坏 VM 自愈机制。想换引擎（比如接一个完整 ES2023 的实现），只需实现这两个方法，上层代码一行不用改。

### `Page` / `Head`（SEO 与元信息）

```go
type Page struct {
    URL       string         // 当前路由
    Props     map[string]any // 序列化进引擎全局 + __WF_DATA__
    Head      Head           // SEO 元信息（Title / Description）
    Component string         // （预留）组件名
}

type Head struct {
    Title       string
    Description string
}
```

- `Props` 走 `encoding/json`，`< > &` 会被转义成 `\u003c` 等，防 `</script>` 注入。
- `assemble` 拼装时会自动检查：若前端 SSR 入口未返回 `<title>` 或 `description` meta，会自动注入 `Page.Head` 的值；若 `EmbedFS` 中包含 `assets/client.css`，也会自动注入 `<link rel="stylesheet">`。

### 自编译入口：`compiler.New`

```go
eng, err := compiler.New(webfront.Config{RootDir: "./web"}, 4)
```

启动时现场构建 SSR bundle 并起引擎，适合"单机自编译"的工具型程序。生产部署不建议用它——那会把 esbuild（+4.35MB）一起链进二进制，正确做法是构建期用 `wf build` 出 `ssr.js`，运行期 `//go:embed` 进来。

---

## 框架接入

`Engine` 就是 `http.Handler`，用各框架自带的桥接即可——**库不提供也不依赖任何框架适配器**。

```go
// net/http
mux.Handle("/assets/", eng.StaticHandler())
mux.Handle("/", eng)

// 混合：SSR 为默认，/app/ 子路径走纯客户端 SPA（同一个 engine、同一份产物）
mux.Handle("/app/", eng.SPAHandler())

// Gin —— 两行接入即可；挂子路径时加一层 r := r.Group("/site") 再剥前缀，或用 Config.BasePath
r.GET("/assets/*filepath", gin.WrapH(eng.StaticHandler()))
r.GET("/app/*filepath", gin.WrapH(eng.SPAHandler()))
r.NoRoute(gin.WrapH(eng))

// Echo
e.GET("/*", echo.WrapHandler(eng))

// Chi
r.Handle("/assets/*", eng.StaticHandler())
r.Handle("/*", eng)
```

> **NoRoute 的状态码坑（库已内置处理）**：Gin 的 `NoRoute` 在调用处理器**之前**就把响应状态预设成 404（`gin.serveError`）。引擎在渲染成功、写 body 之前会显式 `WriteHeader(200)` 把它覆盖回来——`r.NoRoute(gin.WrapH(eng))` 返回的命中页面就是 200，未命中（静态模式查不到预渲染页）仍是 404。自己包一层 NoRoute 处理器时保持这个语义即可。

> 为什么不自带 `WrapGin`？那 4 行代码会让 `go.mod` 硬依赖 Gin，连带 30 多个间接依赖进入每个使用者的模块图——哪怕他用的是 Echo。

---

## CLI

> **`wf` 是构建期工具，不是运行时依赖。** 它不进你的服务二进制，也不在你的构建图里；
> 存在的唯一理由是把 `install → build → prerender` 这套一次性工序收成几条命令，
> 免得每个项目重写一遍。不用它也完全可以——每个子命令都有等价的库 API（见下）。

它和库在同一个模块里，所以不需要单独下载；但 Go 不会像 npm 的 `node_modules/.bin`
那样替你把命令放进 PATH，初次使用要选一种获取方式：

| 方式 | 之后怎么调用 | 适用 |
| --- | --- | --- |
| `go get -tool github.com/plunjoin/webfront/cmd/wf` | `go tool wf build` | **推荐**：版本固定在 `go.mod`，不碰 PATH（Go 1.24+） |
| `go install github.com/plunjoin/webfront/cmd/wf@v0.1.10` | `wf build` | 想要全局命令（`GOBIN` 需在 PATH） |
| `go run github.com/plunjoin/webfront/cmd/wf@v0.1.10` | 直接跑 | 一次性使用，不登记任何东西 |

> 只 `go get github.com/plunjoin/webfront` 是不够的：Go 只把**被 import 的包**的依赖记进
> `go.sum`，而 CLI 依赖的 esbuild / goja 你并没有 import，裸 `go run .../cmd/wf` 会报
> `missing go.sum entry`。上表第一种方式会顺带登记这些依赖。

```bash
wf install [rootDir]
wf build   [rootDir]        # 可选：-modules -split -prerender -base -out -mode（ssr|spa|template） -no-public
wf dev     [appDir]         # 可选：-tags -run -watch -ldflags
wf release [flags] [appDir] [-- go build 参数...]
wf sync    [rootDir]        # 只按 wf.config.json 创建 embed 占位，不构建
```

`wf release` 适用于应用目录下只有一个 `web/` 的布局。它按需安装依赖，在前端构建成功后替换 `web/dist`，再运行 `go build`。前端参数放在应用目录之前，`-tags`、`-ldflags`、`-o` 等 Go 参数放在 `--` 之后。默认布局不要传 `-out`；只有应用自己嵌入自定义目录时才用它，`release` 不会同步 `web/dist`。裸 `go build` 只会嵌入已经存在的产物，因为 Go 在加载包时就会解析 `//go:embed`，且没有自动执行前端命令的构建钩子。

项目根有 `wf.config.json` 时，`wf build` / `wf release` 按配置构建多个前端；配置里声明 `embed` 的 frontend 会由 `wf release` 在 `go build` 上追加临时 `-overlay`，把 `//go:embed` 声明注入应用侧 `webassets` 包，源码树里不留 `embed.go` 或 `embed_generated.go`。`wf sync` 只创建这些 embed 路径的占位目录和 `.gitkeep`，不构建前端。配置示例和多前端布局见 [部署指南](docs/GUIDE.md#72-wfconfigjson一个配置管好多个前端)。

**日常不用传任何参数**，两个自动探测：

| 探测 | 规则 |
| --- | --- |
| 依赖目录（`-modules auto`） | 优先用已有 `.store/manifest.json` 的 `wf_modules` / `node_modules`；其次用已存在的目录；都没有才落到 `wf_modules` |
| 预渲染（`-prerender auto`） | 存在 `<webDir>/routes.json` 就启用；`-prerender -` 可关闭 |

### 参数

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `rootDir` | `.` | 包含 `web/` 的目录；直接指向 `web/` 也行 |
| `-modules` | `auto` | 依赖目录名；显式指定后不探测。非 `node_modules` 时自动作为 esbuild 的 `NodePaths` |
| `-split` | `true` | 客户端做代码分割（ESM + vendor chunk）；`-split=false` 退回单文件 IIFE，入口 import 的 CSS 与静态资源仍会一起落盘 |
| `-prerender` | `auto` | 存在 `<web>/routes.json` 就额外产出 `dist/pages/*.html`（运行期可零 JS 引擎）；传 `-` 关闭 |
| `-base` | `/` | 部署前缀（如 `/site` 或 `/admin`）；资源路径与外壳 HTML 会自动带上 |
| `-out` | `<webDir>/dist` | 产物输出目录（支持多前端子工程输出到独立子目录） |
| `-mode` | `ssr` | 构建模式：`ssr`（默认全功能输出）、`spa`（纯客户端 SPA，跳过 SSR）或 `template`（只产 `ssr.js`，给 goja 当模板引擎用） |
| `-no-public` | `false` | 不把 `<web>/public/**` 复制进产物目录。默认在构建最后复制，同名文件以 public 为准；`dev.DevServer` 开发态还会直接托管 `<root>/public`（`dev.WithPublicDir` 可改/关） |
| `-tags` | `dev` | `wf dev`：`go build -tags`；置空则不带 tag |
| `-run` | `dev` | `wf dev`：传给应用的参数（即 `go run -tags dev . dev` 里的那个 `dev`），置空则不带参数 |
| `-watch` | `go.mod` 所在目录 | `wf dev`：监听根目录；默认整个模块，改子包也会重启 |
| `-ldflags` | — | `wf dev`：透传给 `go build` |

### 不想用 CLI？

`wf` 只是把下面这些调用串起来，直接写 Go 一样能做：

| 子命令 | 等价的库 API |
| --- | --- |
| `wf install` | `compiler.InstallStore` |
| `wf build` / `wf release`（配置模式） | 无对应库 API：读取 `wf.config.json`，按需生成临时 `-overlay`，不写源码树 |
| `wf build`（SSR） | `compiler.BuildSSRWith` |
| `wf build`（客户端） | `compiler.BuildClientSplit` / `BuildClientFiles`（或 `*WithOptions` 变体） |
| `wf build -prerender` | `compiler.ReadRoutes` + `PrerenderWithBase` |
| `wf dev` | `supervise.Run`（或自己起 `dev.NewDevServer`，仅 `-tags dev` 构建） |

### 嵌入自己的工具入口（可选）

如果不想用 `tool` 指令、也不想动 PATH，可以在自己的 `tools/` 里放一个 3 行入口
（CI 里 `go run ./tools/wf` 即可）。CLI 逻辑是可导入的，`cmd/wf` 本身只剩这几行：

```go
// tools/wf/main.go
package main

import (
	"os"

	"github.com/plunjoin/webfront/cli"
)

func main() { os.Exit(cli.Run(os.Args[1:])) }
```

`cli.Run` 不调用 `os.Exit`，只返回退出码，嵌进别人进程里也安全（参数写错返回 2，
不会把宿主带走）。

> `cli` 包不在 v0.1.1 及更早版本里；使用这些版本时直接用 `go tool wf` 即可
> （`cmd/wf` 在 v0.1.1 里已经能工作）。

> **构建期依赖不会进线上二进制**：`tool` 指令和 `tools/wf` 都只是构建期依赖。
> 你的服务 `main` 不 import CLI，`go list -deps .` 里就看不到 esbuild / goja / fsnotify。

`routes.json`：

```json
[
  { "path": "/", "props": { "title": "首页", "name": "世界" } },
  { "path": "/about", "props": { "title": "关于" } }
]
```

`wf install` 是 lockfile 驱动的纯 Go 安装器：读 `package-lock.json` 的 `resolved` + `integrity`，以 **16 并发**池极速下载 `.tgz`、校验 `sha512`、解压到版本化 store：

```
web/wf_modules/.store/react@18.3.1/
web/wf_modules/.store/@vue+runtime-dom@3.5.13/
web/wf_modules/.store/manifests/<project-key>.json   # 每个工程自己的 root 依赖表
web/wf_modules/.store/manifest.json                  # 所有工程合并版（兼容旧读取方）
```

多个前端工程可以共用同一个 `wf_modules`（如 `portal/` 与 `admin/` 都指向 `../wf_modules`）：
每个工程读自己的 `manifests/<project-key>.json`，先后 `wf install` 不会互相覆盖；
构建与 dev 会优先读这份，找不到时才回退合并版 `manifest.json`。

**不做版本解析**——`npm install` 生成 lockfile 那一步仍交给 npm/pnpm（实测纯 Go 从零解析会把 `scheduler ^0.23.2` 错解成 `0.28.0-canary`）。`wf install` 只负责"精确拉取 + 校验 + 解压"，替代 `npm install` 的下载角色。

### `wf dev`：Go 侧也能热更

```bash
cd _examples/basic
wf dev            # 前端 HMR 同 go run -tags dev .；额外负责改 .go 自动重启
```

Go 进程里的机器码换不掉，所以这里不是"热替换"，而是**重编译 + 换进程**——但把换的过程做得没有存在感：

- **先编译，编译通过才动旧进程**。写错一个分号时页面还活着、继续用上一版代码，编译器报错直接打在终端；改好自动重启。
- **浏览器自动恢复**。进程重启时 WebSocket 断开，客户端不立刻 `reload()`（那会撞上"无法连接"的错误页），而是盖上"后端重启中"的覆盖层，轮询 `/__wf_ping`，等服务回来再整页重载。
- **前端不重启**。`web/src` 下的 tsx / vue / css 仍由应用内 `dev.Handler` 挂载的 DevServer 走进程内 HMR，改样式、改组件不会触发 Go 重编译。
- **崩了也能自己起来**。子进程 panic 退出后监听不中断，改完代码自动拉起。
- 监听范围是整个模块（`go.mod` 所在目录，含子包），跳过 `node_modules` / `wf_modules` / `dist` / `vendor` / `.git`，也跳过 `*_test.go` 和编辑器临时文件。

> **报错怎么呈现**：编译错误永远是 `error` 返回值，不是 panic —— 一次语法错误不会把 dev server 带走。开发态一律摆到**前台**（Vite 同款错误覆盖层：标题 + `文件:行:列` + 带行号/插入符的代码框 + Esc/点击关闭 + 重新加载按钮），构建态由 esbuild 打印带 code frame 的错误并以非 0 退出。
>
> 覆盖层覆盖四类错误，不用开 DevTools 猜：
> - **前端编译失败**（tsx/vue/css）—— 回读 500 响应体拿原文；嵌套依赖坏了也能定位到真正出错的文件（浏览器只会说一句 `Failed to fetch dynamically imported module`，服务端用 `/__wf_error` 补上）；
> - **浏览器运行期异常** —— `window.onerror` 与 `unhandledrejection` 都接，带 JS 栈；
> - **Go 进程重启** —— 琥珀色"后端重启中"，服务回来自动刷新；
> - **SSR / goja 渲染失败** —— 调用方普遍写 `_ = eng.Render(...)`，所以引擎自己把响应写成错误页（`Config.Dev` 或 `WF_DEV=1` 时），生产态只回干净的 500，不泄露内部栈。

代价是重启窗口内（通常 2–3s）的请求会失败——这是进程级重启绕不开的；需要零中断就得自己做多进程热切，不在本项目的取舍范围内。

### 应用内挂载：`dev.Handler` 与选项

`wf dev` 只是推荐入口；应用里统一用 `dev.Handler` 接线，**没有 build tag、也不再需要
`dev_mode.go` + `dev_stub.go` 两个文件**：

```go
// 普通构建：返回 fallback()；-tags dev：在该 root 上启动 DevServer，fallback 不执行。
mux.Handle("/admin/", dev.Handler("web/admin", adminHandler, dev.WithBasePath("/admin")))
mux.Handle("/", dev.Handler("web/portal", func() http.Handler { return portalHandler(db) }))
```

`fallback` 必须是构造器（`func() http.Handler`），里面再 `newEngine()`；dev 构建不会
执行它，所以不要求 `dist` 已构建。`-tags dev` 仍会编译 fallback 所在的包，若它用
`//go:embed all:dist`，按 [GUIDE §6.1](docs/GUIDE.md) 拆成 `!dev` 声明 + dev 空 FS 桩。

需要自己管理 DevServer 时，`NewDevServer` 在 `-tags dev` 构建里仍然可用，选项一致：

```go
ds, err := dev.NewDevServer("./web",
    dev.WithBasePath("/admin"),                    // 整体挂在 /admin 下
    dev.WithModulesDir("../../wf_modules"),        // 共享 store（默认自动向上找 wf_modules）
    dev.WithExternal("react", "react-dom"),        // /@deps 外置（默认所有 root 依赖）
    dev.WithDefine(map[string]string{              // 追加 esbuild define
        "__APP_VERSION__": `"1.2.3"`,
    }),
)
if err != nil { log.Fatal(err) }
mux.Handle("/admin/", ds.Handler())   // import map / HMR / 广播都会带 /admin 前缀
```

选项对 `dev.Handler` 与 `dev.NewDevServer` 都适用（生产构建里 `dev.Handler` 会忽略它们）：

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `WithBasePath(p)` | 无前缀 | 壳 HTML、import map、HMR WebSocket 与广播 path 全部带上 `p`；`mux.Handle(p+"/", h)` 即可 |
| `WithModulesDir(dir)` | 自动探测 | 依次看 `<root>/wf_modules`、`<root>/node_modules`，再逐级向上找共享 `wf_modules`；可传相对/绝对路径 |
| `WithExternal(specs...)` | 所有 root 依赖 | 打包 `/@deps/<pkg>.js` 时把别的 root 依赖留成裸导入，由 import map 复用同一份模块（react-dom 不再内联 react）；传空参数关闭 |
| `WithDefine(map)` | `NODE_ENV=development`（Vue 项目自动补 `__VUE_*__`） | 合并进 esbuild 的 define，自定义项优先 |
| `WithPublicDir(dir)` | `<root>/public` | 未命中内部路由的请求回退到该目录；目录请求回其 `index.html`，找不到才回 SPA 外壳。传空串关闭；根路径永远给 HMR 外壳 |
| `WithAdapters(adapters...)` | Vue（`adapter/vue` 内置） | 追加框架适配器：扩展名监听、self-accept、HMR kind 与 `connected` 能力表由注册表统一驱动；同扩展名后注册者胜出 |
| `WithSSR(entry, factory)` | 关闭 | 开发态 SSR：按 `entry`（项目相对路径）后台重编译 SSR bundle，成功后原子替换渲染器；`factory` 通常传 `devssr.Factory(2)`（见下） |
| `WithHTMLShell(fn)` | 默认外壳 | 用 `ShellFunc` 定制开发页骨架（`lang` / body class / title / meta / 自定义脚本占位） |
| `WithHTMLShellFile(path)` | 无 | 直接复用磁盘上的 HTML 骨架（相对 root 或绝对路径）；`dist/index.html` 里的生产 `client.js` / `client.css` 标签会自动剥离 |

`/@deps` 还支持 CSS 子路径：`import "nprogress/nprogress.css"` 会返回一个
"导入即注入 `<style>`" 的 ESM 模块，不需要调用方自己处理样式文件。外置的 CJS 依赖
（如 react-dom 内部 `require("react")`）会被改写成静态 `import`，不会留下浏览器
跑不了的动态 `require`。

**HMR 行为（协议 v2）**：WebSocket 连上先收到 `connected`（协议号、buildId、能力表），
之后一次保存只发一条 `batch`（`seq` 单调递增，可带 `updates` 与 `prunes`）。服务端沿模块图
把变化冒泡到最近的 self-accept 边界（Vue 组件 / CSS / 手写的 `import.meta.hot.accept`）；
边界与脏链上的本地依赖重新执行时自动带 `?t=<seq>`，浏览器不会命中旧 ESM 缓存。
Vue 边界分两种模式：自己的模板/样式改动走 `rerender` 保留 setup 状态；依赖冒泡或删除
引起的更新带 `mode:"reload"`，实例重建、setup 重新执行，确保用上新依赖。找不到边界
（入口、孤儿、环）或收到未知消息时整页刷新；同一窗口内的删除+新建（编辑器原子保存）
不会误 prune，首次编译失败的模块修好后也会自动整页恢复。实现细节见
[ARCHITECTURE.md](ARCHITECTURE.md) §7.2。

**URL 规范化**：浏览器不做扩展名解析，`./router` / `./lib/i18n` 之类的请求会原样到达
dev server。命中真实文件后返回 **302** 到 canonical URL（`/src/router` →
`/src/router.ts`，`/src/lib/i18n` → `/src/lib/i18n/index.ts`，文件后的多余尾斜杠也会去掉），
query 原样保留，挂了 `WithBasePath` 时目标同样带前缀。这样模块内部的相对 import、
CSS `url()` 与 HMR 的 owner URL 都以真实文件为 base；不规范 URL 不会进模块图。
`ServeMux` 自己产生的补斜杠 / clean-path 重定向也会由挂载层补上前缀。

**CSS `@import` 与 `url()`**：dev 下 `.css` 由 esbuild 解析后包成 ESM。顶层 `@import`
会变成 JS 模块 import，每个 CSS 文件因此是独立的 HMR 边界；带 media / supports 条件的
`@import` 保留为 CSS 原文，不参与模块图。相对 `url()` 改写成 `/@wf/asset/...`，图片、
字体改动同样能触发 HMR，而不会因为 CSS 从 `/src/` 移到内联 `<style>` 后解析到错误目录。

### 开发态 SSR 与 HTML 外壳

开发态可以和服务端一样跑 SSR，只是 bundle 的换法不同：模块能按 HMR 替换，整份 SSR
bundle 不能，所以 DevServer 在后台重编译 → 建新渲染池 → 原子替换。在途渲染持读锁，
换池等它们结束后才关闭旧池，不会把正在执行的 goja VM 回收掉。

```go
import (
    "github.com/plunjoin/webfront/dev"
    devssr "github.com/plunjoin/webfront/dev/ssr"
)

// 只有 -tags dev 构建会链接 jsruntime；生产构建里 Factory 返回 nil。
ds, err := dev.NewDevServer("web/portal",
    dev.WithSSR("src/entry-server.vue.ts", devssr.Factory(2)),
    dev.WithHTMLShell(func(data dev.ShellData) ([]byte, error) {
        // 自定义骨架：marker 会被原位替换，没有 marker 时自动注入 </head> / </body> 前。
        return renderShell(data) // 可用 data.SSR / data.HTML / data.SSRHead / data.Title ...
    }),
)
if err != nil { log.Fatal(err) }
defer ds.Close()

// 模块 / HMR / 资源请求由 DevServer 自己处理；页面请求才交给 RenderPage。
assets := ds.Handler()
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
    if devAssetPath(r.URL.Path) { // /src/、/@fs/、/@deps/、/@wf/、/__wf_
        assets.ServeHTTP(w, r)
        return
    }
    ds.RenderPage(w, r, dev.Page{
        URL:       r.URL.Path,
        Title:     pageTitle(r.URL.Path),
        Props:     pageProps(r),              // SSR 页面 → __WF_DATA__
        Bootstrap: shellBootstrap(r),         // SPA 页面 → __WF_BOOTSTRAP__
        SSR:       r.URL.Path == "/",
        BodyAttrs: `class="plaza-body"`,
        HTMLAttrs: `lang="zh-CN"`,
    })
})
```

- 不要把**所有**请求都交给 `RenderPage`：`/src`、`/@wf`、`/__wf_hmr` 必须先走
  `ds.Handler()`，否则页面渲染会截走模块与 HMR。项目里通常把这段判断放在 setup
  门禁之前，完整接线见 [GUIDE §6.4](docs/GUIDE.md)。
- 多个前端各建一个 DevServer；admin 这类子路径前端传 `WithBasePath("/admin")`，
  内部路由前缀判断也要先剥掉挂载前缀。
- `WithSSR` 的 `entry` 是项目相对路径；`entry` 与 `factory` 必须同时给出，否则
  `NewDevServer` 直接报错——静默退化成 SPA 会让“SSR 没生效”很难发现。
- 首次编译是同步的（启动后第一次请求就能 SSR）；之后每次源码变更异步重编译，成功后
  新请求立即用新 bundle。编译失败保留上一版渲染器，同时向浏览器广播 `error`；恢复后
  广播 `full-reload`，页面重新走服务端渲染。`ds.SSRStatus()` 可读 `RendererReady` /
  `Builds` / `Failed` / `LastError`。
- `Page.SSR=true` 但构建失败（renderer 为 nil）时退回 SPA 外壳，不 500；显式标记 SSR
  却没配置 `WithSSR` 才返回 500。SSR 执行错误会返回 500，并记进 `/__wf_error`。
- 数据语义与生产引擎一致：SSR 页面写 `__WF_DATA__`（hydration 用），SPA 页面只写
  `__WF_BOOTSTRAP__`；两者都做 `<` / `>` / `&` 转义，`</script>` 无法提前闭合。
- 开发 SSR 同样使用 Vue 特性开关 define，和浏览器 dev 模块保持一致；`dev/ssr.Factory`
  会让 dev 构建额外链接 goja（约 +9.5MB），不用 SSR 的工程不受影响。

`WithHTMLShellFile("dist/index.html")` 可直接复用生产骨架：开发服务器剥掉
`client.js` / `client.css` 标签，再注入 import map、overlay、boot 与 SSR 结果。
自定义 `ShellFunc` 拿到 title / description / attrs / HeadHTML，由它自己决定放在哪里；
模板与默认外壳则由服务端自动补 `<html lang>`、`<body class>`、title 与 description。

---

## 构建标签

| 构建 | 命令 | 链接了什么 |
| --- | --- | --- |
| 静态 | `go build .` | 只有核心包（stdlib）；`dev` 只编译 `Handler` 与选项 |
| 动态 | `go build -tags dynamic .` | + `jsruntime`（goja，+9.5MB） |
| 开发 | `wf dev`（或 `go run -tags dev .`） | + `dev` 的 `//go:build dev` 文件（esbuild + fsnotify + websocket，+4.5MB） |

`dev.Handler` 在普通构建里原样返回 fallback，所以接线代码可以只有一份；esbuild / fsnotify /
websocket 不会因为 import `dev` 就进生产二进制。`go build ./...` 不会碰示例目录
（`_examples` 前缀被 Go 工具链跳过），所以库本身永远能干净编译。

用了 `dev.WithSSR` + `devssr.Factory` 的 dev 构建还会链接 `jsruntime`（goja，约 +9.5MB）；
没有调用 Factory 的模块不会被链接。`dev/ssr` 在普通构建里返回 nil，生产二进制仍为零引擎。

---

## 客户端产物

```
assets/client.js              816 B      ← 业务代码，改它不影响 vendor 缓存
assets/chunks/chunk-XXXX.js  141,787 B   ← React/ReactDOM，content hash
assets/client.css             按 entry 实际 import 的样式而定（如 Tailwind 产物）
```

客户端入口 `import './xxx.css'` 时，esbuild 会把样式一并产出为 `assets/<入口名>.css`（`wf build` 原样落盘）。在服务端渲染或预渲染时，`webfront.Engine` 会自动检测并把 `assets/client.css` 注入到 HTML `<head>` 中，无需开发者在 `entry-server` 里手动拼写 `<link>` 标签。

minify + gzip 两道下来：原始 258KB → 139KB → **45KB**（−82%），二次访问 ETag 命中 **304，0 字节**。

代码分割是 Vite 式的：入口 + vendor chunk 分离，改业务代码时 vendor 的 hash 不变，老用户只重下几百字节的入口。（esbuild 没有 `manualChunks`，这里用"虚拟 vendor 入口 + 两遍构建"复刻。）

---

## Vue 3 支持

`.vue` 单文件组件通过 esbuild 插件在构建期全自动编译：
- **零 Node 纯 Go 编译**：通过预编译的 `*goja.Program` 字节码与常驻 VM 池调用 `@vue/compiler-sfc`，单文件编译仅需数毫秒；
- **`<script setup lang="ts">`**：SFC 编译产物仍带类型语法，插件会自动切到 esbuild 的 TS Loader 再转译一遍；`defineProps<ImportedType>()` 也能通过内建 fs 垫片解析导入的类型文件；
- **`<style>` 与 Scoped 样式**：自动调用 `compileStyle` 提取样式，支持 `scoped` 作用域哈希（`data-v-xxxx`）；
- **`<style lang="scss|sass|less">`**：同样零 Node——预处理器本体（dart-sass / less 核心）从项目自己的依赖目录解析，esbuild 打成 IIFE 后在 goja 里跑，`@use` / `@import` 的文件读取由 Go 注入的回调完成，相对路径、`_partial`、`node_modules` 回退都能解析；
- **动态 SSR 防闪烁（FOUC）**：服务端渲染时将组件样式汇集注入 HTML `<head>`，首屏即带有完整样式；
- **开发态（Dev）组件级 HMR**：Vue 组件自己 accept——只改模板/样式时原地替换 render，setup 状态保留；改脚本或依赖冒泡时重建组件实例，确保 setup 重新执行。根组件的脚本改动由 Vue 退化为整页刷新，模板/样式改动仍原地更新。CSS 通过 `data-wf-id` 原位覆盖，杜绝标签堆积。

```tsx
// web/src/entry-server.vue.tsx
import { createSSRApp } from 'vue'
import { renderToString } from '@vue/server-renderer'
import App from './App.vue'

export async function render(url: string, props: Record<string, any>) {
  return { html: await renderToString(createSSRApp(App, props)), head: '<title>Vue SSR</title>' }
}
```

> **预处理器要自己装**：`<style lang="scss">` 需要项目里有 `sass`（`npm i -D sass`），`<style lang="less">` 需要 `less`，然后照常 `wf install`。没装时不会静默降级，而是报 `需要 sass：请在项目里 npm i -D sass 后执行 wf install`。首次用到时有一次约 1 秒的打包 + 字节码编译开销（之后常驻复用），单文件编译 scss ≈ 60ms、less ≈ 5ms。

> `lang="stylus"`、`<template lang="pug">`、`lang="tsx"` 仍不支持（`<style src>` 也不支持，请内联）：遇到时直接报错，而不是产出坏样式/坏模块。

> 开发态（`dev` 服务器）与生产构建均支持 `.vue` 单文件组件编译与 `<style>` / `<style scoped>` 提取；dev 下组件级 HMR 保留嵌套组件状态（模板/样式改动 `rerender`，脚本改动或依赖冒泡 `reload`），无边界模块与入口改动仍整页刷新。生产产物不含任何 HMR 符号。

---

## 已知限制

| 限制 | 影响 | 缓解 |
| --- | --- | --- |
| goja 不支持 `async function*` / `Intl` | 个别依赖可能跑不动 | SSR 产物统一降级到 ES2017（esbuild `Target`），`ssr.js` 只大 0.5% |
| 无流式 SSR | 不支持 `renderToPipeableStream` + Suspense | 当前全走同步 `renderToString` |
| `ModeIslands` 尚未实现 | 孤岛水合不可用；显式设置时退化为 SSR，自动识别不会选它 | 用 SSR + 预渲染替代 |
| 预渲染内容构建期固定 | 动态数据进不去 | 动态页面用 `-tags dynamic`，或客户端补 |
| `lang="stylus"` / `lang="pug"` 无对应预处理器 | 这两类 SFC 编译不过 | 先手动编译成 css / html，或换 scss、less |
| `wf dev` 的 Go 热更是"重启进程" | 重启窗口（2–3s）内请求会失败 | 只用于开发；线上靠多副本滚动更新 |
| 错误页里的栈指向打包产物 | SSR 报错显示 `ssr.js:1482:19`，不是 `App.tsx:12` | 生产构建不输出栈；需要精确行号时用 `wf build` 的报错（esbuild 有 code frame） |
| 开发态错误页只在 `Config.Dev` / `WF_DEV` 下出现 | 普通模式下看不到可视化错误 | `wf dev` 和启用了 `dev/autodev` 的 `go run .` 会设置 `WF_DEV=1` |
| HMR 的 `accept(deps, cb)` 仅保守支持 | 只声明依赖级 accept 的模块会整页刷新 | 用 self-accept（不传 deps），或等后续切片的粒度化支持 |
| CSS 的 `@import` / `url()` 不参与 HMR 版本化 | 注入 `<style>` 的相对 URL 按文档解析，改 CSS 依赖可能读到旧资源 | CSS 自身仍 self-accept 整体重编译；依赖版本化留给后续切片 |
| 自定义 adapter 目前只接管扩展名 / 边界 / kind | 新框架的源码编译仍需内置编译器（当前只有 Vue） | 用 Vue；或后续为 adapter 增加编译钩子 |

---

## 仓库结构

```
webfront/
├── webfront.go · static.go   核心运行时（只依赖标准库）
├── compiler/                 构建期：esbuild / SFC / store / SSG（BuildProfile）
├── module/                   模块身份 + imports/importers 图（纯标准库）
├── adapter/                  框架适配器接口 + 内置 Vue（纯标准库）
├── jsruntime/                运行期：goja 引擎池
├── dev/                      开发态：转译 + 模块图 + 静态资源 + HMR
├── devui/                    开发态错误界面：覆盖层 + 错误页（纯标准库）
├── cli/                      CLI 逻辑（可导入；版本随使用者的 go.mod 走）
├── cmd/wf/                   极薄入口：os.Exit(cli.Run(os.Args[1:]))
├── _examples/basic/          可运行示例（四形态）
└── ARCHITECTURE.md           设计文档：为什么这么选、怎么验证的
```

**入库的只有源码**（约 160KB）。`dist/`、`wf_modules/`、`*.exe` 都是可再生产物，在 `.gitignore` 里。

---

## 跑一遍示例

进入示例目录启动开发服务器。`go run .` 会检查 `web/package-lock.json`，缺少依赖时自动按 lockfile 安装；只需保留 `web/dist/.gitkeep`，修改 `web/src/main.tsx` 即可在浏览器看到热更新。`WF_AUTODEV_DEPS=0` 可关闭自动安装。

```bash
cd _examples/basic && go run .
```

发布时从仓库根执行，`release` 会重建前端并生成 `_examples/basic/app.exe`。

```bash
go run ./cmd/wf release ./_examples/basic -- -ldflags "-s -w" -o app.exe
```

接线、构建标签和各形态的完整命令见 [basic 示例](_examples/basic/README.md)。

---

## 状态

v0.1.10 已发布；以下均已端到端验证（Go 1.27 / windows-amd64，`CGO_ENABLED=0`）：

- 三种构建组合（默认 / `dynamic` / `dev`）`go build` + `go vet` 全通过
- 静态 / 动态两种生产构建的依赖图里，esbuild / fsnotify / 任意 Web 框架计数为 **0**
- 同一路由：goja 动态渲染输出 与 构建期预渲染产物 **逐字节一致**
- 客户端 258KB → 45KB（gzip），二次访问 304
- Vue 嵌套组件模板热替换保留 setup 状态、脚本改动重建实例、无边界模块整页刷新（Chromium 实测）
- HMR 协议 v2 的边界/批次/prune/未知消息用例由 Go + goja 测试覆盖，生产产物零 HMR 符号
- canonical URL / CSS `@import` / 开发态 SSR / HTML 外壳均有 Go 测试覆盖，示例工程的默认 / `dynamic` / `dev` 三种构建全部通过
- `wf release` 的按需安装、失败保留旧产物、暂存目录替换、自定义 `-out` 嵌入与 dev tag 拒绝均有 Go 测试覆盖
- `dev/autodev` 的 `go run` 识别、重启参数转发、普通构建不接管与防递归均有单测或端到端测试覆盖
- `go run .` 自动按 `package-lock.json` 补齐前端依赖，安装失败立即退出；安装器通过独立子进程执行，默认生产二进制不链接 esbuild / goja
- `wf.config.json` 的多前端配置解析/校验、embed 收集、临时 overlay 生成与已有 `-overlay` 合并均有 Go 测试覆盖
- `webassets.Open` 的注册 FS 查找、`dev.WithAliasRoot` 的共享目录 `/@fs/` 服务与越界拒绝、`compiler.BuildProfile.AliasRoot` 的共享别名构建均有 Go 测试覆盖
- `wf sync` 与配置构建共用 embed 占位逻辑；首次构建缺 `dist` 时创建 `.gitkeep` 由测试覆盖

### v0.1.10 相对 v0.1.9

- **多前端配置**：项目根新增 `wf.config.json`，`frontends[]` 里的每个前端可配置 `dir` / `out` / `mode` / `base` / `modules` / `split` / `noPublic` / `embed`。有配置时 `wf build` 按声明顺序构建全部前端，`wf release` 构建后只执行一次 `go build`；配置模式不接受命令行 `-mode` / `-out` / `-prerender` / `-base` / `-split` / `-no-public`
- **临时 embed overlay**：`wf release` 对声明了 `embed` 的前端生成临时 `-overlay`，把 `//go:embed` 声明作为虚拟 `webassets/overlay_assets.go` 注入构建；产物经硬链接进入临时目录，构建结束即清理，源码树里不出现 `embed.go` 或 `embed_generated.go`。用户已有的 `-overlay` 会合并，不会被覆盖
- **`webassets` 桥接**：应用侧保留一个不含 `//go:embed` 的 `<root>/webassets/webassets.go`（内容可以只有 `package webassets`），并让 main 包空导入它；`wf release` 的 overlay 会向同一包注入 `//go:embed` 并注册 `SetFS`。`webassets.Open(name)` 依次查找 release 注册的 `SetFS`、`SetProvider` 兜底、当前工作目录下的 `name` 目录；`name` 统一做 `Clean` 并转 slash。普通 `go build` / `go run .` 不要求 `dist` 存在
- **`wf sync`**：只读 `wf.config.json`，为声明了 `embed` 的前端创建缺失目录和 `.gitkeep`（`patterns` 省略时取产物目录）；不安装依赖、不构建前端、不生成 overlay，适合首次 clone / CI 单独准备 embed 占位
- **自动开发依赖安装**：`go run .` 在接管前检查 `web/package-lock.json`，缺少 `wf_modules` / `node_modules` 时按 lockfile 安装，再以 `-tags dev` 重启；安装失败立即退出。`WF_AUTODEV_DEPS=0` 只关闭自动安装，`WF_AUTODEV=0` 仍关闭整个接管
- **共享别名根**：`dev.WithAliasRoot("..")` 把 `/@fs/` 与 import map 的服务边界扩到共同父目录（`tsconfig` 的 `paths` 目标是 `../shared` 时）；自定义生产构建用 `compiler.BuildProfile{AliasRoot: ".."}` 放行同一目标（CLI `wf build` 暂无该开关）。默认边界仍是项目根，边界外继续拒绝
- **示例端口**：`_examples/basic` 默认监听 `8080`，可用 `PORT` 环境变量覆盖

### v0.1.9 相对 v0.1.8

- **发布构建**：新增 `wf release [flags] [appDir] [-- go build 参数...]`。有 `package-lock.json` 且依赖目录为空时自动安装依赖，先把前端构建到 `web/.wf-release-*` 暂存目录，成功后才替换 `web/dist`（保留 `.gitkeep`），最后执行 `go build`。前端失败时旧产物与已有二进制不受影响；CLI 参数或 `GOFLAGS` 带 `dev` tag 时直接拒绝
- **`go run .` 自动开发模式**：新增 `dev/autodev`。应用在 `main` 包里空导入后，普通 `go run .` 会在进程早期识别启动方式，并以 `-tags dev` 重新运行本地包，自动获得 DevServer 与前端 HMR；只保留 `dist/.gitkeep` 即可首次编译。`WF_AUTODEV=0` 可关闭
- **发布暂存目录隔离**：`dev` 与 `dev/supervise` 的文件监听跳过 `.wf-release-*`，避免 Windows 上监听句柄阻止 release 移动或释放暂存目录

### v0.1.8 相对 v0.1.7

- **dev URL 规范化**：无扩展名 / 目录 / index / 文件尾斜杠请求命中真实文件后返回 **302** 到 canonical URL（`/src/router` → `/src/router.ts`、`/src/lib/i18n` → `/src/lib/i18n/index.ts`），query 与 `WithBasePath` 前缀保留；`ServeMux` 的 clean-path / 补斜杠重定向也由挂载层补前缀。模块内相对 import、CSS `url()` 与 HMR owner URL 从此都稳定以真实文件为 base
- **CSS 模块边界**：dev 顶层 `@import` 改写成 JS 模块 import，每个 CSS 文件独立 self-accept；带 media / supports 的条件 `@import` 保留 CSS 语义并移出模块图；相对 `url()` 改写成 `/@wf/asset/...`，图片 / 字体改动可触发 HMR 且不会被解析到错误目录
- **开发态 SSR**：新增 `dev.WithSSR(entry, factory)`、`dev/ssr.Factory` 与 `DevServer.SSRStatus()`。启动时同步编译一次，之后后台重编译并原子换池；编译失败保留上一版 renderer，恢复后整页刷新。在途渲染持读锁，旧池不会在请求中途被关闭
- **开发页外壳**：新增 `dev.WithHTMLShell`、`dev.WithHTMLShellFile`、`DevServer.RenderPage` 与 `dev.Page` / `ShellData` / `ShellFunc`，可按路由设置 title、description、props、SSR 开关、`<html>` / `<body>` 属性与自定义 head；`dist/index.html` 里的生产 `client.js` / `client.css` 标签会自动剥离
- **生产引擎外壳扩展**：`webfront.Page` 新增 `HTMLAttrs` / `BodyAttrs` / `HeadHTML`，`Engine` 新增 `SetRenderer`（原子热换渲染器，等在途渲染结束后关闭旧实例）
- **goja 兼容**：`jsruntime` 增加 no-op `console` shim，修复 Vue development runtime 在开发态 SSR 中因 `console is not defined` 抛 `ReferenceError`

### v0.1.7 相对 v0.1.6

- **HMR 协议 v2**：WebSocket 先发 `connected`（协议号 / buildId / 能力表），一次保存只发一条 `batch`（`seq`、`updates`、`prunes`）；变化沿模块图冒泡到最近的 self-accept 边界，无边界（入口 / 孤儿 / 环）整页刷新。客户端按 `seq` 串行执行，删除、原子保存与首次编译失败恢复都有明确兜底
- **说明符版本化**：脏模块链上的本地依赖自动带 `?t=<seq>`，浏览器不会命中旧 ESM 缓存；未变化的兄弟分支仍复用缓存。Vue 依赖冒泡或删除引起的更新带 `mode:"reload"`，确保 setup 重新执行
- **Vue 组件级热替换**：模板/样式改动走 `__VUE_HMR_RUNTIME__.rerender`，保留嵌套组件 setup 状态；脚本改动走 `reload`。生产 client / SSR 产物不含任何 HMR 符号
- **静态资源与客户端产物**：dev 下图片 / 字体 / `.wasm` 通过 `/@wf/asset/` 直出，`?raw` / `?url` 可用；`wf build` 用 `LoaderFile` 产出带 hash 的资源，SSR 用 `LoaderDataURL` 内联。非 split 构建也通过 `BuildClientFiles` 落盘入口 CSS 与静态资源
- **模块图与扩展点**：新增 `module`（canonical ID、版本化 imports/importers 图）、`adapter` / `adapter/vue` 与 `dev.WithAdapters`；`compiler.BuildProfile` 及 `BuildSSRWithOptions` / `BuildClientWithOptions` / `BuildClientFilesWithOptions` / `BuildClientSplitWithOptions` 统一构建配置

### v0.1.6 相对 v0.1.5

- **dev 接线免 build tag**：`dev.Handler(root, fallback, opts...)` 在普通构建返回 `fallback()`，`-tags dev` 构建返回 DevServer；esbuild / fsnotify / websocket 全在 `//go:build dev` 文件里，应用不再需要 `dev_mode.go` + `dev_stub.go`
- **`public/` 静态目录**：`wf build` 在所有产物之后复制 `<web>/public/**`（同名以 public 为准，`-no-public` 关闭）；dev 期由 `WithPublicDir` 直接托管，根路径仍给 HMR 外壳
- **`dev/supervise`**：`wf dev` 的进程级热重载移到 `dev/supervise`（`supervise.Run` / `supervise.Options`），不再从 `dev` 包带出 fsnotify
- **`-tags dev` 不要求 dist**：示例用 `embed.go`（`!dev`）+ `embed_dev.go`（空 FS）拆分 embed，开发构建无需先跑 `wf build`

### v0.1.5 相对 v0.1.4

- **共享 store 按工程隔离**：`wf install` 额外写 `.store/manifests/<project-key>.json`，多个前端工程共用 `wf_modules` 时互不覆盖；合并版 `manifest.json` 继续保留给旧读取方
- **`dev.NewDevServer` 选项**：新增 `WithBasePath` / `WithModulesDir` / `WithExternal` / `WithDefine`，支持子路径挂载、共享依赖目录、runtime 单例与自定义 define
- **`/@deps` 外置与 CSS 子路径**：默认把所有 root 依赖外置（react-dom 不再内联 react），CJS 的 `require()` 改写成静态 import；`nprogress/nprogress.css` 这类子路径直接返回注入样式的 ESM

### v0.1.4 相对 v0.1.3

- **tsconfig JSX 不再丢失**：`wf build` 与 `wf dev` 都显式把项目根的 `tsconfig.json` / `jsconfig.json` 交给 esbuild；别名插件解析出的 `.tsx` 也能遵循 `jsx: react-jsx`，不再退化成 `React.createElement`
- **dev 下 CJS 具名导入**：`/@deps` 为 CommonJS 入口补上可静态识别的具名导出，`import { useState } from "react"` 可直接在浏览器运行；`default` 导出行为不变，ESM 依赖不做改写

### v0.1.3 相对 v0.1.2

- **导入别名**：默认 `@/ → src/`（`src/` 存在时），并读取 `tsconfig.json` / `jsconfig.json` 的 `compilerOptions.paths`（含 `extends` / `references`）。`wf build` 与 `wf dev` 使用同一套映射；`wf dev` 通过 import map 交给浏览器解析
- **`wf dev` 服务别名目标**：别名指向 `src/` 之外的项目内文件时走 `/@fs/`，越出项目根目录的路径一律拒绝
- **HMR 路径对齐**：广播的 URL 与 import map 使用同一套映射（`src/` → `/src/`，其余 → `/@fs/`），别名文件改动也能正确热更新
- **npm 子路径解析**：子目录自带 `package.json` 时按其 `exports` / `module` / `main` 解析（如 `react-remove-scroll-bar/constants`），最后才回退 `index.*`
- **dev 扩展名**：新增 `.mjs` / `.cjs` 的按需转译与扩展名补全

### v0.1.2 相对 v0.1.1

- **React/Vue 当模板引擎**：`wf build -mode template` 只产 `ssr.js`；运行期 `RenderTemplate` / `RenderTemplateTo` 直接接收 struct / map
- **零配置形态识别**：`Config.Mode` 可省略，按 `Renderer` → `pages/*.html` → `index.html` 自动判动态 SSR / 静态 / SPA
- **`SPAHandler()`**：同一个 engine 同时提供 SSR 与某个 SPA 子路径
- **构建清理**：`wf build` 删除本次不再产出的 `ssr.js` / `pages/`（预渲染 0 个页面也算未产出；仅限 `web/dist` 这类工程内输出目录），避免旧产物把自动识别带偏

### v0.1.1 相对 v0.1.0

- **`Render` 错误响应**：渲染失败时自己写 500（生产纯文本 / 开发错误页），调用方不用再写 fallback
- **`wf dev`**：改 `.go` 自动重编译重启，浏览器自动恢复
- **开发错误覆盖层**：前端编译 / 浏览器异常 / Go 重启 / SSR 失败都进前台
- **构建期错误**：esbuild 渲染器带 code frame

### v0.1.0 相对 v0.0.1

- **`<script setup lang="ts">` 真正转译**：SFC 产物按 `lang` 切 esbuild Loader，`defineProps<ImportedType>()` 与模板里的 `x as T` 一并支持
- **CSS 预处理器**：`<style lang="scss|sass|less">` 零 Node 编译（dart-sass / less 核心跑在 goja 里，`@use` / `@import` 的文件读取交给 Go）
- **入口自动探测**：`entry-server.{tsx,ts,jsx,js}` / `entry-client.*` / `main.*`，含 Vue 约定的 `entry-server.vue.*`
- **dev server**：递归监听新建目录、`.vue` 的 TS / scss 实时转译、静态资源路径穿越防护
- **修复**：SSR 首屏样式丢失（模块加载期样式被重置）、goja `Interrupt` 与 VM 归池的竞态、预渲染 CSS 注入与 `-base` 前缀、`wf install` 解压路径穿越
- **测试入库**：`.gitignore` 不再忽略 `*_test.go`

设计与取舍见 [ARCHITECTURE.md](ARCHITECTURE.md)。
