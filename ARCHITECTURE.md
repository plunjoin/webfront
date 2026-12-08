# webfront 架构设计文档

> 一个 100% 纯 Go 编写、可嵌入任意 `net/http` / Gin 路由的前端编译器与 SSR 运行时库（配极薄 CLI），单仓库同进程搞定 SPA、SSR、SSG 与 Islands 孤岛架构。对标并替代 Vite + Astro，完全摒弃 Node.js。
>
> **状态：v0.1.10 已实现并验证**（v0.1.9 已发布；v0.1.10 新增 `wf.config.json` 多前端构建、`wf build` / `wf release` 配置模式、临时 `-overlay` 注入 embed 与 `webassets` 桥接、`wf sync`、共享别名根，以及 `go run .` 按 lockfile 自动安装依赖）。最后更新：2026-12-09。
> 验证环境：Go 1.27.0 / windows-amd64，全部 `CGO_ENABLED=0`。
> 本文档描述的是**代码里真实存在的实现**，所有体积、字节数均为实测值；与草案不一致之处见 §0。

---

## 0. 与设计草案（v0）的差异速览

| 维度 | 草案 v0 | 现状 v0.1.10 |
| --- | --- | --- |
| 包结构 | 单包 `pkg` | **按需付费**（`webfront` / `compiler` / `jsruntime` / `dev` / `module` / `adapter` / `cli` / `cmd/wf`，适配器实现单独成包） |
| JS 引擎 | go-quickjs 双后端 | **单一 goja**（+9.5MB）；完整 ES2023 引擎已从代码移除，仅作文档备选（§5.6） |
| 渲染时机 | 仅运行期 | **运行期动态 SSR** 或 **构建期预渲染（SSG）**，后者运行期零引擎 |
| `Config.SSRBundle` | 有此字段 | **已删除**，改为注入 `Renderer` 接口实现（解耦引擎与引擎二进制） |
| 客户端产物 | 单文件 IIFE | **ESM 入口 + vendor chunk**（Vite 式代码分割），IIFE 作降级 |
| 依赖安装布局 | `node_modules` 平铺 | **`.store/<name>@<ver>/` 版本化 store**（唯一布局，多版本共存） |
| 安装器 API | `InstallFromLock` / `InstallFromLockDir` | 合并为 `InstallStore` |
| 框架适配 | 库内置 `WrapGin`（硬依赖 gin） | **移除**，`Engine` 即 `http.Handler`，使用者一行 `gin.WrapH`（§3.6） |
| 体积 | 未评估 | 三档实测：**6.89 / 15.62 / 11.36 MB**（另：备选引擎形态 33.14 MB，代码已移除） |
| dev 下的 `.vue` | 计划支持 | **已支持**（SFC 编译、`<style>` 提取、组件级 HMR：模板/样式改动保留组件状态，脚本改动才重建实例，见 §7.1 / §7.2） |

---

## 1. 顶层定位与硬约束

### 1.1 一句话定义

一个纯 Go 的前端**编译器 + SSR 运行时**库，单仓库同进程搞定 SPA / SSR / SSG / Islands，开发热重载、生产内嵌单二进制，**全链路零 Node、零 CGO**。

### 1.2 三大铁律（不可妥协，已实测）

| 铁律 | 含义 | 实测证据 |
| --- | --- | --- |
| **零 Node.js 进程** | 编译 `.tsx`/`.vue`、打包、SSR 渲染、装依赖，全链路无 `node` | 全部产物由 `esbuild` Go API + 内嵌 JS 引擎产生；`wf install` 直连 npm registry |
| **零 CGO** | `CGO_ENABLED=0` 可构建，任意平台交叉编译 | 四个直接依赖（esbuild / goja / fsnotify / gorilla-websocket）`go list -f '{{.CgoFiles}}'` 均为 `[]` |
| **单进程单二进制** | 开发态前端 DevServer 与业务同进程；生产态产物 `//go:embed` 进可执行文件 | `_examples/basic` 构建出的单文件 6.89MB，磁盘上无需 `web/dist` 即可服务 |

### 1.3 第四条原则（v0.0.1 新增）：按需付费（pay-as-you-go）

草案只说了"单二进制"，但没说**单个二进制里该装什么**。实测发现 JS 引擎占 9.5MB（完整 ES2023 引擎要 26.4MB）、esbuild 占 4.4MB；再顺手 import 一个 Web 框架（Gin 就是 6.5MB）——它们对"只想托管一个预渲染页面"的用户全是死重量。

因此引入硬性分层规则：

> **核心包 `webfront` 只允许 import 标准库。** 任何重依赖（esbuild、JS 引擎、fsnotify、websocket）必须落在独立子包里，由使用者按需 import，由 Go linker 决定链不链进去。
>
> **推论：库不依赖任何 Web 框架。** 框架适配是使用者侧的一行代码（`gin.WrapH` 等），不该写进库的 `go.mod`——否则所有 Echo / Chi / 原生 `net/http` 用户都要为 Gin 的 30 多个间接依赖买单。

这条规则可机械校验（`go list -f '{{join .Imports " "}}' .` 的输出里只有 stdlib），也是"同一份代码能打出 6.89MB 和 15.62MB 两种二进制"的根本原因。

### 1.4 成品形态：Go 包 + 极薄 CLI

- **Go 核心库**：实现标准库 `http.Handler`，可挂到任意框架（Gin / Echo / Chi / 原生 `net/http`），接入代码都是一行。
- **极薄 CLI（`cli` + `cmd/wf`）**：仅构建期使用（`wf build` / `wf install`），不参与运行期，因此不违反"单进程/不跑俩 service"。逻辑在可导入的 `cli` 包里（`cli.Run(args) int`），`cmd/wf` 只是 `os.Exit(cli.Run(...))`——这样第三方项目既能 `go get -tool .../cmd/wf`，也能在自己的 `tools/` 里固定一个同版本入口。

> 不做"完整 Web 框架"，也不绑定某个框架。用户已有自己的路由，库只补前端短板；框架级约定（文件路由等）可日后在包之上叠加。

### 1.5 最小形态：React/Vue 当 Go 的模板引擎（v0.1.2 新增）

SPA / SSR / SSG 三种常规形态都以"一个页面一个 URL"为默认假设。但对很多 Go 服务来说，真实诉求更接近 `html/template`：

> Go handler 拿到数据 → 交给一个组件渲染 → 返回 HTML 字符串。不要 hydration，不要客户端路由，不要 `routes.json`。

这条路被收敛成一个独立构建模式 `wf build -mode template`，它只做一件事：把 `entry-server` 打成 `ssr.js`，**不要求客户端入口**，不产 `index.html` / `assets` / `pages`。运行期用 `jsruntime.New` 建池，再调：

```go
eng.RenderTemplate("Home", HomeData{Title: "首页"})            // → string
eng.RenderTemplateTo(w, r, "Home", HomeData{Title: "首页"})    // → 直接写响应
```

数据可以是任意 struct / map，引擎用 `encoding/json` 转成 Props（`json` tag 生效），JS 侧就是普通的 `render(name, props)`。模板名沿用 `Renderer` 接口的第一个参数（即 URL 槽位），因此**不需要给 Renderer 加新方法**，goja 池、超时、错误页全部复用现有链路。

这条路径把"前端工程"降级为"模板资源"：没有客户端 bundle，产物体积只有一个 `ssr.js`，但代价是页面没有交互（点击、表单提交都要回到 Go）。它和 SPA/SSR 不是替代关系，而是同一个 `Renderer` 契约下的第四种用法。

---

## 2. 仓库分层与依赖图

### 2.1 目录结构

```
webfront/
├── webfront.go          核心：Config / Engine / Renderer / HTML 拼装   ← 仅 stdlib
├── static.go            核心：StaticHandler（gzip 预压缩 + sha1 ETag + 304）
├── compiler/            构建期：esbuild 打包 / SFC / store / SSG 预渲染
│   ├── bundler.go         BuildSSRWith · BuildClientWith · BuildClientSplit（*WithOptions 变体）
│   ├── buildprofile.go    BuildProfile：Mode / Define / Target / SourceMap / Loaders / PublicPath
│   ├── engine.go          New()：构建 SSR 后起引擎（单机自编译场景）
│   ├── prerender.go       ReadRoutes · Prerender · PageFile
│   ├── install.go         InstallStore（lockfile 驱动的纯 Go 安装器）
│   ├── store.go           版本化 store 解析（manifest.json）
│   ├── alias.go           导入别名（@/、tsconfig paths）+ 源码路径补全
│   ├── vue.go             @vue/compiler-sfc 的 esbuild 插件
│   └── preprocess.go      <style lang="scss|sass|less"> 的纯 Go 预处理器
├── module/              框架无关的模块身份与图（stdlib）
│   ├── id.go              canonical ID：项目根相对 / realpath / Windows 小写比较
│   └── graph.go           Node{ID,URL,Version,Hash,SelfAccept,HMRKind,Imports,Importers} + 反向索引
├── adapter/              框架适配器 seam（stdlib）：扩展名 / self-accept / HMR kind
│   └── vue/              默认 Vue SFC 适配器
├── jsruntime/           运行期：JS 引擎池（goja）
│   ├── goja.go            Pool + 宿主 shim + 微任务收口
│   └── quote.go           JS 字符串字面量转义
├── dev/                 开发态接线：Handler 无 tag；DevServer 本体带 dev tag
│   ├── handler.go        Handler：普通构建返回 fallback，-tags dev 返回 DevServer
│   ├── handler_prod.go   //go:build !dev：只做 fallback 透传（纯标准库）
│   ├── handler_dev.go    //go:build dev：启动 DevServer
│   ├── dev.go            DevServer：按需转译 / 模块图 / @deps / 静态资源 / WebSocket（//go:build dev）
│   ├── hmr.go            HMR v2：connected / batch / 边界冒泡 / prune
│   ├── runtime.go        /@wf/client · /@wf/boot · /@wf/overlay.js
│   └── supervise/        wf dev：进程级热重载（重编译 + 换进程 + 探活）
├── cli/                 CLI 逻辑（可导入：cli.Run 返回退出码，不 os.Exit）
├── cmd/wf/              极薄入口：os.Exit(cli.Run(os.Args[1:]))
├── _examples/basic/     四形态示例（build tag + 产物切换）+ 前端工程 web/
                         （`_` 前缀：Go 工具链跳过，`go build ./...` 不受示例影响）
├── go.mod / go.sum      4 个直接依赖，全部纯 Go
└── .gitignore           dist/ · wf_modules/ · *.exe 不入库（可再生产物）
```

**入库的只有源码**：整个仓库约 160KB。`web/dist`（`wf build` 产物）、`web/wf_modules`（`wf install` 拉下的依赖 store）、`*.exe` 全在 `.gitignore` 里——它们跑两条命令就能重建，进版本库只会让 clone 变慢、diff 变脏。`dist/` 里保留一个 `.gitkeep`，让 `go build` 在没有产物时也能通过（否则 `//go:embed all:web/dist` 会直接报 `no matching files found`，整个仓库的 `go build ./...` 都会挂）。

### 2.2 依赖方向（严格单向，无环）

```
cmd/wf ──→ cli ──→ compiler ──┬─→ webfront                    (stdlib only)
                              └─→ jsruntime ──→ goja

_examples/basic ─┬─→ webfront                                (始终)
                 ├─→ jsruntime                               (仅 -tags dynamic)
                 └─→ dev ──→ esbuild / fsnotify / websocket  (仅 -tags dev)
```

三个关键点：

1. **`webfront` 绝不 import `compiler`**——否则 esbuild（+4.35MB）会被无条件链进每个生产二进制。
2. **库的 4 个直接依赖全部藏在子包里**，`import "github.com/plunjoin/webfront"` 本身只带 stdlib，链接成本 ≈ 1.2MB。
3. **没有 `ginadapter` 这类框架适配包**——`Engine` 就是 `http.Handler`，框架桥接由使用者一行完成（§3.6）。

### 2.3 各包链接成本（隔离实测，均为 `-ldflags "-s -w"` 文件体积差值）

| 增量项 | 体积 | 何时付出 |
| --- | --- | --- |
| 空壳 `net/http` 基线 | 5.72 MB | 恒定（Go 运行时 + 网络栈） |
| `webfront` 核心 + 嵌入产物 | +1.17 MB | 恒定（其中前端产物 0.27MB） |
| `esbuild`（Transform 真实调用） | +4.35 MB | 仅 `dev` / `wf` CLI |
| 任何 Web 框架（以 Gin 为例） | +6.53 MB | **库不付这个成本**；用户自己 import 才付 |
| `goja` | **+9.46 MB** | 仅 `-tags dynamic` |

> 完整 ES2023 引擎（备选方案）的评估值为 +26.38 MB，当前代码未接入，见 §5.6。

> 测量方法：构造最小可执行文件，逐一加入依赖并真实调用（不能只写 `_ = api.Build`——Go 编译器会把它优化掉，导致低估 4MB）。符号表求和不可用于体积归因：`crypto/internal/fips140/drbg.memory` 一个符号就报 32MB（BSS，不占文件空间）。

---

## 3. 运行时核心（package webfront）

### 3.1 Config（实际字段）

```go
type Config struct {
    RootDir     string // 前端工作目录，默认 "./web"
    BasePath    string // 路由挂载前缀，默认 "/"
    Mode        Mode   // 可选；零值自动识别（Renderer → pages/ → index.html）
    Dev         bool   // true: SSR 错误页显示 goja 栈（HMR 由 dev.Handler 挂载的 DevServer 提供）
    EmbedFS     fs.FS  // 生产环境嵌入的文件系统（//go:embed）
    DistDir     string // 生产产物在 EmbedFS 中的子路径，默认 "dist"
    ServerEntry string // 默认探测 src/entry-server.(tsx|ts)
    ModulesDir  string // 依赖目录名，默认 "node_modules"（可改 "wf_modules"）

    // Renderer 动态渲染器。nil → 不链接 JS 引擎：
    // 有 pages/ 就按 URL 取预渲染页，只有 index.html 就自动成为 SPA。
    Renderer Renderer

    // ClientScript 注入页面的客户端脚本路径，默认 "<BasePath>/assets/client.js"
    // （仅当 EmbedFS 里存在该文件时）。
    // 设为 "-" 关闭注入（纯静态、无需 hydration 的页面）。
    ClientScript string
}
```

`SSRBundle []byte` 字段**已删除**。原因：它把"引擎"和"引擎要执行的代码"耦合进 Config，导致核心包必须认识 SSR 产物格式；改成接口后，核心包对"HTML 从哪来"完全无知。

### 3.2 Renderer 接口：引擎与引擎二进制的解耦点

```go
type Renderer interface {
    RenderHTML(url string, propsJSON []byte) (html, head string, err error)
    Close() error
}
```

这一个接口带来三个能力：

1. **静态部署不链接引擎**——`Renderer` 为 nil，`jsruntime` 包整体不进入编译单元；没有引擎时是预渲染还是 SPA，由产物决定（见 §3.2.1）；
2. **引擎可替换**——任何引擎只要实现它就能接进来（当前是 goja），上层代码零改动；
3. **预渲染复用同一套代码**——`wf build -prerender` 在构建期构造一个临时 `Renderer` 跑一遍，与运行期走完全相同的 `assemble` 路径，因此产物逐字节一致（见 §11）。

### 3.2.1 零配置模式解析与 SPA 共存

`Config.Mode` 不再是必填项。`New` 按能力解析一次，结果存在 `Engine.mode`，启动后可通过 `Mode()` 观察：

```
resolveMode(explicit, renderer, clientFS):
  explicit != ""              → 显式值（永远优先）
  renderer != nil             → ModeSSR   （动态 SSR）
  pages/**.html 存在          → ModeSSR   （预渲染 / 静态）
  index.html 存在             → ModeSPA
  都没有                      → ModeSSR   （请求期 404，不提前报错）
```

这条规则让**同一份代码、同一份 dist** 通过"有没有 Renderer"切换 SSR/SPA，而不用改配置。它刻意不做的两件事：

- **不按路由猜**：SSR 渲染失败或预渲染 404 不会自动回 SPA 外壳——那会把构建遗漏藏成 200；
- **不引入新枚举**：静态仍是 `ModeSSR + Renderer == nil`，SPA 是 `ModeSPA`，`Mode()` 负责把解析结果显式化。

"同时支持 SSR 和 SPA"由 `Engine.SPAHandler()` 提供：它复用 `serveSPA` 的文件直出 + `index.html` fallback，与 `Mode` / `Renderer` 无关。调用方在自己的路由表里把某个子路径挂上去（`mux.Handle("/app/", eng.SPAHandler())`），SSR 仍是默认 handler。库不感知业务路由，只提供一个可组合的 `http.Handler`。

自动解析的代价是运行期形态依赖 dist 内容。`wf build` 会在成功后清理本次不再产出的 `ssr.js` / `pages/`（预渲染 0 个页面也算未产出；template 模式还清 `index.html` / `assets/`），避免上一次构建的产物把解析带偏。清理只在前端工程内部的输出目录执行，`-out` 指到工程根或工程外时跳过；手动塞进 dist 的文件仍需自己清理，或用显式 `Mode` 钉死。

### 3.3 渲染流水线

```
Render(w, r, Page)
  ├─ renderer != nil → RenderHTML(url, page)
  │     ├─ json.Marshal(props) → propsJSON
  │     ├─ renderer.RenderHTML(url, propsJSON) → (html, head)
  │     └─ assemble(head, html, props)
  └─ renderer == nil → servePrerendered(w, r, url)
```

`assemble` 负责拼装完整文档，且**XSS 防护在这一层统一做**：

```go
dataJSON, _ := json.Marshal(props)   // 默认把 < > & 转成 \u003c 等，防 </script> 注入
doc := "<!doctype html><html" + htmlAttrs + "><head>" + head + page.HeadHTML +
    `<script id="__WF_DATA__" type="application/json">` + string(dataJSON) + `</script>` +
    "</head><body" + bodyAttrs + ">" + html + "</body></html>"
```

`Page.HTMLAttrs` / `BodyAttrs` / `HeadHTML` 是调用方原样提供的片段，由调用方负责转义；
`assemble` 只补前导空格，不会二次转义。`Engine.SetRenderer` 允许开发期原子热换
`Renderer`：渲染在 `rendererMu.RLock()` 内完成，换池持写锁，旧实例在所有在途渲染
结束、解锁之后才 `Close()`。

客户端脚本统一用 `<script type="module">`：代码分割产物是 ESM，模块脚本天然 defer 不阻塞解析；未拆分的 IIFE 在模块里同样可执行，两种产物共用同一标签。

### 3.4 静态资源服务（static.go）

生产态资源在编译期就固定，故采取"首次读、永久缓存、预压缩、强校验"策略：

| 机制 | 实现 | 效果 |
| --- | --- | --- |
| 内存缓存 | `sync.Map[name]*staticAsset` | 磁盘/embed 只读一次 |
| gzip 预压缩 | 首次加载时 `gzip.BestCompression` 生成副本常驻 | 省 CPU，不用每请求压 |
| 压缩阈值 | 小于 1024B 不压（gzip 头尾约 18B，小文件反而变大） | — |
| 强 ETag | 内容 `sha1` 前 8 字节 hex | 内容变则 ETag 必变，可长缓存 |
| 条件请求 | `If-None-Match` 命中 → 304 | 二次访问 0 字节传输 |
| `Vary` | 有 gzip 副本时回 `Vary: Accept-Encoding` | 防中间缓存串味 |

### 3.5 预渲染页面路由（静态模式）

`Renderer == nil` 且 dist 里存在 `pages/**.html` 时，自动解析为静态模式；`servePrerendered` 的映射规则与 `compiler.PageFile` 严格对称：

| URL | 候选文件 |
| --- | --- |
| `/` | `pages/index.html` |
| `/about` | `pages/about.html` → `pages/about/index.html` |
| `/a/b` | `pages/a/b.html` → `pages/a/b/index.html` |

命中即返回（带 ETag + `max-age=60`），全不命中返回 404 并明确提示"预渲染产物里没有这个路由"——不静默 fallback 到首页，避免掩盖构建遗漏。

### 3.6 框架接入：库不依赖任何框架

`Engine` 就是一个 `http.Handler`，所以接入不需要库提供适配器——各框架自己都有现成的 `http.Handler` 桥：

```go
// 原生 net/http
mux := http.NewServeMux()
mux.Handle("/assets/", eng.StaticHandler())
mux.Handle("/", eng)

// 同一 engine 混合：/app/ 子路径走纯客户端 SPA
mux.Handle("/app/", eng.SPAHandler())

// Gin（gin.WrapH 是 gin 自带的，不需要 webfront 提供）
r := gin.New()
r.GET("/assets/*filepath", gin.WrapH(eng.StaticHandler()))
r.NoRoute(gin.WrapH(eng))          // 兜底接管未匹配路由

// Echo
e.GET("/*", echo.WrapHandler(eng))

// Chi
r.Handle("/assets/*", eng.StaticHandler())
r.Handle("/*", eng)
```

**为什么库不内置 Gin 适配器**：那 4 行代码会让 `go.mod` 硬依赖 Gin——连带 `sonic`、`quic-go`、`protobuf`、`validator` 等 30 多个间接依赖进入每个使用者的模块图，即使他们用的是 Echo 或原生 `net/http`。适配器应该是使用者的 4 行，不是库的 30 个依赖。

> 实测：移除 Gin 适配层后，`go.mod` 的间接依赖从 **32 个降到 5 个**，`go.sum` 从 **106 行降到 23 行**。

---

## 4. 编译器（package compiler）

### 4.1 构建产物三件套

`wf build` 一次产出：

| 产物 | 体积（React 示例） | 用途 |
| --- | --- | --- |
| `dist/ssr.js` | 132,669 B | SSR bundle，IIFE，挂 `globalThis.__WF_APP__ = { render }` |
| `dist/assets/client.js` + `dist/assets/chunks/*.js` | 816 B + 141,787 B | 浏览器 hydration |
| `dist/pages/*.html` | 479 B / 483 B | 可选，预渲染页面 |
| `dist/index.html` | 175 B | SPA 回退 / 静态托管 |
| `dist/<public>/*` | 原样 | 可选，`public/` 里的静态资源（构建最后复制，同名以 public 为准；`-no-public` 关闭） |

### 4.2 SSR 构建：`Target: ES2017` 的降级策略

```go
Target: api.ES2017,
```

SSR 产物不是给浏览器跑的，是给**我们的 JS 引擎**跑的。goja 不支持 async generator、逻辑赋值等新语法，但 esbuild 能把它们编译成 ES2017 等价代码。这一行让"引擎不必追新语法"，代价是 `ssr.js` 增大 **0.5%**。

客户端产物**不降级**（浏览器原生支持，没必要为老语法付费）。

### 4.3 客户端构建：三层压缩

```go
MinifyWhitespace:  true,
MinifyIdentifiers: true,
MinifySyntax:      true,
```

| 阶段 | 体积 | 说明 |
| --- | --- | --- |
| 原始（未压缩） | 258,323 B | React 18 单页 |
| minify 后 | 142,541 B | −44.8% |
| gzip 后（线上传输） | 45,634 B | 相对原始 −82.3% |

> 注意 `api.BuildOptions` 没有 `Minify bool` 总开关，必须分别置三个 `Minify*`。

### 4.4 代码分割：两遍构建复刻 Vite vendor chunk

esbuild 的 `Splitting` 只在 ESM 下生效，且**没有 `manualChunks`**，只按"模块被几个入口共享"自动切分。直接开 `Splitting` 对单入口应用等于没拆。于是用两遍构建复刻 Vite 的行为：

```
第 1 遍（探路） 普通构建 + Metafile:true
   ↓ 从 metafile 的 outputs[].inputs[] 反推"客户端真实用到的包"
   ↓ pkgFromStorePath: <md>/.store/@vue+runtime-dom@3.5.13/... → "@vue/runtime-dom"
   ↓ filterRootDeps: 只留 store manifest 里的根依赖
第 2 遍（正式） 两个入口一起构建
   入口 A = src/entry-client.tsx
   入口 B = "wf:vendor"（虚拟入口，仅 `import "pkg"` 一遍，本身没人加载）
   ↓ 共享依赖被提升成 chunks/<name>-<hash>.js，业务代码留在 client.js
```

三个必须踩过的坑（都已修）：

1. **虚拟入口的裸导入解析失败** → `OnLoadResult` 必须带 `ResolveDir`，否则 esbuild 不知道从哪个目录找包。
2. **传递依赖写进虚拟入口导致 `Could not resolve "scheduler"`** → 只保留 `manifest.Root` 里登记的根依赖；`scheduler` 由 `react-dom` 自己带进来。
3. **产物误写到 `web/web/dist`** → `Outdir` 是相对 `AbsWorkingDir` 的，CLI 必须传 `"dist/assets"` 而非绝对路径。

产物与收益：

```
dist/assets/client.js                    817 B     ← 业务代码 + 静态 import（小于 1KB，运行期不 gzip）
dist/assets/chunks/chunk-OQ6JHRQW.js 141,787 B     ← React/ReactDOM（content hash）
HTTP 实际传输（Accept-Encoding: gzip）  817 + 45,279 = 46,096 B
```

体积与单文件方案基本持平（142,604 vs 142,541），**收益在缓存粒度**：改业务代码时 vendor chunk 的 hash 不变，老用户只重下 817B 的入口。

入口与 chunk 的符号对齐已验证：chunk 侧 `export{Rn as a, ...}` 与入口侧 `import{a as l, ...}` 一一对应。

> `vendor.js` / `wf_vendor.js` 这两个锚点产物会被过滤掉不落盘——它只是"把依赖逼成独立 chunk"的工具，没人 import 它。

### 4.5 Vue SFC 编译插件与样式系统（vue.go）

在纯 Go 环境下驱动 `@vue/compiler-sfc`，将 `.vue` 文件无缝编译为标准 ESM 模块：
- **字节码预编译与常驻 VM 池**：`stub.js` 与 `@vue/compiler-sfc` 产物一次性预编译为 `*goja.Program`，维护 `compilerPool` 实例池，单文件编译进入毫秒级，彻底消除重复解析 AST 的开销。
- **`<style>` / `<style scoped>` 提取与作用域哈希**：自动调用 `compileStyle` 提取样式，生成确定性 `scopeId`（`data-v-xxxx`）并打入模板标签与组件对象。
- **开发态 HMR 样式去重**：开发态生成的注入脚本带有 `data-wf-id` 属性，热重载时覆盖更新同名 `<style>`，杜绝标签无限堆积。
- **动态 SSR 样式首屏直出（防 FOUC）**：服务端渲染期间将组件样式推入全局 `__WF_STYLES__`，并在渲染完成后聚合成 `<style>` 拼入 HTML `<head>`，彻底消灭首屏无样式闪烁。
- **多工程与并发测试隔离**：以 `absRootDir|modulesDir` 隔离编译器实例，构建失败不入缓存，避免跨工程或单测相互污染。

### 4.5.1 CSS 预处理器（preprocess.go）

`<style lang="scss|sass|less">` 走的是同一条"打包成 IIFE → goja 里跑"的路子，但换了一份本体：

| | 预处理器本体 | 入口 | 单文件耗时 |
| --- | --- | --- | --- |
| `scss` / `sass` | 项目装的 `sass`（dart-sass） | 包名 `sass` → exports 的浏览器构建 `sass.default.js`（6.4MB） | ≈60ms |
| `less` | 项目装的 `less` | `less/lib/less/index.js` + `default-options.js`（核心工厂，413KB） | ≈5ms |

三个设计取舍：

1. **不内置、只按需加载**。预处理器从项目自己的 `node_modules` / `.store` 解析，和 `@vue/compiler-sfc` 完全同源——版本跟着项目走，二进制里不多带 6MB。没装就在**用到的那一刻**报 `npm i -D sass`，不会静默降级。
2. **less 不能用它的浏览器构建**。`less/dist/less.js` 是给 `<script>` 标签用的 IIFE，一加载就摸 `window.less` / `document`；这里改成只打包核心工厂，环境（`Environment` + `FileManager` + `PluginLoader`）由驱动脚本自己拼，`@import` 的解析规则全部复用 `AbstractFileManager`，只把"读文件"换成 Go 的 `__wfRead`。
3. **dart-sass 要避开它的 Node 分支**。`sass.dart.js` 用 `process.versions.node` 判断"这是不是真 Node"，判定为真就去 `require('url')`——goja 里没有 `require`，直接 `Dynamic require of "url" is not supported`。所以垫片里 `process.versions` 是个**空对象**，让它老老实实走浏览器分支。

预处理器跑在**独立 VM** 里（不污染 `@vue/compiler-sfc` 的全局），只负责"预处理器 → 纯 CSS"；`scoped` / `:deep()` / `v-bind()` 仍交给 `compileStyle`，两步之间靠 `__wfStyles` 传一个 `[{content, scoped}]` 数组。`@use` / `@import` 的相对解析、`_partial`、目录 `index`、以及 `node_modules` 回退都在驱动的 importer 里（sass 用 `canonicalize` / `load`，less 用 `loadFileSync` + `syncImport`，因此整条链路同步，不需要在 goja 里处理 Promise）。

### 4.6 版本化 store（store.go / install.go）

`wf install` 读 `package-lock.json`，纯 Go 下载 `.tgz` + `sha512` integrity 校验 + 解压，物化成 pnpm 式 store：

```
web/wf_modules/
├── .store/
│   ├── react@18.3.1/
│   ├── @vue+runtime-dom@3.5.13/      ← scoped 包的 "/" 换成 "+"
│   ├── ...
│   ├── manifests/
│   │   ├── portal-a1b2c3d4.json        ← 每个工程自己的 root 依赖表
│   │   └── admin-e5f6a7b8.json
│   └── manifest.json                   ← 所有工程合并版（兼容旧读取方）
│       { "root":     { "react": "18.3.1", ... },
│         "packages": { "@vue+compiler-core@3.5.13": { "@babel/parser": "7.29.11", ... } } }
```

解析规则：看**发起 import 的文件属于哪个包**，再查该包在 manifest 里声明的版本。这样 `a→react@17` 与 `b→react@18` 可以在同一次构建里共存。

**共享 store 的 manifest 隔离**：多个前端工程可以指向同一个 `../wf_modules`。
`SaveProjectStoreManifest` 为每个工程写 `manifests/<目录名>-<绝对路径哈希>.json`，再把所有
工程合并回 `manifest.json`；`LoadProjectStoreManifest` 优先读本项目那份，找不到才回退合并版。
因此先后 `wf install` 不会再让前一个工程的 dev 解析失败；同一依赖出现不同版本时，
每个工程读到的仍是自己声明的版本（合并版保留先读到的并打印冲突提示）。

示例工程实测：29 个包目录，`react/react-dom/vue/@vue/server-renderer/@vue/compiler-sfc` 5 个根依赖。

> **为什么不做依赖解析**：实测纯 Go 从零解析会把 `scheduler ^0.23.2` 错解析成 `0.28.0-canary`。版本解析交给 npm/pnpm 一次性生成 lockfile，纯 Go 只做"精确拉取 + 校验 + 解压"，替代 `npm install` 的下载角色。
>
> **现代 npm 包 `exports` 解析支持**：针对 Vue 3、Tailwind、React Router 等现代 ESM 包缺失根 `module` 或依赖条件导出的场景，解析器优先读取 `package.json` 中的 `exports` 规范（按 `"import" > "browser" > "module" > "default"` 优先级匹配条件），并支持精确子路径与通配符模式匹配（`./*`）。
>
> **子目录自带 `package.json` 的子路径**：有些包用"子目录 + 独立 package.json"声明入口（如 `react-remove-scroll-bar/constants` 里的 `{"main": "../dist/es5/constants.js", "module": "../dist/es2015/constants.js"}`）。子路径解析在补扩展名失败后，会按该子目录自己的 `exports`/`module`/`main` 解析，最后才回退 `index.*`。
>
> **16 协程并发下载加速**：`InstallStore` 采用带缓冲信号量的并发 Worker 池（限制 16 并发），大幅缩短海量依赖下载解压耗时。

### 4.6.1 导入别名（alias.go）

`LoadAliases` 在构建与 dev 启动时读一次配置，产出按**最长前缀**排序的 `[]Alias`：

| 来源 | 规则 |
| --- | --- |
| 约定 | `src/` 存在时默认 `@/ → <root>/src/`；有显式 `@/*` 时以显式配置为准 |
| `tsconfig.json` / `jsconfig.json` | `compilerOptions.paths`，值相对 `baseUrl`（未设置时相对配置文件目录） |
| `extends` / `references` | 递归展开；父配置先写入，子配置后写入覆盖 |
| JSONC | 允许 `//` / `/* */` 注释与尾逗号 |

`"@ui/*": ["./ui/*"]` 变成前缀别名（`Prefix` 保留尾斜杠），精确键变成精确别名。
只保留第一个目标；import map 与前缀匹配都表达不了中间通配，这类条目直接跳过。

`AliasPlugin` 把命中别名的 specifier 解析成绝对路径后交回 esbuild；解析不到具体文件则不接管，
让 esbuild 报出原始 specifier 的错。esbuild 本身会读 `tsconfig` `paths`，插件存在的意义是
补上它不认识的约定 `@/`，并保证 dev 使用同一张表。

esbuild 的 tsconfig 查找只覆盖它自己解析到的文件；插件直接返回绝对路径后，`jsx: react-jsx`
之类的设置会丢失。`tsconfigRaw` 因此把项目根配置原文同时传给 SSR / client / split / 依赖探测
构建，dev 的逐文件 `Transform` 也传入同一份原文。

`ResolveSourceFile` 是 dev / build 共用的无扩展名补全：原路径 → 路径+扩展名 →
路径/`index.*`，顺序 `.tsx .ts .jsx .js .mjs .cjs .vue .css .json`（`.vue` 在 `.css` 前）。

### 4.7 SSG 预渲染（prerender.go）

```go
type Route struct {
    Path  string         `json:"path"`
    Props map[string]any `json:"props"`
}
func Prerender(bundle []byte, routes []Route, outDir, clientScript string) ([]string, error)
```

构建期用**同一份 `ssr.js`**（不重复构建）在引擎里跑一遍，写出 `dist/pages/<path>.html`。运行期不再需要引擎——这是体积从 15.62MB 降到 6.89MB 的唯一途径（−8.7MB）。

代价：页面内容在构建期固定，动态数据要靠客户端 hydration 补，或走 API。

---

## 5. JS 引擎层（package jsruntime）

### 5.1 单一引擎：goja

运行期只有一个引擎实现，`jsruntime` 内部没有 build tag 分叉（"要不要引擎"由更上层的 `-tags dynamic` 决定，见 §8.2）：

```go
func New(bundle []byte, size int) (*Pool, error)
func (p *Pool) RenderHTML(url string, propsJSON []byte) (html, head string, err error)
func (p *Pool) Close() error
```

`go list -deps` 实测：`jsruntime` 只依赖 `github.com/dop251/goja`（外加 `fmt`）。净链接成本 **+9.46 MB**，纯 Go、零 cgo。

> 曾经有过 go-quickjs 双后端（`-tags quickjs`），**已从代码移除**。它的价值只在"goja 撞上兼容性硬伤时兜底"，而实测 React 18 / Vue 3 的运行期产物、以及 `@vue/compiler-sfc` 的编译期产物都能在 goja 下跑通——双后端只是多维护一条路径、多一份 CI 组合。备选方案以**文档形式**保留在 §5.6。

### 5.2 为什么是 goja

| 维度 | goja（在用） | 完整 ES2023 引擎（备选，见 §5.6） |
| --- | --- | --- |
| 链接成本 | **+9.46 MB** | +26.38 MB |
| 纯度 | 纯 Go，`CgoFiles == []` | 纯 Go |
| ES 覆盖 | ES5.1 + ES6 主体，接近 ES2022 | ES2023 完整 |
| 实测跑通 | React 18 `renderToString`、Vue 3 SFC 编译 + 异步 `renderToString` | 同左 + private/`using`/顶层 await |
| 代价 | `async generator` / `Intl` 不可用 | 多 16.9 MB |

结论：**"能不能跑通真实框架"比"支持多少条 test262"更重要**。两个框架、两条链路（编译期 SFC + 运行期 SSR）都跑通后，16.9MB 的差价没有理由。

### 5.3 shim：宿主 API 补齐

goja 是纯语言引擎，没有 Web 宿主 API。`react-dom/server.browser` 会引用 `TextEncoder`，缺了直接 `ReferenceError`。shim 只补实际被用到的部分：

```js
if (typeof globalThis === 'undefined') { globalThis = this; }

// 手写 UTF-8 编码（含代理对），够 renderToString 用；流式 API 才会真的编码
function TextEncoder(){}
TextEncoder.prototype.encode = function(str){ /* ... */ return new Uint8Array(out); };
globalThis.TextEncoder = TextEncoder;

function TextDecoder(){}
TextDecoder.prototype.decode = function(){ return ""; };
globalThis.TextDecoder = TextDecoder;

if (typeof globalThis.queueMicrotask === 'undefined') {
  globalThis.queueMicrotask = function(f){ Promise.resolve().then(f); };
}
```

开发态 SSR bundle 带 `NODE_ENV=development`，框架会走 warning 分支并直接调用
`console.warn` / `console.error`。goja 没有宿主 `console`，Vue 在 `initFeatureFlags`
阶段就会 `ReferenceError`（生产 define 碰巧把这段裁掉了，所以构建态没暴露）。shim
提供一组 no-op 方法；生产 bundle 不受影响。

### 5.4 微任务收口与状态隔离

**统一收口**：React 的 `renderToString` 同步返回对象，Vue 的 `renderToString` 返回 Promise。用同一个脚本把两者都拍平：

```js
globalThis.__WF_OUT__ = null;
globalThis.__WF_ERR__ = null;
Promise.resolve(globalThis.__WF_APP__.render(__WF_URL__, __WF_INITIAL_PROPS__))
  .then(v => { __WF_OUT__ = v; }, e => { __WF_ERR__ = String((e && e.stack) || e); });
```

goja 在 `RunString` 结束时会把微任务队列跑干，所以脚本返回后直接读 `__WF_OUT__` 即可，无需自己驱动 event loop。

**状态隔离**（v0 草案里的 🟠 高风险项，已落地）：借出 VM → 注入 → 渲染 → **归还前必删全局**：

```go
defer func() {
    vm.RunString(`delete globalThis.__WF_INITIAL_PROPS__; delete globalThis.__WF_URL__; ` +
        `delete globalThis.__WF_OUT__; delete globalThis.__WF_ERR__;`)
    p.ch <- vm
}()
```

池用带缓冲 channel 实现，`cap = size`，天然保证"一台 VM 同一时刻只服务一个 goroutine"（borrow/return 语义），不需要额外锁。

**字节码预编译与启动加速**：
`New` / `NewWithTimeout` 在初始化阶段一次性将 `shim.js`、`ssr.js` 和收口脚本预编译为只读的 `*goja.Program`，每台 VM 启动无需重复解析 AST，大幅压低初始化延迟。

**请求超时熔断与坏 VM 自动重建**：
默认对单次渲染施加 5s 超时保护（支持 `SetTimeout`）。若前端业务代码发生死循环或阻塞，超时将触发 `vm.Interrupt` 强制中止。捕获到中断或异常 Panic 的 VM 会被直接废弃，并利用预编译的 Program 毫秒级重建全新健康的 VM 补充入池，防止资源泄露或 VM 池枯竭。

**字节码预编译与启动加速**：
`New` / `NewWithTimeout` 在初始化阶段一次性将 `shim.js`、`ssr.js` 和收口脚本预编译为只读的 `*goja.Program`，每台 VM 启动无需重复解析 AST，大幅压低初始化延迟。

**请求超时熔断与坏 VM 自动重建**：
默认对单次渲染施加 5s 超时保护（支持 `SetTimeout`）。若前端业务代码发生死循环或阻塞，超时将触发 `vm.Interrupt` 强制中止。捕获到中断或异常 Panic 的 VM 会被直接废弃，并利用预编译的 Program 毫秒级重建全新健康的 VM 补充入池，防止资源泄露或 VM 池枯竭。

### 5.5 兼容边界（实测 34 项 ES 特性）

| 类别 | 结论 |
| --- | --- |
| ✅ 支持 | class（含字段 / 私有字段 / 静态块 / getter / setter）、解构、spread、`Symbol`、`Proxy`、`WeakMap/WeakSet`、`Map/Set`、`Promise`（then/catch/finally/all/race）、`async/await`、模板字符串、可选链、空值合并、`Array.flat/flatMap`、`Object.entries/fromEntries`、`String.matchAll`、`globalThis` |
| ❌ 不支持 | async generator（`async function*`）、动态 `import()`、ES modules（`import/export` 语法）、`Intl`、部分 Web 宿主 API（`fetch`/`URL`/`Blob`/`Streams`） |
| 兜底手段 | `Target: api.ES2017` 让 esbuild 把新语法编译掉；SSR 产物是 IIFE，不涉及 ESM；真撞上降不下去的语法，按 §5.6 接回完整引擎 |

> 这解释了为什么"goja 的 ES6 子集不会给新框架不适配"：框架的**运行期产物**（已由 esbuild 打包降级）只用到上述 ✅ 部分；框架的**编译期工具**（`@vue/compiler-sfc`）实测也在 goja 下跑通，不受此限。

### 5.6 备选方案：完整 ES2023 引擎（仅文档，未接入代码）

如果哪天 goja 撞上硬伤（某个依赖在运行期硬用 `Intl`、`async function*` 等），接入成本被刻意压到最低——只需在 `jsruntime` 里新增一个文件实现 `Renderer`：

```go
type Pool struct{ ... }
func New(bundle []byte, size int) (*Pool, error)
func (p *Pool) RenderHTML(url string, propsJSON []byte) (string, string, error)
func (p *Pool) Close() error
```

上层（`webfront` / `compiler` / 示例程序）**一行都不用改**：`Config.Renderer` 收的就是这个接口，静态部署路径完全不受影响。

历史评估数据（2026-10-28 实测，代码已移除）：

| 项 | 数值 |
| --- | --- |
| 候选引擎 | go-quickjs v0.29.0（纯 Go、零 cgo、test262 99,637/0 fail） |
| 净链接成本 | **+26.38 MB**（对应二进制 33.14 MB） |
| 额外能力 | 完整 ES2023（private / `using` / 顶层 await）；`stdlib` 提供 URL / TextEncoder / Streams / Timers |
| 渲染结果 | 与 goja **逐字节一致**（同一路由、同一份 `assemble`） |

选它的唯一理由应是"goja 跑不了"，而不是"它更强"——多付的 16.9MB 换不到任何本项目已用到的能力。

---

## 6. 体积工程（全部实测）

### 6.1 三档体积矩阵

统一 `go build -ldflags "-s -w"`，同一份 `_examples/basic` 代码：

| 形态 | 构建命令 | 体积 | 运行期依赖 |
| --- | --- | --- | --- |
| **A 预渲染静态（SSG）** | `go build` | **6.89 MB** | 无 JS 引擎、无 esbuild |
| **B 动态 SSR** | `-tags dynamic` | **15.62 MB** | goja |
| **C 开发服务器** | `-tags dev` | **11.36 MB** | esbuild + fsnotify + ws |

A 与 B 相差 **2.3 倍**：同一份业务代码，能不能把渲染搬到构建期，就是 8.7MB 的差别。

> 曾经还有第四档"完整 ES2023 引擎形态"（33.14 MB），随引擎后端一起从代码移除；数据保留在 §5.6 备选方案里。

### 6.2 从 45MB 到 15.6MB：分包 + 换引擎的效果

初版把 `webfront` + `compiler` + `dev` + 一个 Gin 适配层全塞在一个包里，示例程序无条件 import 全部，再加上当时的完整 ES2023 引擎 → **45MB**。原因不是"Go 二进制大"，而是"把构建期工具、框架依赖和一台用不满的引擎一起链进了生产二进制"。

两步之后：拆包 → 33.14MB（同引擎）；换 goja → **15.62MB**。剩下的 15.6MB 里，9.5MB 是 goja，5.7MB 是 Go 运行时 + net/http，1.2MB 是核心包与嵌入产物——这已经是这个形态的下限。

### 6.3 客户端体积：252KB → 45KB

| 阶段 | 体积 | 累计优化 |
| --- | --- | --- |
| esbuild 默认输出 | 258,323 B（252 KB） | — |
| + minify（三层） | 142,541 B（139 KB） | −44.8% |
| + 代码分割 + gzip（运行时实测） | **46,096 B（45.0 KB）** | **−82.2%** |
| + ETag/304（二次访问） | 0 B | −100% |

> 归因插曲：初版 `client.js` 254KB 时用 metafile 查过，**90.9% 是 `react-dom.production.min.js`（229.4KB）**。诡异之处在于源文件本身已是压缩过的单行文件——esbuild 把它 pretty-print 回了 229KB。开 minify 后恢复原状。这类问题不看 metafile 是查不出来的。

### 6.4 优化手段清单

| 手段 | 节省 | 代价 |
| --- | --- | --- |
| 分包（按需 import） | −12 MB | 使用者需知道该 import 哪个包 |
| SSG 预渲染（不链引擎） | −8.7 MB | 页面内容构建期固定 |
| 选 goja 而非完整 ES2023 引擎 | −16.9 MB | 失去 async generator / Intl |
| `-ldflags "-s -w"` | −4.7 MB | 无栈符号，panic 栈变弱 |
| 客户端 minify + gzip | −207 KB | 无 |
| 代码分割 | 0（体积持平） | 换来缓存粒度 |
| `go:embed` 未被引用 | 由 linker 自动丢弃 | 无需干预 |

> 反例排除：评估完整引擎时，其 `go-intl` 依赖的 `data.pack` 有 18MB，一度怀疑是体积元凶。实测**未被链接**（只有真正调用 `Intl` 时才会链入），已随引擎后端一并移除。

---

## 7. 开发态（package dev）

`dev` 包在普通构建里只剩 `Handler` 与 `Option`（纯标准库）；DevServer 本体、HMR
客户端、esbuild 与 fsnotify 全部在 `//go:build dev` 文件里。应用侧统一用
`dev.Handler(root, fallback, opts...)` 接线：普通构建返回 `fallback()`，`-tags dev`
返回 DevServer 且不执行 fallback——因此根目录不再需要 `dev_mode.go` / `dev_stub.go`。
`wf dev` 的进程级热重载在 `dev/supervise` 子包（CLI / tools 专用）。

### 7.1 DevServer 只做三件事

| 路由 | 行为 |
| --- | --- |
| `GET /` | 返回 HTML 骨架：import map（有别名 / npm 映射时）+ 覆盖层脚本 + 外部 `type=module` boot（应用脚本不内联）；根路径不会被 `public/index.html` 顶掉。骨架可由 `WithHTMLShell` / `WithHTMLShellFile` 替换；项目侧也可以用 `DevServer.RenderPage` 按路由传入 title / props / SSR 开关 |
| `GET /@wf/client` | HMR 运行时单例 ESM（全站只此一份）：`createHotContext`、批次串行队列、重连 |
| `GET /@wf/boot` | 入口启动脚本：`import(entry)`，成功调 `render()`，失败回读 `/__wf_error` 盖错误层 |
| `GET /@wf/overlay.js` | `devui` 错误覆盖层（普通脚本，先于 boot 加载） |
| `GET /*`（未命中其他路由） | 先查 `<root>/public`（`WithPublicDir` 可改/关）：普通文件直出，目录回其 `index.html`，仍未命中回 SPA 骨架 |
| `GET /src/*` | 读源文件 → `esbuild.Build`（全部依赖 External）→ 返回 ESM，并记录 imports 图 |
| `GET /@fs/*` | 别名指向 `src/` 之外的项目内文件；越出项目根目录一律 400 |
| `GET /@wf/asset/*` | 静态资源原始字节（图片 / 字体 / wasm）；`Cache-Control: no-cache` |
| `GET /@deps/*` | 按需打包 npm 裸模块为 ESM 并内存缓存（配合 ImportMap 极速裸导入） |
| `GET /__wf_hmr` | 升级 WebSocket；先发 `connected`（协议号 / buildId / 能力表），之后按 batch 广播；每客户端 writer goroutine + 30s ping + 10s 写期限 |
| `GET /__wf_ping` | 204 + `no-store`；Go 进程重启期间浏览器靠它判断"服务回来了没有" |
| `GET /__wf_error` | 最近一次编译错误（`{id,path,body,at}`）；`?since=N` 已是最新时 204 |

按需单文件转译的类型支持：

| 扩展名 | 处理 |
| --- | --- |
| `.ts` / `.tsx` / `.js` / `.jsx` | `api.Build`（`Bundle` + 全 external + inline sourcemap）→ ESM，`process.env.NODE_ENV="development"`；`OnResolve` 记录依赖边 |
| `.css` | `api.Build` 解析 `@import` / `url()` 并记录边，CSS 包成"导入即注入/替换 `<style>`"的 ESM 模块（稳定 `data-wf-id`） |
| `.json` | `LoaderJSON` + `FormatESModule` → `export default {...}` |
| `.vue` | `compiler.CompileSFCResult`（SFC 编译 + 预处理器 + 作用域样式提取注入 + 预编译 VM 池），产物再过一遍 `api.Build` 收集 imports |
| `.svg` / `.png` / 字体 / `.wasm` | 返回 `export default "/@wf/asset/<id>"`；`?raw` 返回文本，原始字节走 `/@wf/asset/` |

**模块图（HMR 地基）**：每次编译用 `api.Build{Bundle:true, Write:false}` + 一个
`OnResolve` 插件把所有 import 标成 `External`：产物里的说明符保持原样，浏览器仍按
import map / 相对路径解析；服务端同时拿到 `imports`。节点身份来自 `module.CanonicalID`
（项目根相对、slash、realpath、Windows 小写比较），所以 `/src/App.tsx`、`/@fs/src/App.tsx`
和从别的文件 import 出来的 `src/App.tsx` 是同一个节点。`DevServer.Graph()` 暴露
`Node{ID,URL,Version,Hash,SelfAccept,HMRKind,Imports,Importers}`；内容 hash 不变时 version 不增长。
HMR 的边界传播与说明符版本化都建立在这张图上：变化模块沿 importers 冒泡到最近的
self-accept 边界（Vue / CSS / 用户手写 accept），边界重新执行；无边界（抵达入口、
孤儿、环）则整页刷新（§7.2）。

**静态资源**：`import logo from './logo.svg'` 在 dev 请求 `/src/logo.svg`，服务端返回
`export default "/@wf/asset/src/logo.svg"`；`<img src>` / CSS 用 `/@wf/asset/` 拿原始字节。
构建期由 `BuildProfile` 的 `LoaderFile` 产出带 hash 的资源文件（SSR 用 `LoaderDataURL`
内联，避免 goja 侧需要资源宿主）。`?raw` 返回文本模块，`?url` 与默认行为一致。

**CSS `@import` 的模块化**：`.css` 先由 esbuild 解析，顶层 `@import` 被改写成 JS
模块 import，因此每个 CSS 文件都是独立 HMR 边界：改被 import 的文件只替换它自己的
`<style data-wf-id>`，不会重建整个样式表。带 media / supports 条件的 `@import`
无法安全拆成模块，保留为 CSS 原文并排除出模块图（其依赖变化不会触发 HMR，属于
已知边界）。相对 `url()` 一律改写成 `/@wf/asset/...`：CSS 内联成 `<style>` 后，
浏览器会以页面 URL 为 base 解析，不改写就会去请求 `/src/assets/...` 这样的错误路径。

**扩展名补全**：浏览器不做解析，`import App from './App'` 会原样请求 `/src/App`。构建期由
esbuild 的 `resolveExtensions` 代劳，dev 期没有这层，所以 `readSrc` 自己按
「原路径 → 路径+`.tsx|.ts|.jsx|.js|.vue|.css|.json` → 路径/`index.*`」补全。
不补的话，任何带相对导入的工程一进 dev 就 404 —— 而且浏览器只会回一句
`Failed to fetch dynamically imported module`，看不出是哪个文件。

补全之后必须 **302 到 canonical URL**，而不是在旧 URL 上直接返回内容：模块内部的
相对 import 与 CSS `url()` 都以请求 URL 为 base，停留在 `/src/lib/i18n` 会让 `./en`
解析成 `/src/lib/en`；HMR 的 owner URL 也会和真实模块 URL 分叉。canonical 判断用
**精确路径比较**（不能先 `path.Clean`，否则 `/src/router.ts/` 会被当成已规范化而漏掉
尾斜杠），重定向保留 query，并在 `WithBasePath` 下带挂载前缀。`ServeMux` 自己产生的
补斜杠 / clean-path 重定向经过 `basePathLocationWriter`，同样补前缀，同时透传
`Hijack` / `Flush`，不影响 WebSocket 升级。

**导入别名**：dev 期不做模块解析，`@/` 与 `tsconfig` `paths` 由 `compiler.LoadAliases`
在启动时读一次（改配置需重启），写进 `index.html` 的 import map。前缀别名保持尾斜杠，
精确别名若指向目录也补尾斜杠；`src/` 内的目标映射到 `/src/`，其余项目内目标映射到
`/@fs/`。HMR 广播复用同一套映射，否则别名文件的 update 事件会让浏览器请求到错误 URL。

**CJS 具名导出**：`/@deps` 的 ESM 产物若来自 CommonJS 入口，`addCJSInterop` 会沿
`module.exports = require_x()` 链扫描 `exports.foo` / `Object.defineProperty`，把能静态识别的
名字补成 `export const`。这样 `import { useState } from "react"` 不需要改调用方；无法静态识别的
导出保持 default-only，避免伪造绑定。

**挂载前缀（`WithBasePath`）**：内部路由始终按无前缀注册，`Handler()` 在最外层统一剥离
`/admin`；生成 URL 时（`devURL`、import map、HMR 客户端里的 `BASE`、广播的 `update.path`）
统一走 `d.url()` 加前缀。因此 `mux.Handle("/admin/", ds.Handler())` 与
`http.StripPrefix("/admin", ds.Handler())` 两种挂法都可用；调用方不再需要在外面流式改写 HTML。

**public/（`WithPublicDir`）**：与 `wf build` 的 publicDir 约定一致——构建期把
`<web>/public/**` 复制进 `dist/`，dev 期由 DevServer 直接托管。未命中 `/src`、`/@deps`、
`/@fs`、`/__wf_*` 的请求先查 `<root>/public`（目录请求回其 `index.html`），仍未命中才回
SPA 外壳；根路径永远是 HMR 外壳，`public/index.html` 不会顶掉开发入口。`WithPublicDir("static")`
可改目录，传空串关闭。响应带 `Cache-Control: no-cache` + `Last-Modified`，文件没改就是 304。

**依赖目录探测（`WithModulesDir`）**：显式参数优先；否则依次看 `<root>/wf_modules`、
`<root>/node_modules` 里有没有 `.store/manifest.json`，再逐级向上找共享的 `<parent>/wf_modules`
（向上只认 `wf_modules`，避免误用某个祖先目录里无关的 `node_modules`）。共享 store 的
manifest 按工程分文件，见 §4.6。

**`/@deps` 的单例与 CSS 子路径**：

- 默认把所有 root 依赖列为 external：打包 `react-dom` 时 `import "react"` 原样留在产物里，
  由 import map 路由到同一个 `/@deps/react.js`，不会内联出第二份 React（Invalid hook call）。
  入口包自己的内部导入不外置，避免把同一个包拆成多份；`WithExternal()` 可关闭/覆盖。
  CJS 依赖的 `require("react")` 走不了静态 import，esbuild 会留成浏览器无法执行的
  `__require()`；`rewriteExternalRequires` 把它换成顶部 `import * as` + default/命名空间
  选择（与 `require()` 语义对齐），外置才真正可用。
- 以 `.css` 结尾的请求走单独的 CSS 打包路径：esbuild 产出 CSS（支持 `@import`），
  再包成"导入即注入 `<style>`"的 ESM，`nprogress/nprogress.css` 这类子路径可直接 import。
- define 表默认 `process.env.NODE_ENV="development"`；root 依赖含 `vue` / `@vue/*` 时自动补
  `__VUE_OPTIONS_API__=true`、`__VUE_PROD_DEVTOOLS__=false` 等特性开关；`WithDefine` 追加项优先。

### 7.2 HMR 协议（v2）

WebSocket 建立后服务端先发握手，再发批次；一次保存永远只对应一条 batch：

```json
{ "type": "connected", "protocol": 2, "buildId": "lq3…", "capabilities": { "batch": true, "css": true, "vue": true } }
{ "type": "batch", "seq": 7, "buildId": "lq3…", "timestamp": 1730000000000,
  "updates": [ { "type": "update", "path": "/src/App.vue", "id": "src/App.vue", "kind": "vue", "version": 3, "mode": "reload" } ],
  "prunes": [ { "id": "src/old.ts", "path": "/src/old.ts" } ] }
```

- `connected` 的 `protocol` 不匹配、或 `buildId` 变化（Go 进程重启后 DevServer 重建）都会让客户端整页刷新；`capabilities` 含 `batch` / `css` 与全部已注册适配器的名字（Vue 默认在内）。
- `updates` 是"要重新 import 的边界"，不是"发生变化的文件"；`kind` 为 `vue` / `css` / `json` / `asset` / `js`，CSS 边界的 `type` 是 `css`（语义更明确，处理路径相同），`version` 是该模块的内容版本。`prunes` 是确认删除的模块，客户端先清掉它的 hot 记录与 `data`。
- `mode` 省略表示 auto（边界自己的模板/样式改动，Vue 可以 rerender）；`mode:"reload"` 表示这次更新来自依赖冒泡或删除，Vue 必须跳过 rerender——setup 不重新执行就拿不到新依赖。同一批次里直接与间接原因同时存在时 reload 优先。
- 找不到边界时整条 batch 退化成一条 `updates:[{"type":"full-reload","reason":"…"}]`，prunes 清空（刷新后无需清理）。
- 客户端严格按 `seq` 串行执行：`seq <= last` 直接丢弃，一条 batch 内的 update 顺序执行。未知消息类型、未知 update type、未知 kind、没有 path 的 update、以及"重新执行后不再 self-accept"的模块都走 `location.reload()`——宁可刷新，也不留半更新状态。旧服务端的单条 `update` / `css` / `full-reload` / `error` / `prune` 仍兼容。

**边界与冒泡（C2）**：self-accept 分三类——适配器声明（Vue）、内置 CSS（产物自己调用 `accept()`）、用户手写的 `import.meta.hot.accept`（服务端文本扫描识别；注释里的误判最坏退化为一次 reload）。变化模块自己是边界就直接更新，否则沿 `Importers` 反向 BFS 到最近的边界；多个 importer 返回去重后的全部边界。任意路径抵达入口、无 importer 的孤儿模块、或环里找不到边界，都保守地整页刷新；`visited` 让环收敛，BFS 不会挂死。入口若显式 self-accept 则按普通边界处理，没有 accept 的入口改动/删除才整页刷新。删除文件时从"删除前记录的 importers"开始冒泡（节点本身已不能重新 import），重新执行边界会拿到真实的 import 错误覆盖层。

**失败恢复**：首次加载就编译失败的模块从未入图，既没有节点也没有 importers。`failed` 集合记录这些 id（无扩展名请求会按 basename 匹配 `.ts` / `.vue` 等真实文件）；修好后下一次变更直接发 `full-reload`，页面重新走入口 import 并清掉覆盖层，而不是永远停在错误页。成功编译后清除标记。

**说明符版本化（C3）**：浏览器对静态 ESM 有永久缓存，只给边界 URL 加 `?t` 不够——边界内部 import 的下游仍会命中旧模块。因此每次变更都把脏标记沿 importers 冒泡（`markDirtyLocked`）；服务任意模块时，`OnResolve` 发现某个本地依赖在脏表里，就把它改写成带 `?t=<该模块 last seq>` 的说明符：相对/绝对说明符只加 query（保留 `?raw` 与 `#hash`），别名说明符换成 canonical dev URL（import map 对带 query 的裸说明符不可靠），npm 裸导入、外部 URL、CSS 的 `@import` / `url()` 一律不动。没有变化的兄弟分支保持裸 URL，浏览器继续用缓存，子组件实例也不会被误重建。

**Vue 组件热替换（A2）**：dev 下 SFC 产物带 `__script.__hmrId` / `__file` 与 `import.meta.hot.accept`；`__file` 是项目相对路径，不泄露构建机目录。服务端保存每个 SFC 上一次的脚本 hash（`<script>` + `<script setup>` 原文及其 lang），重新编译时比对：只有模板/样式变了就生成 `__VUE_HMR_RUNTIME__.rerender(scopeId, next.render)`，直接替换 render 并保留 setup 状态；脚本变了才生成 `reload(scopeId, next)`（组件实例重建）。依赖冒泡或删除引起的更新带 `mode:"reload"`，即使脚本 hash 没变也强制走 reload，确保 setup 闭包重新执行、用上 C3 版本化的新依赖。根组件的脚本改动由 Vue 的 reload 退化成整页刷新，模板/样式改动仍可 rerender。生产构建不走这条分支，client / SSR 产物里没有任何 HMR 符号（`TestProductionVueBuildsHaveNoHMRSymbols` 锁定）。

> `accept(deps, cb)` 在切片 1 是保守契约：只声明依赖级 accept、没有 self-accept 的模块会整页刷新（见 `TestClientRuntimeDepsOnlyAcceptReloads`）。真正的依赖级粒度留给后续切片；`hot.decline()` 同批次的模块也直接刷新。

**适配器 seam（A1a）**：`adapter` 包只依赖标准库，适配器实现 `Name / Extensions / SelfAccepts / HMRKind`；`adapter/vue` 是默认成员，`WithAdapters` 追加的适配器排在后面、同扩展名时胜出。扩展名监听、self-accept、update kind 与 `connected.capabilities` 全部由注册表驱动；DevServer 与 HMR 规划器只依赖接口，只有 `options_dev.go` 的默认装配认识具体实现。注意接口目前只覆盖"分类"：自定义格式的编译仍需要内置编译器（今天只有 Vue），适配器的编译钩子留给后续切片。

**删除与原子保存（C6）**：`Remove|Rename` 不立刻删图节点，而是把"id + URL + 删除前的 importers"记进 prune 队列。flush 时以 `os.Stat` 为准而不是事件类型：文件存在就是 change，缺失才是 prune（Windows 原子保存的 Remove/Create 顺序并不可靠，Create 后紧跟 Remove 也要正确归类）。确认删除时先按 importers 规划边界，把 prune 与边界 update 放进同一条 batch，flush 后再从图里移除节点并清掉 SFC 脚本 hash；入口被删除直接 full-reload。图节点晚删一步，importers 才能用于恢复规划（`Graph.Remove` 也保留入边记录）。删除的依赖已经解析不到时，说明符版本化会回退到旧图里的 resolved 目标并照常补 `?t`——否则浏览器会命中删除前的模块缓存，删除看起来"什么都没发生"。删除链上的 importer 也被删除时（没有可重新执行的模块），整条 batch 退化为 full-reload，绝不会对已 prune 的 URL 发 update。

**删除依赖的报错**：边界重新执行时 import 一个已删除的模块会拿到真实的 404/编译错误，客户端把响应体盖成错误层且**不刷新**；文件恢复后 `failed` 兜底触发整页刷新，覆盖层自动消失。

> 错误一律是 `error` 返回值而不是 panic：goja 的 JS 异常本来就以 `*goja.Exception` 返回，各阶段再包上文件名与阶段名（`parse` / `compileScript` / `compileTemplate` / `compileStyle` / 预处理器）；`CompileSFCResult` 与 `preprocessStyle` 外面还各有一层 `recover`，保证即使 VM 或宿主回调出了意外，也不会把 dev server / 构建进程带走。

**编译失败**：`import()` reject 时**不能刷新**（刷新只会白屏）。客户端回读那个 500 的响应体，把真正的错误盖在页面上，等下一次成功的 batch 自动收场（见 §7.4）。

**防抖与发送队列**：watcher 事件先进 100ms 静默窗口去重（一次保存通常同时产生 `Write` 与 `Create`），`flushMu` 保证 drain → stat → 分配 seq → 规划 → 广播整段串行，因此只产生**一条 batch、一个 seq**，日志里的 `broadcast seq=N (...)` 就是一次保存的收敛结果。每个 WebSocket 连接有独立 writer goroutine、32 条消息缓冲、30s ping 与 10s 写期限；`connected` 先入队、再注册客户端、最后启动 writer，保证它是客户端收到的第一帧。读上限 64 KiB，够 `hot.send()` 传正常 JSON。慢客户端会被断开而不是阻塞 `d.mu`。`DevServer.Close()` 关闭 watcher、停止防抖、断开所有客户端（包括关闭瞬间刚注册的连接），并等待 watcher / writer goroutine 退出；可重复调用。

### 7.3 Go 侧热重载：supervise（dev/supervise/supervise.go）

Go 没有热替换：进程里的机器码换不掉，`plugin` 只在 Linux 上可用且不能卸载。所以
"Go HMR"只能是**重编译 + 换进程**，工程上真正要解决的是"换得没有存在感"。

`wf dev` 的时序：

```
文件变更（fsnotify：*.go / go.mod / go.sum）
      │  debounce 120ms
      ▼
   go build -o <tmp>/app-<n>.exe .        ← 旧进程继续服务
      │
      ├─ 失败 → 打印编译器错误，保留旧进程，回到监听
      ▼ 成功
   kill 旧进程 → wait → 删掉旧二进制
      ▼
   启动新进程（继承 stdout/stderr，注入 WF_DEV=1）
```

四个关键取舍：

1. **先编译、后杀进程**。反过来会把一次语法错误变成"页面打不开"，这是开发体验最差的一步。
2. **每次编译到新的临时文件**。Windows 下运行中的 exe 不能覆盖、也不能改名；进程退出后立刻删，长时间开发不会堆出几十个 10MB 的二进制。
3. **`Remove` / `Rename` 也要响应**——和前端 HMR 正好相反：前端删文件不影响已加载的模块，而删掉一个 `.go` 会改变编译结果。
4. **子进程退出不终止监听**。panic / 端口占用之后，改好代码就能自动拉起，不用重开终端。

浏览器侧的配合：

| 环节 | 行为 |
| --- | --- |
| WebSocket 断开 | 600ms 后盖上覆盖层"后端重启中"（实测重启只有 300~500ms，太早弹层会闪） |
| 恢复探测 | 每 300ms `fetch('/__wf_ping')`；只把**网络错误**当作"还没起来" |
| 服务回来 | `location.reload()`，拿到新编译的后端与新 importmap |

用"任何 HTTP 响应都算活"而不是"必须 200"，是为了让自定义 404 页 / 反向代理下的应用也能正常恢复。

### 7.4 错误反馈：四类错误，一个前台的落点

Vite 之所以"好用"，很大一部分是**报错永远在你看得见的地方**。本项目对齐这条，落点是
`devui` 包（纯标准库，≈12KB）：

```
devui.overlayCSS      覆盖层与错误页共用的一套样式
devui.ClientScript()  注入 dev 页面的 window.__wfOverlay = { show, hide, kind }
devui.ErrorPage()     独立错误页（SSR/goja 失败时当响应体整页返回）
```

四类错误、四条通道：

| 来源 | 通道 | 前台表现 |
| --- | --- | --- |
| 前端编译失败（tsx/vue/css） | `import()` reject → 回读 500 响应体 → `__wfOverlay.show` | 红色"编译失败" + `文件:行:列` + 代码框 |
| 嵌套依赖坏了 | 直接请求该模块返回 200 → `GET /__wf_error?since=N` 取最近一条 | 同上，`file` 指向真正坏掉的文件 |
| 浏览器运行期异常 | `window.onerror` / `unhandledrejection` | "运行期错误" + JS 栈（栈帧压暗） |
| SSR / goja 渲染失败 | `webfront.Engine.writeRenderError` | 整页错误页（`Config.Dev` 或 `WF_DEV=1`），生产态只回干净 500 |
| Go 进程重启 | WebSocket `onclose` → 轮询 `/__wf_ping` | 琥珀色"后端重启中"，服务回来自动刷新 |

几个不显眼但必要的决定：

1. **Shadow DOM，不是普通 div**。宿主页面一句 `* { color: #fff }` 或 `body > div { display:none }`
   就能让错误看不见。覆盖层挂在 `<html>` 下、样式塞进 `attachShadow({mode:'open'})`，
   页面 CSS 改不动它，`z-index` 固定 `2147483647`。
2. **`/__wf_error` 是给"嵌套依赖"用的**。浏览器对 `import('./App.tsx')` 里再 import 的
   子模块失败，只会把错误算在**外层模块**头上，且消息固定是
   `Failed to fetch dynamically imported module` —— 完全无法定位。服务端在每次 500 / 404
   时记一条 `{id,path,body}`，客户端用 `?since=` 取回，于是能看到 `Broken.tsx:1:17` 的代码框。
3. **失败不 `reload()`**。这是最容易写错的一步：`location.reload()` 会让页面变白，
   用户以为整个应用挂了。正确做法是留在原地展示错误，等下一次成功的 HMR 自然收场。
4. **SSR 错误由引擎自己写响应**。调用方几乎都写成 `_ = eng.Render(w, r, page)`，
   只 `return err` 等于把错误扔了 —— 浏览器收到的是一个**空白的 200**。
   所以 `Render` 在返回 error 之前就把错误页写进 `ResponseWriter`。
5. **生产态不泄露栈**。`writeRenderError` 分两路：开发态给完整 goja 栈并 `log.Printf` 到终端，
   生产态只回 `webfront: 页面渲染失败（详情见服务端日志）`。

实测（Chromium，`_examples/basic`）：改坏 `main.tsx` → 覆盖层出现，标题"编译失败"、
副标题 `/src/main.tsx`、代码框带行号与插入符；`Esc` 可关；点"重新加载"仍在（错误还在）；
改回原文件 → 自动消失；`throw new Error('boom-runtime')` → "运行期错误" + 栈；
`Promise.reject` → "未处理的 Promise 拒绝"；`import './Broken'`（坏文件）→ 定位到
`/src/Broken.tsx` 而不是那句 `Failed to fetch`。

### 7.5 开发态 SSR：bundle 重编译与原子热换

浏览器模块可以按模块 HMR，SSR 产物不行：它是一个覆盖整个服务端入口的 bundle，
goja 把 `render` 函数闭包在已加载的 VM 里。所以开发态 SSR 的粒度是 **bundle**：
`WithSSR(entry, factory)` 让 DevServer 在后台重编译整份 bundle，再用新 bundle 建
渲染池、原子替换。`entry` 为空或 `factory` 为 nil 时 `NewDevServer` 直接报错；
静默退化成 SPA 会让“SSR 没生效”极难发现。

```
watcher flush ──► kickSSR()（cap=1 channel，连续保存自然合并）
                        │
                        ▼
        compiler.BuildSSRWithOptions(root, entry, modulesDir, profile)
                        │  失败：保留旧 renderer，广播 error
                        ▼
        factory(bundle) → 新 renderer（如 dev/ssr.Factory(2) → jsruntime.Pool）
                        │
                        ▼
        ssrMu.Lock() 换指针 → 解锁后才 Close 旧 renderer
```

几个关键决定：

1. **首次编译同步完成**。`NewDevServer` 在启动时先 `rebuildSSR(false)`，所以第一个
   请求就能 SSR；此时还没有浏览器客户端，失败只记状态、不广播。
2. **失败不拆台**。编译 / factory / 建池任一失败都保留上一版 renderer，页面继续用
   旧 bundle 渲染；同时记 `ssrHadError` / `ssrLastErr`，并在有客户端时广播
   `error` update（前台覆盖层可见）。恢复成功后广播 `full-reload`：失败期间退回
   SPA 的页面需要整页刷新才会重新走服务端渲染。
3. **换池等在途渲染结束**。渲染持 `ssrMu.RLock()`，替换持写锁；旧池在所有在途
   `RenderHTML` 返回后才 `Close()`，避免 goja VM 在执行中被回收。`swapSSR` 在写锁
   内只换指针，`Close` 放到解锁之后，避免慢关闭阻塞新请求。
4. **开发态也要同一套 define**。`compiler.DevelopmentProfile()` 默认 `ESNext` 是给
   浏览器 dev 模块的；SSR 最终跑在 goja 里，`Target` 必须覆盖成 `ES2017`。同时
   `Define` 复用 `buildDefine(rootDeps, userDefine)`，否则 Vue dev runtime 的
   `__VUE_OPTIONS_API__` 等特性开关缺失，`initFeatureFlags` 会告警甚至
   `ReferenceError`（goja 的 `console` shim 见 §5.3）。
5. **引擎仍然可选**。`dev` 核心只认 `SSRRenderer` 接口；`dev/ssr.Factory` 在
   `-tags dev` 下返回 `jsruntime.New`，普通构建返回 nil。不用 SSR 的项目不会把
   goja 链进 dev 二进制。

`DevServer.SSRStatus()` 暴露 `{entry, rendererReady, builds, failed, lastError}`，
供项目侧日志 / 健康检查使用。`Close()` 在 watcher 与后台 goroutine 退出后关闭
当前渲染池。

### 7.6 HTML 外壳扩展与 `RenderPage`

默认开发外壳只适合“一个前端一个入口”的场景。真实项目通常需要按路由给不同
title / description / lang / body class，SSR 页面还要用生产同款 props。`dev` 提供
三层能力，均由 `renderDocument` 收口：

| 输入 | 作用 |
| --- | --- |
| 无 | 默认外壳：`<!doctype html><html><head>…</head><body><div id="root"></div>…` |
| `WithHTMLShellFile(path)` | 读磁盘模板（可相对 root 或绝对路径）；`dist/index.html` 可直接复用 |
| `WithHTMLShell(fn)` | `ShellFunc(ShellData) ([]byte, error)` 返回整页骨架 |
| `DevServer.RenderPage(w, r, Page)` | 项目侧按请求传入 URL / title / props / SSR 开关 / 属性 / HeadHTML |

**注入顺序**：`HeadHTML`（仅模板/默认外壳）→ SSR head（Vue 收集的 `<style>`）→
import map → `__WF_DATA__`（仅 SSR 成功）→ `__WF_BOOTSTRAP__`（`Page.Bootstrap`
非 nil）→ `</head>` 前；overlay 普通脚本 + `/@wf/boot` module 注入 `</body>` 前。
`ShellFunc` 拿到同样的字段，由它决定 meta / title / 属性放在哪里；模板与默认外壳
则由 `applyPageMeta` 自动替换 title / description、追加 `<html>` / `<body>` 属性。

**占位符**：模板里可写 `<!--wf-head-->`、`<!--wf-body-->`、`<!--wf-scripts-->`，
服务端原位替换。没有占位符时：head 注入 `</head>` 前，脚本注入 `</body>` 前；
SSR 片段优先替换空的 `<div id="root"></div>`，没有该节点则放到 `<body>` 开头。
注入内容即使模板缺少 `</head>` / `</body>` 也尽量不丢。

**复用生产骨架**：`stripProdClientAssets` 剥掉 `<script src="...client.js">` 与
`<link href="...client.js|css">`（正则限定 `client.js` / `client.css`，不误伤其他
资源），否则 dev 会加载带 hash 的旧产物，出现双份应用或 404。

**数据语义与生产引擎一致**：SSR 页面写 `<script id="__WF_DATA__">`，客户端据此
`createSSRApp` + hydrate；SPA 页面只写 `__WF_BOOTSTRAP__`，不写 `__WF_DATA__`
（否则会 hydrate 一个空 root）。两者都用 `json.Marshal` 输出，`<` / `>` / `&`
被转义成 Unicode 转义序列（小于号、大于号、& 都不会以字面量出现），内容里的
`</script>` 无法提前闭合。

**错误语义**：`Page.SSR=true` 且配置了 `WithSSR`，但当前 renderer 为 nil（首次 /
最近一次构建失败）→ 退回 SPA 外壳，不 500；SSR 执行错误 → 500 并记
`/__wf_error`；`Page.SSR=true` 却没配置 `WithSSR` → 500（配置错误必须显式）。
`RenderPage` 不经过 `serveIndex`，所以项目侧页面路由必须在 setup 门禁 / API 路由
之后自行分派——这正是 `dev-only 路由接线` 的做法（见 GUIDE §6.4）。

---

## 8. CLI 与构建矩阵

### 8.1 命令

```bash
wf install [rootDir]
wf build   [rootDir]        # 可选：-modules -split -prerender -base -out -mode -no-public
wf dev     [appDir]         # 可选：-tags -run -watch -ldflags
```

- 日常不需要任何参数：在含 `web/` 的目录直接 `wf install` / `wf build`（第三方项目是 `go tool wf ...`）。
- `-split`（默认 `true`）：客户端做代码分割（ESM + vendor chunk）；`-split=false` 退回单文件 IIFE，入口 CSS 与静态资源仍会落盘。
- `-prerender`（默认 `auto`）：存在 `<web>/routes.json` 就预渲染，额外产出 `dist/pages/*.html`，运行期可零引擎；显式传路径照用，传 `-` 关闭。
- `-modules`（默认 `auto`）：先找有 `.store/manifest.json` 的 `wf_modules` / `node_modules`；否则用存在且有内容的目录（忽略只有空 `.store` 的中断安装）；都没有才落到 `wf_modules`。显式指定时不探测；非 `node_modules` 时自动作为 esbuild 的 `NodePaths`（等价 `NODE_PATH` 语义）。
- `-no-public`：关闭 `<web>/public` → 产物目录的复制。默认在构建成功后复制，同名文件以 public 为准。
- `rootDir`：指**包含 `web/` 的目录**；直接指向 `web/` 目录也能用（两个子命令走同一套归一化，见 `webDirOf`）。
- `wf dev`：`appDir` 是要构建的 main 包；`-tags` 默认 `dev`、`-run` 默认 `dev`（即 `go run -tags dev .`，`dev` 参数用 `dev.Handler` 后可以忽略），`-watch` 默认取 `go.mod` 所在目录。它只负责"重编译 + 换进程"（实现是 `supervise.Run`），前端 HMR 仍由应用内 `dev.Handler` 挂载的 DevServer 提供。

### 8.2 build tag 矩阵

| 构建 | 命令 | 说明 |
| --- | --- | --- |
| 静态 | `go build .` | `engine_static.go`（`!dynamic`），不 import jsruntime |
| 动态 | `go build -tags dynamic .` | `engine_dynamic.go` + `jsruntime/goja.go` |
| 开发 | `wf dev`（或 `go run -tags dev .`） | `dev` 包的 `//go:build dev` 文件；`dev.Handler` 在无 tag 构建里返回 fallback，生产二进制无 esbuild / fsnotify / websocket |
| `go run .` 自动开发 | 空导入 `dev/autodev` | 默认构建的小型启动器识别 `go run`，缺依赖时按 lockfile 安装，再以 `-tags dev` 重启；安装器走独立 `installcmd` 子进程 |

三种组合均已 `go build` + `go vet` 通过。自动安装链路也经过裁剪：`dev/autodev` 只依赖标准库，`installer` / `installcmd` 不会被默认生产二进制链接，因此 esbuild / goja 不进入发布产物。

依赖图干净度实测（`go list -deps | grep -c "gin-gonic|evanw/esbuild|fsnotify"`）：静态 / 动态两种生产构建**均为 0**。

### 8.3 生产发布流程

```bash
# 1) 构建前端产物（纯 Go，零 Node）。rootDir 是"包含 web/ 的那个目录"；
#    依赖目录与 routes.json 都自动探测
go run ./cmd/wf install ./_examples/basic
go run ./cmd/wf build   ./_examples/basic

# 2) 打进单二进制（零 CGO，可交叉编译）
cd _examples/basic && CGO_ENABLED=0 go build -ldflags "-s -w" -o app .
```

`//go:embed all:web/dist` 在包加载时解析，因此前端构建必须先于 `go build`。单前端应用可以用 `go run ./cmd/wf release ./_examples/basic -- -o app`。默认在同一文件系统的临时目录里构建前端，成功后替换 `web/dist`，再执行 Go 构建。多前端应用可以保留上面的分步流程。

开发时空导入 `dev/autodev` 后，`go run .` 会在接管前检查 `web/package-lock.json`：缺少 `wf_modules` / `node_modules` 时，通过 `go run <module>/dev/autodev/installcmd` 按 lockfile 安装；`WF_AUTODEV_DEPS=0` 只关闭这一步，`WF_AUTODEV=0` 则关闭整个自动开发模式。

---

## 9. 前端约定

前端目录与标准 Vite 项目几乎一致，唯一规范是 SSR 入口导出 `render(url, props)`：

```tsx
// web/src/entry-server.tsx
import React from 'react'
import { renderToString } from 'react-dom/server.browser'
import App from './App'

export function render(url: string, props: Record<string, any>) {
  const html = renderToString(<App {...props} />)
  const head = `<title>${props?.title || 'webfront'}</title>`
  return { html, head }   // 同步返回
}
```

```tsx
// web/src/entry-server.vue.tsx —— 异步同样支持，库已统一 Promise 收口
export async function render(url: string, props: Record<string, any>) {
  const app = createSSRApp(App, props)
  const html = await renderToString(app)
  return { html, head: `<title>webfront Vue SSR</title>` }
}
```

客户端入口读 `__WF_DATA__` 完成真 Hydration（不是 `innerHTML` 覆盖）：

```tsx
const props = JSON.parse(document.getElementById('__WF_DATA__')?.textContent || '{}')
hydrateRoot(document.getElementById('root')!, <App {...props} />)
```

**为什么 `render(url, props)` 这个约定极关键**：若只做路由转发，SSR 阶段前端必须 `fetch` 自己的接口拿数据，凭空多一次 HTTP 回环 + Cookie/Token 透传麻烦。现在 Go 直接把 Props 塞进引擎内存，零网络开销，首屏无需再发 API 请求。

---

## 10. 已知限制与风险

| # | 严重度 | 限制 | 说明与缓解 |
| --- | --- | --- | --- |
| 1 | 🟢 已解 | ~~**dev 下 `.vue` 未接入**~~ | `DevServer` 已接入 `compiler.CompileSFCResult`：SFC 模板/脚本、`<style>` / `<style scoped>` 提取并注入 DOM；组件级 HMR——模板/样式改动走 `rerender` 保留状态，脚本改动走 `reload`，根组件退化为整页刷新（§7.2）。 |
| 2 | 🟡 中 | **goja 不支持 async generator / Intl** | 靠 `Target: ES2017` 兜底；若某依赖运行期硬用 `Intl`（如 i18n 格式化），按 §5.6 接回完整 ES2023 引擎（只需实现 `Renderer`，上层零改动）。 |
| 3 | 🟡 中 | **SSG 页面内容构建期固定** | 动态数据只能靠客户端 hydration 或 API。需要真动态 SSR 的场景请用 `-tags dynamic`。 |
| 4 | 🟢 低 | **`__WF_DATA__` 必须走 `json.Marshal`** | 已在 `assemble` 统一处理（默认转义 `<>&`）。**禁止**用 `fmt.Sprintf` 拼接。 |
| 5 | 🟢 低 | **流式 SSR 未实现** | `renderToPipeableStream` + Suspense 需要 Streams + async 协作，引擎里复杂。当前全部走同步 `renderToString`。 |
| 6 | 🟢 低 | **`ModeIslands` 仅占位** | 枚举值已定义，`client:load` / `client:visible` 指令尚未实现；显式设置时退化为 SSR，自动解析不会选它。 |
| 7 | 🟢 已解 | ~~**`ModeSPA` 仅占位**~~ | 已完整实现：静态资源直出 + `index.html` History fallback；另提供 `SPAHandler()`，可与 SSR 共用同一 engine。 |
| 13 | 🟡 中 | **自动模式依赖 dist 内容** | 残留的 `pages/*.html` 会把形态判成静态。`wf build` 成功后清理固定产物（受管输出目录内）；用户手动放入 dist 的文件需自己清理，或显式写 `Mode`。 |
| 8 | 🟢 低 | **（使用侧）Gin `*` 模式不匹配裸前缀** | 这是 Gin 的行为不是库的问题：`r.Any("/admin/*filepath")` 不含 `/admin`，需补精确路由或建 group。 |
| 9 | 🟢 低 | **未用 `-race` 检测** | `-race` 要求 cgo，与零 CGO 铁律冲突。并发安全靠"池单 VM 单 goroutine"语义保证，已用 4 VM / 500 请求压测零串台。 |
| 10 | 🟢 低 | **`wf dev` 的 Go 热更是重启进程** | Go 无法热替换机器码，重启窗口（2–3s）内请求会失败。只用于开发；线上靠多副本滚动更新，不依赖它。 |
| 11 | 🟢 低 | **SSR 错误页的栈指向打包产物** | goja 报的是 `ssr.js:1482:19`，不是 `App.tsx:12`。要精确到源码行，得给 SSR bundle 生成 source map 并做映射（esbuild 能出，尚未接）。生产构建不输出栈，所以不影响线上。 |
| 12 | 🟢 低 | **开发态错误页依赖 `Config.Dev` / `WF_DEV`** | 普通模式下返回精简的 500。`wf dev` 和启用了 `dev/autodev` 的 `go run .` 会设置 `WF_DEV=1`。 |

---

## 11. 验证记录

### 11.1 构建与静态检查

| 项 | 结果 |
| --- | --- |
| `go build` × 3 组合（默认 / `dynamic` / `dev`） | ✅ 全通过 |
| `go vet` × 3 组合 | ✅ 全通过 |
| `CGO_ENABLED=0` 构建 | ✅ 通过（esbuild / goja / fsnotify / websocket 四个直接依赖 `CgoFiles` 均为 `[]`） |
| 依赖图干净度（esbuild / fsnotify / 任意 Web 框架计数） | ✅ 静态、动态两种生产构建均为 **0** |
| 库模块不依赖任何 Web 框架 | ✅ `go.mod` 仅 4 个直接依赖；间接依赖 32 → **5** |
| 全仓库无引擎后端残留 | ✅ `grep -ri quickjs` 源码零命中（仅文档 §5.6 保留备选记录） |

### 11.2 运行期行为

| 项 | 结果 |
| --- | --- |
| dev server `GET /` | ✅ 200；`/@wf/overlay.js` + 外部 `type=module` `/@wf/boot`，runtime 单独由 `/@wf/client` 加载；有别名 / npm 映射时另带内联 import map |
| dev server `GET /src/App.tsx` | ✅ 200 / 633 B，正确转译为 `React.createElement("div", { className: "app", "data-ssr": "true" }` |
| 动态 SSR `GET /` | ✅ 200 / 473 B / 毫秒级（goja 单次渲染 1.6–4.2 ms） |
| 静态模式（移走磁盘 `web/dist`，纯 embed） | ✅ `/` 200/473B、`/about` 200/477B、`/nope` 404、`client.js` 200/816B、chunk 200/45,279B（gzip） |
| Vue 3 SFC 编译 + SSR（Proxy + 异步 `renderToString`） | ✅ 全在 goja 下跑通（编译期 `@vue/compiler-sfc` 也在 goja 里执行） |
| 条件请求 | ✅ `If-None-Match` 命中返回 304 |

### 11.3 错误前台化（Chromium 实测）

| 场景 | 结果 |
| --- | --- |
| 改坏 `src/main.tsx`（`const broken = ;`） | ✅ 覆盖层弹出：标题"编译失败"、`/src/main.tsx`、代码框 `12 │ const broken = ;` + 红色插入符 |
| 按 `Esc` | ✅ 关闭 |
| 关掉后 `location.reload()` | ✅ 覆盖层重新出现（首屏 import 失败同样前台可见） |
| 点"重新加载" | ✅ 按钮生效 |
| 改回原文件 | ✅ 覆盖层自动消失，无需手动刷新 |
| `throw new Error('boom-runtime')` | ✅ "运行期错误" + `Error: boom-runtime` + 压暗的栈帧 |
| `Promise.reject(...)` | ✅ "未处理的 Promise 拒绝" |
| `import './Broken'`（`Broken.tsx` 有语法错） | ✅ `file` 定位到 `/src/Broken.tsx`，而不是 `Failed to fetch dynamically imported module` |
| SSR 渲染失败（goja 抛错） | ✅ 500 + `text/html` 错误页（标题"SSR 渲染失败"、goja 栈、`no-store`），终端同时打印 |
| 同上但生产态（`Dev=false`） | ✅ 500 + 一句话，栈不出现在响应体里 |
| 覆盖层被页面 CSS 影响 | ✅ 无（Shadow DOM + `z-index: 2147483647`） |

### 11.4 交叉验证：渲染输出逐字节一致

同一路由 `/` 由不同路径产出，用 `cmp` 比对**逐字节相同**：

```
goja 动态 SSR 输出   ==   wf build -prerender 产物（运行期静态服务）
```

（引擎后端移除前还做过一次三方交叉：`完整 ES2023 引擎 == goja == 预渲染产物`，三条路径同样逐字节一致——这也正是后来敢删掉那个后端、只留 goja 的依据。）

这是最关键的一条验证：它同时证明了 ① 构建期预渲染与运行期渲染走的是同一套 `assemble` 逻辑（否则 head/data/script 标签的拼装顺序必然漂移）；② 静态部署可以放心替换动态 SSR；③ 换引擎不会改变任何字节输出。

### 11.5 HMR 协议 v2（Chromium + goja 实测）

| 场景 | 结果 |
| --- | --- |
| 改嵌套 `Counter.vue` 的模板 | ✅ 只重新执行 Counter 边界；按钮计数从 3 保持为 3，无整页刷新 |
| 改 `Counter.vue` 的 `<script setup>` | ✅ `runtime.reload` 生效，新脚本运行（实例重建、计数归零，符合 Vue 语义） |
| 改被导入的普通 `util.ts`（无 accept、路径抵达入口） | ✅ 一条 `full-reload`；boot 重新执行，console 打出边界原因 |
| 改 `.css` | ✅ `type:"css"` 更新，`data-wf-id` 样式标签原位替换，组件状态保留 |
| 一次保存产生 Remove+Create | ✅ 服务端日志 `removed … (pending)` → `queued`；不 prune、不 404，只发一条 batch |
| goja 客户端用例 | ✅ 未知消息/kind、重复 seq、dispose→import 顺序、prune、lost accept、legacy update、connected 能力表全部通过（`dev/runtime_goja_test.go`） |
| 生产 client / SSR 产物 | ✅ `__hmrId` / `import.meta.hot` / `__VUE_HMR_RUNTIME__` / `createHotContext` / `__wfHotCreate` 零命中（`compiler/vue_hmr_test.go`） |

---

## 12. 关键设计取舍

- **包 vs 框架**：选 Go 包 + 极薄 CLI，且**不绑定任何框架**。用户已有自己的路由，库补前端短板而非替换；框架级约定（文件路由等）可日后在包之上叠加。
- **按需付费分包**：核心包只许 import stdlib，且不内置任何框架适配。这是"同一份代码 6.89MB ↔ 15.62MB"的前提，比任何单点优化都有效。
- **`Renderer` 接口而非 `SSRBundle []byte`**：把"执行 JS"从引擎里解耦，静态部署才能不链引擎；同时让引擎可替换、让预渲染复用同一套拼装代码。
- **只留 goja，砍掉双后端**：两个引擎都纯 Go，差价 16.9MB。"能跑通真实框架"优先于"test262 分数"，框架运行期产物经 esbuild 降级后不需要新语法。双后端只增加维护面，价值仅在"万一 goja 不行"——那属于文档里的备选方案，不属于主干代码。
- **`Target: ES2017` 只作用于 SSR**：为引擎降级，不为浏览器降级。代价 0.5%，换来引擎不必追新语法。
- **代码分割用两遍构建**：esbuild 无 `manualChunks`，与其 fork 或换打包器，不如用虚拟 vendor 入口把共享依赖逼出来。收益是缓存粒度而非体积。
- **SSG 而非"模板引擎式 SSR"**：想在运行期把体积压到模板引擎级别，就得放弃通用 JS 执行——那等于不支持 React/Vue。真正的答案是把渲染搬到构建期（SSG），运行期只发静态文件。
- **lockfile 驱动安装**：不重造依赖解析。实测纯 Go 解析会把 `scheduler ^0.23.2` 错解成 `0.28.0-canary`。
- **引擎内核基于 `http.Handler`**：框架无关，Gin/Echo/Chi/net/http 通用。**适配器不进库**——`gin.WrapH` / `echo.WrapHandler` 都是框架自带的，库为此付出 30 个间接依赖不划算（§3.6）。

---

## 13. Roadmap

- **v1.1（补齐开发态与 SPA）**
  - [x] `dev/serveSrc` 接入 `@vue/compiler-sfc` 与 `importmap` 裸模块加载，消除 `.vue` 的 501。
  - [x] `ModeSPA` 落地：History 路由 fallback + `EmbedFS` 的 `index.html`。
  - [x] 配置简化：`Mode` 零值自动解析；`SPAHandler()` 支持同一 engine 的 SSR + SPA 子路径。
  - 单文件转译结果加内存缓存（当前每次请求都重新 Transform）。
- **v1.2（内容与孤岛）**
  - 集成 `goldmark`，支持 `web/content/*.md` + Frontmatter 注入 Props。
  - `ModeIslands`：识别 `client:load` / `client:visible`，服务端只出纯静态 HTML，仅对标记组件生成微型 hydration 脚本。
- **v1.3（性能）**
  - 流式 SSR（`renderToPipeableStream` + Suspense），需要引擎侧 Streams 支持。
  - 预渲染并行化（当前单 goroutine 串行跑路由）。

---

## 14. 环境

- Go **1.27.0**（windows/amd64 实测；全部代码仅用标准库 + 4 个纯 Go 依赖）。
- 直接依赖共 4 个，全部纯 Go 无 cgo：`esbuild`（构建期 + 开发态）、`goja`（动态 SSR）、`fsnotify` + `gorilla/websocket`（开发态）。**不含任何 Web 框架**——Gin / Echo / Chi 由使用者在自己的模块里引入。
- 零 CGO 为前提，`go build` 无需 C 工具链，任意平台交叉编译。
