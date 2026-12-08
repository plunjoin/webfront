# 接入指南：把 webfront 放进已有的 Go 项目

> README 回答“它是什么”，这篇回答“我的项目到底该怎么写”。
> 每个方法写不写响应、返回什么状态码、缓存头是什么，见 [API 契约](API.md)。
> 遇到报错直接跳到 [§10 排错](#10-排错按现象查)。

> **本文对应 v0.1.10**：`-mode template`、`RenderTemplate*`、`SPAHandler()` 和自动 `Mode` 是 v0.1.2 新增；导入别名（`@/` 与 `tsconfig` `paths`）是 v0.1.3 新增；v0.1.4 修复别名组件的 tsconfig JSX 设置，以及 dev 下 CommonJS 包的具名导入；v0.1.5 新增共享 store 的工程级 manifest 与 `dev.NewDevServer` 的挂载/外置选项；v0.1.6 新增免 build tag 的 `dev.Handler` 与 `public/` 静态目录；v0.1.7 将 HMR 升级为模块图驱动的协议 v2，支持 Vue 组件级热替换、静态资源与 `WithAdapters`；v0.1.8 新增开发态 canonical URL 重定向、CSS `@import` 边界、开发态 SSR 热换与 HTML 外壳 API（§6.1、§6.4）；v0.1.9 新增 `wf release` 发布构建与 `dev/autodev` 的 `go run .` 自动开发模式（§7.1、§6.1）；v0.1.10 新增 `wf.config.json` 多前端配置（§7.2）、临时 `-overlay` 注入 embed 与 `webassets` 桥接、`wf sync`、共享别名根（`dev.WithAliasRoot` / `compiler.BuildProfile.AliasRoot`）与 `go run .` 按 lockfile 自动安装依赖。

## 先看这个：React/Vue 当 Go 的模板引擎

如果你的诉求是“像 `html/template` 一样，用 React/Vue 写模板，Go 里传数据、拿 HTML”——不需要客户端 hydration，也不需要 SPA 路由 / 预渲染——那最短路径是下面三步。

### 1. 前端只写一个模板入口

```tsx
// web/src/entry-server.tsx
import { renderToString } from 'react-dom/server.browser'
import Home from './pages/Home'
import About from './pages/About'

const templates = { Home, About }

export function render(name: string, props: Record<string, any>) {
  const T = templates[name]
  if (!T) throw new Error(`未知模板: ${name}`)
  return {
    html: renderToString(
      <div id="root">
        <T {...props} />
      </div>
    ),
    head: '',
  }
}
```

`name` 就是 Go 侧的模板名（`Home` / `About`），`props` 就是 Go 传来的数据。`entry-client.tsx`、`routes.json`、`index.html` 都不是必需的。

### 2. 只构建 SSR bundle

```bash
go tool wf build -mode template
# 产物：web/dist/ssr.js
```

`-mode template` 不要求客户端入口，只产 `ssr.js`；不生成 `index.html`，也不做预渲染。

### 3. Go 侧：像模板引擎一样调用

```go
//go:embed web/dist/ssr.js
var ssrBundle []byte

func main() {
	pool, err := jsruntime.New(ssrBundle, 4)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	// 有 Renderer 自动判为动态 SSR；没有 EmbedFS，所以不会注入客户端脚本。
	eng, err := webfront.New(webfront.Config{Renderer: pool})
	if err != nil {
		log.Fatal(err)
	}
	defer eng.Close()

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		data := HomeData{Title: "首页", User: currentUser(r)}
		if err := eng.RenderTemplateTo(w, r, "Home", data); err != nil {
			log.Printf("render Home: %v", err) // Render 已经写过 500
		}
	})

	log.Fatal(http.ListenAndServe(":8080", nil))
}
```

`RenderTemplateTo` 接受 struct / map / nil，自动 JSON 序列化后交给 `render(name, props)`。只需要 HTML 字符串时用 `RenderTemplate(name, data)`（不写响应）。`Mode` / `ClientScript` 都不用配置。

这条路径的边界：

- **Go 负责路由**：一个 `http.Handler` 对应一个模板名；不需要前端路由。
- **没有 hydration**：页面是纯 HTML；需要交互就由前端自己加载 JS，或补 `entry-client` 走完整 SSR。
- **Props 必须是可 JSON 序列化的普通数据**；struct 字段用 `json` tag 控制命名，不要把 `*http.Request`、数据库连接、函数传进去。
- **`import './x.css'` 不产 CSS**：`-mode template` 只输出 `ssr.js`；样式用 CSS-in-JS、内联样式，或单独构建/托管 CSS。
- **模板名是约定**：`render(name, props)` 的第一个参数就是模板键；你可以用组件名、文件路径或任意字符串，只要 Go 侧和前端注册表一致。

## 0. 先选形态：你的页面要不要 SSR？

| 你要的 | 用哪个形态 | 前端入口 | 运行期要 JS 引擎？ | 典型场景 |
| --- | --- | --- | --- | --- |
| 把 React/Vue 当 Go 模板引擎 | **`-mode template`** | `entry-server.*`（组件注册表） | 是（goja） | Go 控制路由、传数据，输出一次性 HTML |
| 纯前端应用，SEO 不重要 | **SPA** | `src/main.tsx`（或 `entry-client.*`） | 否 | 后台管理、登录后工作台、内部工具 |
| 内容页要 SEO，数据构建时已知 | **预渲染（SSG）** | `entry-server.*` + `routes.json` | 否 | 官网、文档、博客、营销页 |
| 每次请求数据不同（用户、数据库） | **动态 SSR** | `entry-server.*` | 是（goja） | 门户首页、个性化列表、详情页 |

这几种可以混在一个 Go 服务里：比如 `/admin` 用 SPA，`/` 用动态 SSR，某些内部页用 template 模式输出 HTML。见 [§5 多前端](#5-一个项目里多个前端admin--portal)。

> **运行期不用手写 `Mode`**：`New` 会按 `Renderer` → `dist/pages/*.html` → `dist/index.html` 自动判断动态 SSR / 静态 / SPA。只有想钉死行为时才显式设置。同一个前端工程里想同时提供 SSR 和某个 SPA 子路径，也不需要第二个 engine，用 `SPAHandler()`（见 §5.6）。

> **第一次接入建议先跑通 SPA**。它只需要一个 `main.tsx`、一个 `main.go`，没有 SSR 入口约定、没有 JS 引擎、没有预渲染，排错面最小。跑通后再按需加 SSR。

---

## 1. 目录与入口约定

### 1.1 CLI 找一个前端工程的方式

```
your-app/
├── go.mod
├── main.go
└── web/                    ← wf 默认找这个目录
    ├── package.json        ← 依赖声明；wf install 只读 lockfile，dev server 会读它补依赖表
    ├── package-lock.json   ← wf install 唯一读取的文件
    ├── routes.json         ← 可选，预渲染路由
    ├── public/             ← 静态资源：wf build 复制进 dist/，dev server 直接托管（-no-public 关闭）
    ├── dist/               ← wf build 产物（不进版本库，保留 .gitkeep）
    │   └── .gitkeep
    └── src/
        ├── main.tsx        ← 客户端入口（SPA / 开发态）
        ├── entry-client.tsx← 可选，优先于 main.*
        └── entry-server.tsx← 可选，SSR / 预渲染入口
```

`wf` 的 `rootDir` 参数指“**包含 `web/` 的目录**”；也可以直接指 `web/` 本身（CLI 发现没有 `web/` 子目录就原样使用）。所以下面两种写法等价：

```bash
go tool wf build            # 在项目根，自动用 ./web
go tool wf build ./web      # 直接指前端工程
```

### 1.2 入口文件名是约定，不是配置

| 入口 | 自动探测顺序（`web/src/` 下） |
| --- | --- |
| 客户端 | `entry-client.tsx` → `.ts` → `.jsx` → `.js` → `main.tsx` → `.ts` → `.jsx` → `.js` |
| SSR | `entry-server.tsx` → `.ts` → `.jsx` → `.js` → `entry-server.vue.tsx` → `.vue.ts` → `.vue.jsx` → `.vue.js` |

- **没有客户端入口**：默认 `wf build`（`ssr` / `spa` 模式）直接报错退出；`-mode template` 不检查客户端入口。
- **没有 SSR 入口**：默认 `ssr` 模式会跳过 SSR，产出纯 SPA（即使不传 `-mode spa`）；`-mode template` 则直接报错（它只产 `ssr.js`）。
- 前端工程目录不必叫 `web`，但那样每次都要显式传路径，且 `//go:embed` 的路径也要自己对齐。

### 1.3 SSR 入口的契约

`entry-server.*` 必须导出一个 `render(url, props)`，返回 `{ html, head }`，或返回它们的 Promise：

```tsx
// web/src/entry-server.tsx
import React from 'react'
import { renderToString } from 'react-dom/server.browser'
import App from './App'

export function render(url: string, props: Record<string, any>) {
  const html = renderToString(
    <div id="root">
      <App url={url} {...props} />
    </div>
  )
  const head = `<title>${props?.title ?? '我的站点'}</title>`
  return { html, head }
}
```

三个容易忽略的点：

1. **`html` 里要包含客户端 hydration 的目标节点**。上面的 `<div id="root">` 不是库加的；`entry-client` 用 `hydrateRoot(document.getElementById('root')!, ...)` 时，两边结构必须一致。
2. **`head` 是原样插入 `<head>` 的 HTML 片段**。库只在片段里**没有** `<title>` / `description` 时，才用 `Page.Head` 补；你自己写了就以你为准。
3. **`props` 可能是 `null`**。`routes.json` 里没写 `props` 时，`json.Marshal(nil map)` 得到 `null`；入口里用 `props?.title` 或先兜底成 `{}`。

### 1.4 客户端入口的契约

```tsx
// web/src/entry-client.tsx
import { hydrateRoot } from 'react-dom/client'
import App from './App'

const data = document.getElementById('__WF_DATA__')
const props = data ? JSON.parse(data.textContent || '{}') : {}

hydrateRoot(
  document.getElementById('root')!,
  <App {...props} />
)
```

`__WF_DATA__` 是库注入的 `<script type="application/json">`，内容就是 `Page.Props`。它和 SSR 时传给 `render` 的是同一份数据。

> SSR 形态务必提供 `entry-client.tsx` 做 `hydrateRoot`。没有它时 `wf build` 会退而用 `main.*` 作为客户端入口；如果 `main.tsx` 写的是 `createRoot`，首屏会被整棵重新挂载，SSR 的 DOM 被丢弃（表现为闪烁、表单状态丢失）。

纯 SPA 不需要 `entry-client`，用 `main.tsx` 直接 `createRoot` 即可：

```tsx
// web/src/main.tsx
import { createRoot } from 'react-dom/client'
import App from './App'
import './index.css'

createRoot(document.getElementById('root')!).render(<App />)
```

---

## 2. 最短路径：纯 SPA

### 2.1 前端文件

`web/package.json`：

```json
{
  "private": true,
  "dependencies": {
    "react": "^18.3.1",
    "react-dom": "^18.3.1"
  }
}
```

`web/src/main.tsx` 见上一节。`App.tsx` 里可以用 `react-router`、`history` 等任意客户端路由——webfront 不关心前端怎么路由。

`package.json` 主要给 npm 生成 lockfile 用；`wf install` 本身只读 lockfile。但 `wf dev` 的 dev server 会读 `dependencies` 来补浏览器的依赖表，所以依赖仍要写全（不要只写在 lockfile 里）。

### 2.2 生成 lockfile 并安装依赖

```bash
cd web
npm install --package-lock-only   # 只生成 package-lock.json，不装 node_modules
cd ..
```

> Node/npm 只在**生成 lockfile** 这一步用到。之后 `wf install` / `wf build` / 运行期都不需要 Node。
> `--package-lock-only` 不会创建 `node_modules`，正合适；如果你已经 `npm install` 过，直接复用现有 lockfile 也行。

```bash
go get github.com/plunjoin/webfront
go get -tool github.com/plunjoin/webfront/cmd/wf

go tool wf install          # 读 web/package-lock.json，物化到 web/wf_modules/.store/
go tool wf build -mode spa  # 产物：web/dist/index.html + assets/
```

`go tool wf install` 在项目根执行即可；它自动发现 `web/`。依赖目录默认 `wf_modules`；如果项目里已经有 `node_modules/`，会自动沿用它，不需要 `-modules`。

### 2.3 Go 侧：一个文件

```go
// main.go
package main

import (
	"embed"
	"log"
	"net/http"

	"github.com/plunjoin/webfront"
)

//go:embed all:web/dist
var distFS embed.FS

func main() {
	// 不写 Mode：dist 里没有 pages/、只有 index.html → 自动识别为 SPA。
	eng, err := webfront.New(webfront.Config{
		EmbedFS: distFS,
		DistDir: "web/dist", // 相对于 distFS 的根，不是相对于磁盘
	})
	if err != nil {
		log.Fatal(err)
	}

	// 自动识别为 SPA 时，ServeHTTP 同时做两件事：
	//   1. 命中 dist 里的真实文件就直出（带 ETag / gzip / 304）；
	//   2. 没命中就回 index.html，交给前端路由做 history fallback。
	http.Handle("/", eng)

	log.Println("http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
```

**不要**在 SPA 模式下调 `eng.Render` 做 fallback：`Render` 只服务预渲染页面，不会回 `index.html`。SPA 的 fallback 在 `ServeHTTP`（或子路径的 `SPAHandler`）里。这是接入时最常见的一个错。

### 2.4 `dist` 要占位，`embed` 才能过编译

`//go:embed` 在**编译期**展开。`web/dist` 被 `.gitignore` 忽略后，新克隆的仓库里没有这个目录，`go build` 会报：

```
pattern all:web/dist: no matching files found
```

解决方法是提交一个占位文件，并让 `all:` 把它算进去：

```bash
mkdir -p web/dist
touch web/dist/.gitkeep
```

`.gitignore` 用“忽略目录内容、但放行占位文件”的写法：

```gitignore
web/dist/*
!web/dist/.gitkeep
```

必须用 `all:` 前缀（`//go:embed all:web/dist`），否则以 `.` 开头的 `.gitkeep` 不会被匹配。仓库根 `.gitignore` 已经内置了这套规则，照抄即可。

### 2.5 挂到子路径（例如 `/admin`）

构建时和运行时必须用同一个前缀：

```bash
go tool wf build -mode spa -base /admin
```

```go
eng, _ := webfront.New(webfront.Config{
	BasePath: "/admin", // dist 无 pages/、有 index.html → 自动 SPA
	EmbedFS:  distFS,
	DistDir:  "web/dist",
})
mux.Handle("/admin/", eng)
```

规则：

- 前端代码里的路由始终写 `/users`，不要写 `/admin/users`；引擎会把请求路径的前缀剥掉再找文件 / 交给前端。
- 构建产物里的 `<script src>`、CSS 链接会自动带上 `-base`。
- `-base` 和 `Config.BasePath` 不一致时，典型现象是页面能出来但 JS/CSS 404。

---

## 3. 预渲染（SSG）：构建期出 HTML，运行期零引擎

### 3.1 前端多一个 `routes.json`

```json
[
  { "path": "/", "props": { "title": "首页", "name": "世界" } },
  { "path": "/about", "props": { "title": "关于" } },
  { "path": "/docs/intro", "props": {} }
]
```

**字段名是 `path`，不是 `url`。** 写成 `url` 不会报错：`encoding/json` 忽略未知字段，`path` 取到空串后被跳过，最后 `dist/pages/` 里一个页面都没有。这是最隐蔽的坑之一。

`path` 写**前端视角**的路径：挂在 `/site` 下也写 `/about`，不要写 `/site/about`。`-base` 只影响产物里的资源 URL，不会给路由加前缀。

### 3.2 构建

```bash
go tool wf install
go tool wf build
```

只要 `web/routes.json` 存在，`wf build` 会自动预渲染，不需要额外参数。产物：

```
web/dist/
├── ssr.js                 # 给构建期预渲染用，运行期不需要
├── assets/client.js       # 客户端 hydration
├── assets/client.css      # 入口 import 了 CSS 时
├── assets/*-<hash>.*      # 入口 import 的图片 / 字体 / wasm
├── assets/chunks/*.js
├── pages/index.html       # /
├── pages/about.html       # /about
├── pages/docs/intro.html  # /docs/intro
└── index.html             # SPA 外壳（这个形态下用不到）
```

### 3.3 Go 侧：不设 `Renderer`

```go
// 不写 Mode：dist 里有 pages/ → 自动识别为预渲染/静态。
eng, err := webfront.New(webfront.Config{
	EmbedFS: distFS,
	DistDir: "web/dist",
})
if err != nil {
	log.Fatal(err)
}

mux := http.NewServeMux()
mux.Handle("/assets/", eng.StaticHandler()) // gzip + ETag + 304
mux.Handle("/", eng)                        // / → pages/index.html，/about → pages/about.html
```

`Renderer == nil` + `pages/*.html` 就是静态模式：`webfront` 包不会 import `jsruntime`，二进制里没有 goja。

### 3.4 静态模式的 404 语义

预渲染形态没有“未知路径回 SPA 外壳”这回事：

- `/about` → 找 `pages/about.html`，再找 `pages/about/index.html`；
- `/contact` 不在 `routes.json` 里 → **404**；
- 根路径 `/` → `pages/index.html`。

要覆盖的动态路径，要么列进 `routes.json`，要么让客户端接管（切 SPA），要么在路由层把该子路径显式挂到 `eng.SPAHandler()`——库不会自动把预渲染 404 变成 SPA 外壳。自己在 Go 里做响应缓冲 fallback 不推荐，见 [API 契约 §3.2](API.md)。

> 预渲染页面在运行期是固定内容。用户相关数据只能客户端 hydration 后请求 `/api` 补，或者改用动态 SSR。

---

## 4. 动态 SSR：每个请求跑一次 `render`

### 4.1 和预渲染相同的入口，多一个渲染器

```go
//go:embed all:web/dist
var distFS embed.FS

func main() {
	ssr, err := distFS.ReadFile("web/dist/ssr.js")
	if err != nil {
		log.Fatal("先执行 wf build 生成 web/dist/ssr.js: ", err)
	}

	// 4 台 VM：最多 4 个请求同时渲染，其余在池里排队。
	// 单次渲染默认 5s 超时；超时/死循环的 VM 会被销毁重建。
	pool, err := jsruntime.New(ssr, 4)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	// 有 Renderer → 自动识别为动态 SSR，Mode 可省略。
	eng, err := webfront.New(webfront.Config{
		Renderer: pool,
		EmbedFS:  distFS,
		DistDir:  "web/dist",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer eng.Close()

	mux := http.NewServeMux()
	mux.Handle("/assets/", eng.StaticHandler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		page, err := loadPage(r) // 你的数据库 / 鉴权逻辑
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		// Render 成功写 200 + HTML；失败会自己写 500（生产）或错误页（开发），
		// 并返回 err。调用方只记日志，不要再写响应。
		if err := eng.Render(w, r, page); err != nil {
			log.Printf("render %s: %v", r.URL.Path, err)
		}
	})

	log.Fatal(http.ListenAndServe(":8080", mux))
}
```

`loadPage` 返回的 `Page`：

```go
webfront.Page{
	URL:   r.URL.Path, // Render 会自动剥掉 BasePath
	Props: map[string]any{"title": "首页", "user": currentUser(r)},
	Head:  webfront.Head{Title: "首页 - 我的站点", Description: "..."},
}
```

- `Props` 必须能被 `encoding/json` 序列化（`chan`、`func`、`NaN` 会出错）。
- `Props` 同时进入 `__WF_DATA__`，客户端 hydration 拿到的是同一份数据。
- 不想用默认的 500 页面、想自己渲染一个 fallback？用 `RenderHTML`，它不写响应：

```go
html, err := eng.RenderHTML(frontendPath, page)
if err != nil {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = io.WriteString(w, "<h1>页面暂时不可用</h1>")
	return
}
w.Header().Set("Content-Type", "text/html; charset=utf-8")
w.WriteHeader(http.StatusOK)
_, _ = io.WriteString(w, html)
```

> `RenderHTML` **不剥 BasePath**。挂在 `/site` 下时，传 `strings.TrimPrefix(r.URL.Path, "/site")`，或直接用前端视角的路由（如 `/about`）。

### 4.2 `ServeHTTP` 什么时候够用？

`eng.ServeHTTP` 会用一份默认 Props 渲染，不查库、不鉴权：

```go
Props: map[string]any{"title": "webfront SSR", "path": stripBase(r.URL.Path)}
```

只适合“页面内容与请求无关”的 SSR。一旦要按用户/路由查数据，就必须自己写 handler 调 `eng.Render`（如上一节）。

### 4.3 池大小怎么定

- 一次渲染占一台 VM；`size = N` 意味着同时最多 N 个 SSR 请求，第 N+1 个在 channel 上等。
- VM 里常驻着整个 `ssr.js` bundle，开太大浪费内存。
- 从 `GOMAXPROCS` 或压测后的并发峰值起步（常见 2–8），不要按 QPS 开。
- 默认超时 5s，可用 `jsruntime.NewWithTimeout(bundle, size, d)` 或 `pool.SetTimeout(d)` 调整。

---

## 5. 一个项目里多个前端（admin + portal）

真实项目常常是：`/admin` 是 Vue/React 后台（纯 SPA），`/` 是 React 门户（动态 SSR）。这是两个独立前端：**每个前端要有自己的构建产物和 `EmbedFS`**。

> 先分清两种“混合”：
>
> - **多个独立前端**（admin 和 portal 是两套 `package.json` / 两个 `dist`）：各自一个 Engine，见本节。
> - **同一个前端里的 SSR + SPA 子路径**：一份产物、一个 Engine，挂 `SPAHandler()` 即可，见 [§5.6](#56-同一份产物ssr-为主--spa-子路径)。

### 5.1 目录

```
your-app/
├── main.go
└── web/
    ├── embed.go              ← 建议把 embed 变量集中在这里（package webui）
    ├── admin/
    │   ├── package.json
    │   ├── package-lock.json
    │   ├── src/main.tsx
    │   ├── wf_modules/       ← 各自独立，最稳
    │   └── dist/.gitkeep
    └── portal/
        ├── package.json
        ├── package-lock.json
        ├── routes.json
        ├── src/entry-server.tsx
        ├── src/entry-client.tsx
        ├── wf_modules/
        └── dist/.gitkeep
```

> **依赖目录建议每个前端各一个**。`wf install` 写的 `<modules>/.store/manifest.json` 是**每次覆盖**的，不是多项目合并的。两个前端共用一个 `wf_modules` 时，后一次 install 会覆盖前一次的 manifest；包文件还在，但 vendor 分包和根依赖判断会按最后一次的清单来，容易出现“明明装过却解析不到”。共享目录只适合**一个 lockfile 覆盖所有前端依赖**的情况（把依赖合并到一个根 `package.json`，只 install 一次）。

### 5.2 构建

```bash
cd web

go tool wf install ./admin
go tool wf install ./portal

# admin：SPA + /admin 前缀
go tool wf build -mode spa -base /admin ./admin

# portal：动态 SSR，挂根路径
go tool wf build ./portal
```

产物分别是 `web/admin/dist` 和 `web/portal/dist`。

### 5.3 `web/embed.go`

```go
package webui

import "embed"

//go:embed all:admin/dist
var AdminFS embed.FS

//go:embed all:portal/dist
var PortalFS embed.FS
```

`embed.go` 在 `web/` 目录里，所以模式写 `admin/dist`、`portal/dist`（相对于 `web/`）。**`//go:embed` 的模式相对于放 embed 语句的包目录，且不能出现 `..`**；因此把 embed 变量放在产物目录的祖先目录里最省事。

### 5.4 两个 Handler

```go
package webui

import (
	"net/http"

	"github.com/plunjoin/webfront"
	"github.com/plunjoin/webfront/jsruntime"
)

// AdminHandler：纯 SPA，挂在 /admin/。
func AdminHandler() (http.Handler, error) {
	return webfront.New(webfront.Config{
		BasePath: "/admin", // 无 pages/、有 index.html → 自动 SPA
		EmbedFS:  AdminFS,
		DistDir:  "admin/dist",
	})
}

// PortalHandler：动态 SSR，挂在 /。
func PortalHandler(loadPage func(*http.Request) webfront.Page) (http.Handler, error) {
	ssr, err := PortalFS.ReadFile("portal/dist/ssr.js")
	if err != nil {
		return nil, err
	}
	pool, err := jsruntime.New(ssr, 4)
	if err != nil {
		return nil, err
	}
	eng, err := webfront.New(webfront.Config{
		Renderer: pool, // 有 Renderer → 自动动态 SSR
		EmbedFS:  PortalFS,
		DistDir:  "portal/dist",
	})
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/assets/", eng.StaticHandler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if err := eng.Render(w, r, loadPage(r)); err != nil {
			// Render 已经写过 500，这里只记日志。
			_ = err
		}
	})
	return mux, nil
}
```

挂载：

```go
admin, _ := webui.AdminHandler()
portal, _ := webui.PortalHandler(loadPage)

mux.Handle("/admin/", admin)
mux.Handle("/", portal)
```

`net/http.ServeMux` 按最长前缀匹配，所以 `/admin/...` 不会落到 portal；注册顺序不影响。

> 上面创建的 `pool` / `eng` 生命周期与进程一致，进程退出时由操作系统回收。如果你的应用有优雅关闭流程，建议把创建逻辑改成返回 `(http.Handler, func(), error)`，退出时显式 `eng.Close()` 释放 VM 池。

> 如果 portal 也挂在子路径（比如 `/portal`），构建时加 `-base /portal`，引擎加 `BasePath: "/portal"`。两个前端的前缀不能互相包含，否则最长匹配会把请求分错。

### 5.5 静态文件与 API 的边界

- `/admin/`、`/` 由各自的 Engine 接管；
- `/api/` 注册在同一个 mux 上，优先级高于 `/`（更长前缀），不会被前端引擎吃掉；
- 鉴权中间件包在 Engine 外层，按请求决定放行或返回 401；
- 不要把业务查询写进 `webui` 包：Handler 只负责把 `Page.Props` 交给引擎，查询逻辑留在你的 service 层（`loadPage` 回调就是为此留的）。

### 5.6 同一份产物：SSR 为主 + SPA 子路径

如果 `/app/*` 只是同一个前端工程里的纯客户端路由，不需要第二个前端、第二个 `EmbedFS`：

```go
eng, _ := webfront.New(webfront.Config{
	Renderer: pool, // 默认走 SSR
	EmbedFS:  distFS,
	DistDir:  "web/dist",
})

mux := http.NewServeMux()
mux.Handle("/assets/", eng.StaticHandler())
mux.Handle("/app/", eng.SPAHandler()) // 命中文件直出，否则回 index.html
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
	_ = eng.Render(w, r, loadPage(r))
})
```

规则：

- `SPAHandler()` 与 `Mode`、`Renderer` 无关，不调用 goja；`ServeHTTP` / `Render` 仍按 SSR 工作。
- 它服务整个 `dist`（包括 `ssr.js`、`pages/*.html`），子路径挂载时注意暴露面；要更窄的范围就单独构建一个 SPA 产物和 Engine。
- 自动探测不会按路由猜：SSR 渲染失败或预渲染未命中**不会**自动回 SPA 外壳。回退只由你挂的路由决定。
- 前缀仍由 `Config.BasePath` 处理，不要再用 `http.StripPrefix` 剥一遍。
- 前端入口的坑：如果 `entry-client` 用 `hydrateRoot`，而 SPA 外壳里 `__WF_DATA__` 是空的，子路径页面可能 hydrate 一个空 root。让该子路径用 `createRoot`，或在入口里判断 `__WF_DATA__` 是否存在。

---

## 6. 开发模式：HMR + Go 热重启

### 6.1 应用里要有一段 dev server

开发态由 `dev` 包提供进程内转译 + HMR。接线只需要一个 `dev.Handler` 调用，
**不需要 build tag，也不再需要 `xxx_dev.go` + `xxx_prod.go` 两个文件**：

```go
// main.go（唯一接线文件，无 build tag）
mux := http.NewServeMux()
mux.Handle("/admin/", dev.Handler("web/admin", webui.AdminHandler, dev.WithBasePath("/admin")))
mux.Handle("/", dev.Handler("web/portal", func() http.Handler { return webui.PortalHandler(db) }))
```

- **普通构建（不带 tag）**：`dev.Handler` 直接返回 `fallback()`，不碰磁盘、不启动监听；
  `dev` 包只编译接线与选项，esbuild / fsnotify / websocket 都留在 `//go:build dev` 文件里。
- **`-tags dev`**：在 root（前端工程目录，不是 dist）上启动 DevServer 并返回它的 handler，
  fallback 不会执行。多个前端根各调用一次即可；选项与 `NewDevServer` 完全一致。
- **fallback 必须是构造器**（`func() http.Handler`），不要传已经 new 好的 handler：
  dev 构建里不会执行它，这样 `newEngine()` 不会因为 dist 还没构建而失败。

需要自己控制监听时，`dev.NewDevServer` 仍然可用，但它只存在于 `-tags dev` 构建里。

#### embed 与 `-tags dev`

`-tags dev` 仍会编译 fallback 所在的包，所以 `//go:embed all:dist` 也会展开。
推荐把 embed 声明拆成两个文件（都放在 web 包内）：

```go
// webui/dist_embed.go
//go:build !dev

package webui

import "embed"

//go:embed all:dist
var distFS embed.FS
```

```go
// webui/dist_embed_dev.go
//go:build dev

package webui

import "embed"

// dev 构建由 DevServer 接管，不会读这个 FS；空声明只为让生产 handler 照常编译。
var distFS embed.FS
```

这样 `go build -tags dev` 不要求 `dist` 存在，生产 `go build` 仍照常要求产物。
不想加桩文件也可以约定 dev 前先 `wf build` 一次，代价是全新克隆上的第一次
`-tags dev` 构建会失败。

默认构建虽然 import `dev`，但只编译 `Handler` 与选项；生产二进制里仍然没有
esbuild / fsnotify / websocket。

#### 用 `go run .` 启动开发模式

在应用的 `main` 包里空导入 `dev/autodev`，保留原来的 `dev.Handler` 接线：

```go
import _ "github.com/plunjoin/webfront/dev/autodev"
```

在应用目录执行 `go run .` 即可：若 `web/package-lock.json` 存在而 `wf_modules` / `node_modules` 缺少可用依赖，`autodev` 会先自动安装，再启动开发服务器并直接转译源码、提供前端 HMR。已有依赖不会重复安装，安装失败会停止启动而不是退回生产形态。应用若使用 `//go:embed all:dist`，请提交 `dist/.gitkeep`，供首次编译匹配。生成的前端文件可以全部缺席。

`autodev` 根据 Go 临时目录或构建缓存的路径布局识别 `go run`，再以 `-tags dev` 运行本地应用。不依赖自动识别的开发命令是 `go run -tags dev .`。`WF_AUTODEV=0` 会禁用整个接管，`WF_AUTODEV_DEPS=0` 只关闭依赖自动安装；`wf dev` 则额外监听 Go 源码并重启进程。

#### 开发态 SSR 与自定义外壳

纯 SPA 前端用 `dev.Handler` 就够了；如果生产是动态 SSR，开发态也可以跑同一份
`entry-server`，并让页面标题 / props / `<html lang>` / body class 与生产一致。
这时需要直接持有 `*DevServer`（`RenderPage` 不在 handler 接口上），通常把它放在
`//go:build dev` 的接线文件里，生产文件里返回 nil：

```go
// frontend_mode_dev.go（-tags dev）
func attachDev(app *server.Server) error {
    ds, err := dev.NewDevServer("web/portal",
        dev.WithSSR("src/entry-server.vue.ts", devssr.Factory(2)),
        dev.WithHTMLShell(renderDevShell), // 可选：返回自己的骨架
    )
    if err != nil { return err }
    app.AttachDevPortal(ds) // 项目侧保存 ds.Handler() 与 ds.RenderPage
    return nil
}
```

```go
// 页面处理：SSR 页面与 SPA 页面共用同一个 DevServer
func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
    s.portal.RenderPage(w, r, dev.Page{
        URL:         r.URL.Path,
        Title:       pageTitle(r.URL.Path),
        Props:       pageProps(r),
        Bootstrap:   shellBootstrap(r),
        SSR:         portalSSRPath(r.URL.Path), // 只对 /、/gallery、/download 开 SSR
        HTMLAttrs:   `lang="zh-CN"`,
        BodyAttrs:   `class="plaza-body"`,
        HeadHTML:    devHeadHTML(false),
    })
}
```

- `Props` 只给 SSR 页面（写 `__WF_DATA__`）；`Bootstrap` 给 SPA 外壳（写
  `__WF_BOOTSTRAP__`）。两者都传也没问题，客户端按 `__WF_DATA__` 是否存在决定
  `createSSRApp` 还是 `createApp`。
- `WithHTMLShell` 的 `ShellFunc` 完全接管骨架；marker `<!--wf-head-->` /
  `<!--wf-body-->` / `<!--wf-scripts-->` 可选，不写就自动注入 `</head>` /
  `</body>` 前并替换空的 `#root`。
- `devssr` 是 `github.com/plunjoin/webfront/dev/ssr` 的别名。它只在 `-tags dev` 下
  链接 `jsruntime`；没有 SSR 的前端不要调用 `Factory`。
- 首次编译是同步的，所以启动后的第一个请求就能 SSR；之后改源码会在后台重编译并
  原子换池。`ds.SSRStatus()` 可以接进启动日志 / 健康检查。

### 6.2 `wf dev` 帮你做 Go 热重启

```bash
go tool wf dev
```

它等价于：

```bash
go build -tags dev .
./app dev
```

但多了三件事：

1. 监听整个 Go 模块（`go.mod` 所在目录），改 `.go` 自动重编译、重启进程；
2. 编译失败时旧进程继续服务，错误打在终端；改好自动拉起；
3. 给子进程注入 `WF_DEV=1`，SSR 渲染失败时浏览器里显示错误页而不是空白 500。

关键参数：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-tags` | `dev` | 传给 `go build` 的构建标签；置空则不带 |
| `-run` | `dev` | 传给应用的第一个参数；置空则不带 |
| `-watch` | `go.mod` 所在目录 | 监听范围 |
| `-ldflags` | — | 透传 |

`wf dev` 的 `rootDir` 是**应用目录**（`main.go` 所在目录），不是 `web/`。`web/src` 里的改动由应用内 `dev.Handler` 挂载的 DevServer 负责 HMR，不会触发 Go 重编译。

> 两个 “dev” 不要混淆：`-tags dev` 是**编译标签**（决定 DevServer 实现进不进二进制），`dev` 是 `wf dev` 默认传给应用的**程序参数**。用 `dev.Handler` 后应用可以忽略这个参数（示例工程就不再看 `os.Args`），`-run ""` 也不影响前端的 dev 接线。

### 6.3 开发态错误覆盖层

以下四类错误会直接盖在浏览器页面上，不用开 DevTools：

- 前端编译失败（tsx/vue/css）；
- 浏览器运行期异常（`window.onerror` / `unhandledrejection`）；
- Go 进程重启（琥珀色遮罩，服务回来自动刷新）；
- SSR / goja 渲染失败（仅 `WF_DEV=1` 或 `Config.Dev = true` 时）。

生产态 SSR 失败只回干净的 500，不泄露栈。

### 6.4 接入已有 SSR 项目：只把开发内部路由交给 DevServer

已有项目通常把页面、`/api`、登录、安装向导与 `public/` 都握在 Go 手里。不要用一个
`mux.Handle("/", devHandler)` 把整站交给 DevServer——那会跳过鉴权、setup 门禁和
业务路由。正确做法是：**只把 DevServer 自己拥有的无扩展名资源交给它，页面仍走
Go 的 handler，在页面 handler 里调用 `RenderPage`**。

```go
// 1) 先于 setup 门禁：/src、/@wf、/__wf_hmr 这类路径没有扩展名，
//    否则首装阶段会被 302 到 /setup，开发外壳永远起不来。
var devInternalPrefixes = []string{"/src/", "/@fs/", "/@deps/", "/@wf/", "/__wf_"}

func (s *Server) Handler() http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        if s.serveDevInternal(w, r) { // portal 或 admin 的 DevServer
            return
        }
        if s.setupNeeded(ctx) && !setupAllowedPath(r.URL.Path) {
            // 原有 setup 门禁
        }
        if strings.HasPrefix(r.URL.Path, "/api/") {
            s.mux.ServeHTTP(w, r) // API 始终留在 Go
            return
        }
        s.handlePage(w, r) // 页面 handler 内再决定 SSR/SPA 并调用 RenderPage
    })
}
```

- **两个前端各一个 DevServer**：portal 挂根路径；admin 挂运行时 `ADMIN_PATH`
  （`dev.WithBasePath(adminBase)`）。`serveDevInternal` 先匹配 admin 前缀，再匹配
  根路径前缀；`/admin/src/...` 归 admin，`/src/...` 归 portal，`/api/...` 谁都不碰。
- **前缀判断要折叠重复斜杠**：`/admin//src/main.ts` 也要交给 admin DevServer，由它
  用带 `/admin` 前缀的 302 规范化；否则会落到 Go 的静态 404。
- **页面路由复用生产分派**：哪些路径 SSR、哪些是 SPA，保持与生产一致
  （`portalSSRPath` 之类）。SSR 页面传 `Props + SSR:true`；SPA 页面传 `Bootstrap`。
- **API 不需要网络代理**。DevServer 与应用在同一个进程、同一个端口，`/api` 请求
  根本不经过 DevServer，浏览器也不存在跨端口请求，所以不需要 Vite 那种
  `server.proxy`。只有把前端单独跑在另一个进程 / 端口时才需要代理；本方案刻意
  避开了这一层。
- **同源校验**：如果应用用 `SITE_ORIGIN` / Referer 做 CSRF 防护，开发端口一变，
  安装时写进数据库的公开地址就会让校验失败。推荐在 dev 构建里让设置层忽略
  `SITE_ORIGIN`（例如 `//go:build dev` 的 `IgnoreSiteOrigin()`，只在内存里置位、
  不写库），让 `RequestOrigin` 回退到请求 Host；生产构建仍读取配置值。否则
  `/api/gallery` 之类的 GET 会得到 `403 MEDIA_ORIGIN`——页面源码没问题，是
  origin 校验在拦截。不想改代码时，也可以在后台把 `SITE_ORIGIN` 改成当前开发
  地址，或让 setup 表单留空 / 填当前开发地址。
- **本地联调 webfront 本身**：在 `webfront` 与业务项目共同的父目录放一个
  `go.work`（`use (./webfront, ./app)`），dev 构建就会用本地 webfront；业务项目的
  `go.mod` 仍固定发布版本，生产 / CI 不读 `go.work`，不会把未发布代码带上线。

> 这套接线的验收点：`/src` 请求有 302 与真实 ESM、Vue 组件 / CSS 改动走 HMR、
> 页面 HTML 的 title / `lang` / body class 与生产一致、`/api` 请求仍由 Go 返回、
> 登录与 setup 流程完全不受影响。

---

## 7. 部署

### 7.1 构建顺序不能反

在含 `web/` 和 `main` 包的应用目录，用 `wf release` 完成发布构建。

```bash
go tool wf release -- -trimpath -ldflags "-s -w" -o app
```

如果有 `web/package-lock.json` 且依赖目录为空，`release` 会先安装依赖。前端构建成功后，它用新产物替换 `web/dist`，保留 `.gitkeep`，再运行 `go build`。静态文件放在 `web/public`，随前端产物一起发布。用 `-out` 时，输出位置相对调用目录，由调用方管理整个目录；应用必须嵌入这个自定义目录，默认 `web/dist` 布局不要传 `-out`。Go 的 `-o` 则相对应用目录。

Go 在加载包时解析 `//go:embed`，且没有自动前置构建钩子。多前端或自定义构建可以分别执行 `wf install`、`wf build`，最后执行 `go build`。

### 7.2 `wf.config.json`：一个配置管好多个前端

多前端项目可以在项目根放一份 `wf.config.json`，把前端列表、各自构建参数和 embed 声明交给 webfront：

```json
{
  "frontends": [
    {
      "dir": "web/portal",
      "mode": "ssr",
      "modules": "wf_modules",
      "embed": { "var": "PortalFS" }
    },
    {
      "dir": "web/admin",
      "mode": "spa",
      "base": "/admin",
      "modules": "wf_modules",
      "embed": { "var": "AdminFS" }
    }
  ]
}
```

`dir` 是前端源码目录（相对项目根）；`out` 省略时取 `<dir>/dist`，`mode` 省略时取 `ssr`，`base` / `split` / `noPublic` 的语义与 `wf build` 同名参数一致。`modules` 省略时自动探测 `wf_modules` / `node_modules`。

`embed.var` 省略时按产物目录名推导（例如 `portal/dist` → `PortalFS`）；`embed.patterns` 省略时自动使用产物目录，显式配置时相对项目根。`patterns` 目前只接受一个项目内目录：不支持 glob、文件路径或项目根 `.`；多个目录请拆成多个 frontend，或直接嵌入共同父目录（此时该父目录就是产物根）。旧配置里的 `embed.package` / `embed.file` 仍可解析，但不再写回源码树。

`go tool wf build` 按配置构建全部前端；`go tool wf release` 接着执行一次 `go build`，并通过 Go 的 `-overlay` 临时注入 embed 声明和硬链接产物。配置模式下由配置决定 `-mode` / `-out` 等前端选项，命令行不需要（也不要）重复传。

`go tool wf sync` 只读取 `wf.config.json`，为声明了 `embed` 的前端创建缺失的 embed 目录和空 `.gitkeep`（`patterns` 省略时取该前端的产物目录）。它不安装依赖、不构建前端、不生成 overlay，适合首次 clone 或 CI 单独准备占位；没有配置时退出 1，配置解析 / 校验失败时退出 2。

应用侧只需保留一个不含 `//go:embed` 的桥接包 `<root>/webassets/webassets.go`，并让 main 包引用它：

```go
// <root>/webassets/webassets.go
package webassets

// 这里不写 //go:embed。wf release 会通过 -overlay 把生成的
// overlay_assets.go 注入同一个包，并在 init 中注册 embed.FS。
```

```go
import (
    _ "example.com/app/webassets"

    webfrontassets "github.com/plunjoin/webfront/webassets"
)

portalDist, err := webfrontassets.Open("web/portal/dist")
adminDist, err := webfrontassets.Open("web/admin/dist")
```

这样 `go run .` / 普通 `go build` 不要求 dist 存在；只有 `go tool wf release .` 会把前端构建结果与临时 overlay 一起打进生产二进制。源码树里不需要提交 `embed.go` 或 `embed_generated.go`。

### 7.3 多阶段 Dockerfile

```dockerfile
FROM golang:1.27-bookworm AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

# 每个前端各自安装依赖（共享目录的坑见 §5.1）
RUN go tool wf install ./web/admin && go tool wf install ./web/portal

# 清掉本地 COPY 进来的旧产物，避免把过期页面/旧 chunk 一起 embed
RUN rm -rf web/admin/dist web/portal/dist

# admin: SPA + /admin 前缀；portal: 动态 SSR
RUN go tool wf build -mode spa -base /admin ./web/admin
RUN go tool wf build ./web/portal

# 动态 SSR 带 goja；纯 SPA / 预渲染去掉 -tags dynamic，镜像更小
RUN CGO_ENABLED=0 GOOS=linux go build -tags dynamic -trimpath -ldflags "-s -w" -o /out/app .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
USER nonroot
ENTRYPOINT ["/app"]
```

注意：

- `package-lock.json` 必须提交；Docker 里不需要 Node（lockfile 已经生成好）。
- CI 如果重新生成 lockfile，才需要 Node 步骤；生成后照常 `wf install`。
- `dist/` 不需要提交，但 `.gitkeep` 要提交，否则 `go build` 在“没跑过 wf build”的环境里会失败。
- `go tool wf` 依赖 `go.mod` 里的 `tool` 指令；`go mod download` 不会删它。
- 使用 `-out` 时注意：它的相对路径是**当前工作目录**，不是 `webDir`。能不用就不用，默认 `<webDir>/dist` 最省心。
- `-tags dynamic` 是**示例工程的约定**（`engine_dynamic.go` 上的 build tag），不是 webfront 的内置开关。你的应用如果用别的方式决定是否 import `jsruntime`，按自己的构建组织即可；要点是生产二进制只 import 需要的包。

### 7.4 纯 SPA / 预渲染的体积

| 构建 | 链接的包 | 大致体积 |
| --- | --- | --- |
| `go build .` + 预渲染 | 核心包 | ~6.9 MB |
| `go build .` + SPA | 核心包 | ~6.9 MB |
| `go build -tags dynamic .` | + jsruntime（goja） | ~15.6 MB |
| `wf dev` / `-tags dev` | + dev 的 `//go:build dev` 文件（esbuild / fsnotify / websocket） | ~11.4 MB |

体积差异来自**有没有 import**，不是运行期开关。生产构建里不要 import `jsruntime`、`compiler`；
`dev` 包本身可以安心 import——轻量文件只有 `Handler` 与选项，重依赖都带 `//go:build dev`。

---

## 8. 从 Vite 迁移：哪些有、哪些没有

| Vite 里的东西 | webfront 对应 | 说明 |
| --- | --- | --- |
| `vite.config.ts` | **没有** | 构建参数走 CLI flags；运行期参数走 `webfront.Config` |
| `resolve.alias` | **内置 `@/ → src/`，并读取 `tsconfig` paths** | 不需要 `vite.config`：默认 `@/foo` 指向 `<web>/src/foo`；`tsconfig.json` / `jsconfig.json` 的 `compilerOptions.paths`（含 `extends` / `references`）在 `wf build` 与 `wf dev` 都生效。`paths` 支持前缀通配（`"@ui/*"`）与精确键；默认目标必须在项目根内，共享父目录可用 `dev.WithAliasRoot` / `compiler.BuildProfile.AliasRoot` 放行，`wf dev` 通过 import map + `/@fs/` 提供 |
| `define` / `import.meta.env` | 仅 `process.env.NODE_ENV` | 没有 `.env` 注入；运行期配置用 `Props` 或后端注入 |
| `public/` | **构建复制 + dev 托管** | `wf build` 结束时把 `<web>/public/**` 原样复制进 `dist/`（`-no-public` 关闭；同名文件以 public 为准，`//go:embed` 会一起带上）。`dev.DevServer` 对未命中的路由回退到 `<root>/public/`，`dev.WithPublicDir` 可改目录或关闭 |
| PostCSS / Tailwind | **没有内置管线** | 先用 Tailwind CLI / PostCSS 生成 `.css`，再当普通 CSS import |
| 任意 Vite / Rollup 插件 | **不支持** | 内置的只有 Vue SFC 编译、store 解析、CSS 提取 |
| `server.proxy` | **没有** | API 由同一个 Go 服务提供；前端用相对路径请求 |
| `build.outDir` | `-out` / `Config.DistDir` | `-out` 相对当前工作目录 |
| `build.assetsDir` | 固定 `assets/` | 产物布局见 [API 契约 §8](API.md) |
| `base` | `-base` + `Config.BasePath` | 两边必须一致 |
| HMR | `wf dev` + `dev.Handler` 挂载的 DevServer | 不是 Vite 的 HMR 协议，体验类似 |
| `entry-server` | `src/entry-server.*` 导出 `render` | 约定不同，见 §1.3 |
| `import.meta.glob` | **没有这个 API** | 改成显式 import 列表 |
| 动态 `import()` | 仅有限支持 | 表达式能被静态分析时（如模板字符串 glob）esbuild 会打包匹配文件；完全动态的表达式可能保留到运行期。不要依赖 Vite 的 glob 语义 |
| TypeScript 类型检查 | **不做** | esbuild 只剥类型；需要时自己跑 `tsc --noEmit` |

`tsconfig.json` 值得保留：IDE 和 `tsc --noEmit` 靠它做类型检查；`paths` 里的别名会被 `wf build` 和 `wf dev` 同时识别（`wf dev` 在启动时读取，改完 `tsconfig` 需重启）。即使没有 tsconfig，`@/` 也默认指向 `src/`，所以从 Vue CLI / Nuxt / 常见 Vite 模板迁过来的 `@/components/Foo` 可以直接用。别名目标默认必须位于项目根内；如果 `paths` 指向 `../shared`，开发态用 `dev.WithAliasRoot("..")` 把边界扩到共同父目录，自定义生产构建用 `compiler.BuildProfile{AliasRoot: ".."}`（`BuildSSRWithOptions` 与 `BuildClient*WithOptions` 都接受该字段）；CLI `wf build` 目前没有 aliasRoot 参数，需要自定义构建脚本调用这些接口。边界外仍拒绝。`wf dev` 只从 `src/` 与别名指向的允许路径读文件。类型检查本身不由 `wf build` 执行，需要单独跑 `tsc --noEmit`。

---

## 9. 和 Go 路由 / 中间件的边界

### 9.1 挂载顺序

```go
mux.Handle("/api/", apiHandler)        // 最长前缀，优先
mux.Handle("/assets/", eng.StaticHandler())
mux.Handle("/", eng)                   // 兜底
```

`http.ServeMux` 按最长前缀匹配，与注册顺序无关。Gin 用 `r.NoRoute(gin.WrapH(eng))` 做兜底即可；引擎内部已经把 Gin 预设的 404 覆盖成 200（命中页面时）。

### 9.2 鉴权与 per-request 数据

```go
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
	user, ok := auth(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	_ = eng.Render(w, r, webfront.Page{
		URL:   r.URL.Path,
		Props: map[string]any{"user": user, "title": "工作台"},
	})
})
```

SSR 不是“把 Go 的 session 塞进前端”——`Props` 必须是可 JSON 序列化的普通数据；不要把 `*http.Request`、数据库连接、函数传进去。

### 9.3 静态资源不要走业务中间件

`eng.StaticHandler()` 自己处理 ETag / gzip / 304。如果外面再包一层日志或鉴权中间件，304 仍能工作，但注意不要重复设置 `Content-Type` / `Content-Length`。

---

## 10. 排错（按现象查）

| 现象 | 最可能的原因 | 处理 |
| --- | --- | --- |
| `go build` 报 `pattern all:web/dist: no matching files found` | `dist` 为空或被 gitignore 后没占位 | `mkdir -p web/dist && touch web/dist/.gitkeep`，并用 `//go:embed all:web/dist` |
| 嵌入后所有页面 / 资源 404 或空白 | `DistDir` 没对齐 `EmbedFS` 根 | `//go:embed all:web/dist` → `DistDir: "web/dist"`；embed 在 `web/` 里嵌 `admin/dist` → `DistDir: "admin/dist"` |
| SPA 首页正常，刷新 `/users` 404 | 用 `eng.Render` 做 fallback | SPA 用 `eng.ServeHTTP`（`mux.Handle("/", eng)`）或子路径 `eng.SPAHandler()`，不要用 `Render` |
| SSR 正常，`/app/*` 却 404 | SPA 子路径没挂 handler | `mux.Handle("/app/", eng.SPAHandler())`，见 §5.6 |
| 只建了 SPA，刷新却进了预渲染页 | `dist` 里残留旧 `pages/` | 重新 `wf build`（默认 `web/dist` 会清理），或手动删 `dist/pages` |
| `Render` 返回 err，自己写的 fallback 没生效 / 页面尾部多一段 | `Render` 失败时已经写了 500 | 改用 `eng.RenderHTML`，自己写响应 |
| `routes.json` 有内容，但 `dist/pages/` 是空的 | 字段写成了 `"url"` | 改成 `"path"`；空 `path` 会被静默跳过 |
| 预渲染站点除 `routes.json` 里的路径外全部 404 | 静态模式没有自动 SPA fallback | 补路由，或把该子路径挂到 `eng.SPAHandler()`，或改用 SPA / 动态 SSR |
| 子路径部署后 JS/CSS 404 | `-base` 和 `Config.BasePath` 不一致 | 两边用同一个前缀；前端路由仍写不含前缀的路径 |
| 资源路径写错，浏览器报 MIME / 语法错误而不是 404 | SPA 对未命中路径统一回 `index.html`（200 HTML） | 看响应的 `Content-Type`；核对 `-base` 与文件名 |
| `go run .../cmd/wf` 报 `missing go.sum entry` | 只 `go get` 了库，没登记 CLI 依赖 | `go get -tool .../cmd/wf`，或 `go install`，或 `tools/wf` 包一层 |
| `jsruntime.New` 报读不到 `ssr.js` | `wf build -mode spa` 或没有 `entry-server` | 去掉 `-mode spa`，补 `src/entry-server.tsx`，重新 build |
| `wf build` 报“找不到客户端入口” | 入口不在 `src/` 下，或文件名不匹配 | 用 `entry-client.*` / `main.*`，见 §1.2 |
| 新克隆跑 `go test ./...` 在 `webui` 测试上失败 | 测试依赖 `dist`，但产物没构建 | CI 先 `wf build`；或给测试加 build tag 隔离 |
| Docker 镜像里还是旧页面 | 层缓存 / `go build` 早于 `wf build` | 保证顺序；`COPY` 前端源码后再 build；必要时 `--no-cache` |
| 动态 SSR 首屏没样式 | `assets/client.css` 不在 `EmbedFS` / `DistDir` 下 | 看 `dist/assets/client.css` 是否存在；存在才会自动注入 `<link>` |
| `Page.Head.Title` 不生效 | `entry-server` 已经返回了 `<title>` | 库只在 head 片段没有 `<title>` 时补；删掉入口里的 title 或用 `Head` |
| SSR 报 `render timeout` | 单次渲染超过 5s | 优化查询 / 缩小 props；`jsruntime.NewWithTimeout` 调整 |
| SSR 报语法错误 `async function*` / `Intl` | goja 不支持部分 ES 特性 | 避免这些语法；SSR 产物已降到 ES2017 |
| Gin `NoRoute` 返回内容正确但状态码 404 | 自己包了一层处理器，没覆盖预设状态 | 命中后显式 `WriteHeader(200)`；直接用 `gin.WrapH(eng)` 时引擎已处理 |
| 改 `.go` 后 `wf dev` 没重启 | `rootDir` 指错 / `-watch` 指错 / 改的是 `_test.go` | 在 `main.go` 所在目录跑；`_test.go` 被有意忽略 |
| 开发页能开，但 `/src/main.ts` 被 302 到 `/setup` 或回 HTML | dev 内部路由接在 setup 门禁之后 | `/src/`、`/@fs/`、`/@deps/`、`/@wf/`、`/__wf_` 必须在 setup 门禁前分派给 DevServer，见 §6.4 |
| `/admin/src/...` 404，或模块 URL 少了 `/admin` 前缀 | admin 没传 `WithBasePath(ADMIN_PATH)` / 前缀判断没剥挂载前缀 | 用运行时 `ADMIN_PATH` 建 DevServer，并按同前缀分派；重复斜杠先折叠 |
| 开发态 `/api/...` 返回 403 `MEDIA_ORIGIN` | 数据库里的 `SITE_ORIGIN` 是另一个端口，Referer / Origin 不匹配 | dev 构建里忽略 `SITE_ORIGIN`（`IgnoreSiteOrigin()`，回退请求 Host）；否则在后台改成当前开发地址 |
| 开发态 SSR 页面报 hydration mismatch | 随机 id 让两端不一致；或 `Teleport` 在服务端不输出子节点而客户端会输出 | id 改用确定性的 `useId()`；给 `Teleport` 加与服务端一致的 `v-if`，按需挂载；这是组件问题，生产 SSR 同样存在 |
| `DevServer.SSRStatus()` 一直 `rendererReady:false` | SSR bundle 编译失败 / `entry` 路径错 / 没配 `WithSSR` | 看终端 `[SSR] build failed` 或 `lastError`；`entry` 相对前端 root，且 factory 必须非 nil |
| 共享 `wf_modules` 后某个前端解析不到包 | 最后一次 `install` 覆盖了 `manifest.json` | 每个前端独立依赖目录，或合并成一个 lockfile 只 install 一次 |
| 删掉某条路由后旧页面还在 | `wf build` 只清理固定产物（`ssr.js` / `pages/` 等），不清理旧 chunk / 自定义文件 | 发布构建前 `rm -rf web/dist`，或先清空产物目录 |

---

## 11. 最小检查清单

上线前过一遍：

- [ ] `web/package-lock.json` 已提交，`wf install` 能在干净环境跑通
- [ ] `web/dist/.gitkeep` 已提交，`go build` 在前端构建前也不会因 embed 失败
- [ ] `wf build` 在 `go build` 之前执行（本地脚本 / Dockerfile / CI 都是）
- [ ] `-base` 与 `Config.BasePath` 一致（如果挂在子路径）
- [ ] SPA 用 `ServeHTTP` / `SPAHandler` 做 fallback，没有误用 `Render`
- [ ] 混合部署时，SPA 子路径挂在 `SPAHandler()` 上；SSR 失败不会被静默降级成 SPA
- [ ] 需要自定义错误页时用 `RenderHTML`，没有在 `Render` 返回 err 后再写响应
- [ ] `routes.json` 用的是 `path`，且 `dist/pages/` 里能看到对应文件
- [ ] 生产构建没有 import `jsruntime` / `compiler`（除非确实要动态 SSR）；`dev` 可以 import，重依赖都带 `//go:build dev`
- [ ] 每个前端的依赖目录独立，或共享目录只由一个 lockfile 驱动
- [ ] 发布构建清空了 `dist/`，没有残留旧路由 / 旧 chunk（`wf build` 会清理它自己的固定产物）
- [ ] dev 内部路由（`/src/`、`/@fs/`、`/@deps/`、`/@wf/`、`/__wf_`）先于 setup 门禁 / 鉴权分派
- [ ] admin 的 DevServer `WithBasePath` 与运行时 `ADMIN_PATH` 一致，模块前缀判断先剥挂载前缀
- [ ] 使用开发态 SSR 时 entry 与 factory 同时配置，`SSRStatus().RendererReady` 为 true
- [ ] dev 构建忽略数据库里的 `SITE_ORIGIN`（回退请求 Host），换端口不会被同源校验误伤
