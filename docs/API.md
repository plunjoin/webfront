# API 行为契约

> 这篇不介绍“怎么用”，只回答**调用之后到底发生了什么**：谁写响应、状态码是什么、错误返回后还能不能写、缓存头是什么。
> 面向已经能跑通、但想精确控制行为的人。第一次接入看 [接入指南](GUIDE.md)。

下文按当前源码（v0.1.10）描述。版本差异见 [§10](#10-版本差异)。

## 1. `New(Config)` 与生命周期

```go
func New(cfg Config) (*Engine, error)
```

`New` 只做组装，不启动服务。唯一的 I/O 是自动模式下的产物探测，且只在 `Renderer == nil` 时发生；探测失败一律当作“没有”，不会让 `New` 报错。

| 步骤 | 行为 |
| --- | --- |
| `BasePath` | 经 `NormalizeBase` 归一化：`""` / `"/"` → `""`；`"site/"` → `"/site"`；`"/site/"` → `"/site"` |
| `Mode` | 零值 = 自动解析：`Renderer != nil` → `ModeSSR`；否则 `pages/**.html` → `ModeSSR`（静态）；否则 `index.html` → `ModeSPA`；都没有 → `ModeSSR` 兜底。显式值原样保留 |
| `Dev` | `cfg.Dev || os.Getenv("WF_DEV") != ""`；后者由 `wf dev` 注入 |
| `EmbedFS` | 非 nil 时，`DistDir` 为空则用 `"dist"`；执行 `fs.Sub(EmbedFS, DistDir)` 得到 `clientFS` |
| `DistDir` | **相对 `EmbedFS` 根**，不是磁盘路径。`//go:embed all:web/dist` → `DistDir: "web/dist"`；embed 在 `web/embed.go` 里嵌 `portal/dist` → `DistDir: "portal/dist"` |
| 校验 | `Renderer == nil && EmbedFS == nil` → 返回 error；其余组合都允许 |
| 存在性 | `fs.Sub` 对 `embed.FS` 是惰性的；`DistDir` 写错或产物为空时通常不会在 `New` 报错，到请求时才 404。自动探测会 `WalkDir("pages")` 并 `Stat("index.html")`，找不到就是没有 |

`Engine` 持有 `Renderer`；`Close()` 会调用 `Renderer.Close()`，并把内部指针置空（可重复调用）。
`SetRenderer(r)` 原子替换渲染器：在途渲染持读锁继续完成，旧渲染器等它们退出后才关闭；
替换后新请求立即使用新实例。它只改变“由谁执行 JS”，不会重新解析 `Mode`。

```go
eng, _ := webfront.New(cfg)
defer eng.Close()
```

## 2. 模式矩阵

`Mode` 可以省略。`New` 在组装时解析出有效模式（`Engine.Mode()` 可读），显式值永远优先。`Mode` 只影响 `ServeHTTP` 的分派；`Render` / `RenderHTML` / `RenderTemplate*` 不看 `Mode`，只看有没有 `Renderer`。

**自动解析顺序（仅当 `Mode == ""`）**

1. `Renderer != nil` → `ModeSSR`（动态 SSR）
2. `clientFS` 里存在任意 `pages/**.html` → `ModeSSR`（预渲染 / 静态）
3. `clientFS` 里存在 `index.html` → `ModeSPA`
4. 都没有 → `ModeSSR`（请求期 404，不提前报错）

| 配置 | 有效模式 | `ServeHTTP` 行为 |
| --- | --- | --- |
| 零值 + `Renderer` | `ModeSSR` | 默认 Props 调 `Render`，动态渲染 |
| 零值 + 无 Renderer + `pages/` | `ModeSSR` | 默认 Props 调 `Render`，服务预渲染页 |
| 零值 + 无 Renderer + 仅 `index.html` | `ModeSPA` | 文件直出 + `index.html` history fallback |
| 零值 + 空 dist | `ModeSSR` | 调 `Render` → 404 |
| 显式 `ModeSSR` | `ModeSSR` | 不论产物，走 `Render`（有 Renderer 动态，否则找预渲染页） |
| 显式 `ModeSPA` | `ModeSPA` | 不论产物，走 SPA（没有 `EmbedFS` / `index.html` 时 404） |
| 显式 `ModeIslands` / 未知值 | 原值 | 未知值退化为 `Render`（SSR 分支） |

> `ModeSPA` + `Renderer` 现在是有效组合：`ServeHTTP` 出 SPA 外壳，显式调用 `Render` / `RenderTemplateTo` 仍然可用 goja。
> 想在同一个 engine 上同时提供 SSR 和某个 SPA 子路径，用 `Engine.SPAHandler()`（§3.4），不要靠自动探测按路由猜。
> 自动识别依赖 `dist` 里的产物。`wf build` 会清掉本次不再产出的 `ssr.js` / `pages/`；手动塞进 `dist` 的旧 HTML 仍需自己清理，或显式写 `Mode` 钉死。

## 3. `Engine` 方法逐个

### 3.1 `ServeHTTP(w, r)`

实现 `http.Handler`。

**BasePath 检查（最先执行）**

- `BasePath == ""`：不检查。
- 请求路径不是 `BasePath` 本身，也不以 `BasePath + "/"` 开头 → `http.NotFound`（纯文本 404），直接返回。

**SPA 分支（有效模式为 `ModeSPA` 时）**

1. `clientFS == nil` → 文本 404：`SPA 模式需要 EmbedFS`。
2. `name = stripBase(r.URL.Path)` 去掉首 `/`；空或 `index.html` 时跳过文件查找。
3. `name` 非空且不是 `index.html`：在 `clientFS` 里找同名文件；找到 → `serveAsset`（200，`Cache-Control: public, max-age=3600`）。
4. 找不到，或路径是 `/` / `/index.html`：回 `index.html`，`Cache-Control: no-cache`；`index.html` 也不存在 → 文本 404。
5. 注意：它服务的是 **整个 dist**，包括 `ssr.js`、`pages/*.html`，不只是 `assets/`。

> SPA 模式下，缺失的 `/assets/foo.js` 也会回 `index.html`（200 + HTML），而不是 404。资源路径写错时，浏览器通常报 MIME 类型 / 语法错误，而不是“资源 404”；排查时先看响应的 `Content-Type`。

**SSR / 静态分支（其他有效模式）**

```go
_ = e.Render(w, r, Page{
    URL:   r.URL.Path,
    Props: map[string]any{"title": "webfront SSR", "path": e.stripBase(r.URL.Path)},
})
```

- 默认 Props 固定，不查库、不鉴权。
- `Render` 的错误被丢弃（`_ =`）；失败响应由 `Render` 自己写。
- 不限制 HTTP 方法：POST / PUT 也会渲染页面。需要方法限制就自己包一层。

### 3.2 `Render(w, r, page) error`

**谁写响应：总是它写。** 成功和失败都写。

URL 解析：

```go
url := page.URL
if url == "" && r != nil { url = r.URL.Path }
url = e.stripBase(url) // /site/about → /about
```

**有 Renderer（动态）**

1. 调 `RenderHTML(url, page)`。
2. 失败：
   - 删除 `Content-Length`，设 `Cache-Control: no-store`；
   - 生产态（`dev == false`）：`http.Error(..., 500)`，纯文本，不泄露栈；
   - 开发态（`Config.Dev` / `WF_DEV`）：整页 HTML 错误页，500，带 goja 栈；
   - 返回原始 `error`。
3. 成功：
   - `Content-Type: text/html; charset=utf-8`；
   - **显式 `WriteHeader(200)`**（覆盖 Gin `NoRoute` 预设的 404）；
   - 写完整 HTML；
   - 返回 `nil`。

**无 Renderer（静态）**

委托 `servePrerendered`：

1. `p := strings.Trim(url, "/")`。
2. `p == ""` → 候选只有 `pages/index.html`；否则候选 `pages/<p>.html` 和 `pages/<p>/index.html`。
3. 命中 → `serveAsset`，200，`Cache-Control: public, max-age=60`（ETag / 304 / gzip 照常）。
4. 全不命中 → `http.Error("404 page not found: ...", 404)`，**返回 `nil`**。

> **静态模式的 404 返回的是 `nil`**。调用方不能靠 `err != nil` 判断失败；此时响应已经写成 404。如果要在 miss 时做自定义 fallback，只能在调用前自己判断文件是否存在（没有公开 API），或者直接改用 `ServeHTTP` / SPA。需要“渲染失败换一张页面”的场景，请用 `RenderHTML`。

**调用约定**

- `Render` 返回 err 时，**不要再写响应**。常见错误是：

  ```go
  if err := eng.Render(w, r, page); err != nil {
      http.Error(w, "fallback", 500) // 响应已经写过，这里只会追加/无效
  }
  ```

- 要自定义错误页 / fallback → `RenderHTML` + 自己写。
- `page.Props` 不可 JSON 序列化时，`RenderHTML` 会返回 marshal error；`Render` 把它当渲染失败，写 500。

### 3.3 `RenderHTML(url, page) (string, error)`

**不写响应。** 只返回拼装好的完整 HTML。

| 项目 | 行为 |
| --- | --- |
| `Renderer == nil` | 返回 error：`静态模式无渲染器（页面应由 wf build -prerender 预先生成）` |
| `url` | 为空时用 `page.URL`；**不做 `stripBase`** |
| `page.Props` | `json.Marshal`；nil map → `null`；channel/func/NaN → error |
| 渲染 | `Renderer.RenderHTML(url, propsJSON)`；错误原样返回 |
| 拼装 | `assemble(head, html, page)`，见 §5 |
| 响应头 | 不设置；调用方自己设 `Content-Type` / 状态码 |

**BasePath 注意**：挂在 `/site` 下时，`Render` 会自动剥前缀；`RenderHTML` 不会。直接调用时传前端视角的路径（`/about`），不要传 `r.URL.Path`（`/site/about`）。

**模板引擎快捷方式**

```go
html, err := eng.RenderTemplate("Home", HomeData{Title: "首页"})
err = eng.RenderTemplateTo(w, r, "Home", HomeData{Title: "首页"})
```

| 方法 | 写响应 | 行为 |
| --- | --- | --- |
| `RenderTemplate(name, data) (string, error)` | 否 | `data` 为 nil → `{}`；struct / map → JSON 对象；其他类型（数组、字符串等）→ error。内部调 `RenderHTML(name, Page{URL: name, Props: props})` |
| `RenderTemplateTo(w, r, name, data) error` | 是 | 先序列化；失败时自己写 500（开发态错误页）并返回 error；成功时走 `Render`，写 200 + HTML |

`name` 就是传给 SSR 入口 `render(name, props)` 的第一个参数，可以是组件名、文件路径或任意模板键。纯 HTML 模板用法只需要 `Config{Renderer: pool}`：不设 `EmbedFS` 时自动判为动态 SSR，也不会注入客户端脚本；`Mode` / `ClientScript` 都不用写。

### 3.4 `StaticHandler()` / `SPAHandler()`

**谁写响应：它们写。**

`StaticHandler()` 用于服务 `EmbedFS` 里的客户端产物。

| 情况 | 行为 |
| --- | --- |
| `clientFS == nil` | 文本 404：`no embedded client filesystem` |
| 路径 | `stripBase(r.URL.Path)` 去首 `/`；空 → `index.html` |
| 文件不存在 | 文本 404：`not found: <name>` |
| 命中 | 200；`Cache-Control: public, max-age=3600`；ETag / 304 / gzip |
| 目录 | 不列目录；打开目录后读取失败 → 404 |
| `HEAD` | 写头，不写 body |
| `Range` | 不支持（没有走 `http.ServeContent`） |

它服务整个 `clientFS`，所以 `mux.Handle("/assets/", eng.StaticHandler())` 之外，也可以挂 `/` 来直出所有嵌入文件。SPA 形态通常直接用 `ServeHTTP`，不需要额外挂 `StaticHandler`。

**`SPAHandler()`** 只做 SPA 分派，与有效 `Mode`、`Renderer` 都无关。它让同一个 engine 可以默认走 SSR，再把某个子路径交给纯客户端路由：

```go
mux.Handle("/assets/", eng.StaticHandler())
mux.Handle("/app/", eng.SPAHandler()) // 子路径 SPA
mux.Handle("/", eng)                  // 其余走 SSR / 静态
```

契约与 `ServeHTTP` 的 SPA 分支完全相同：

- 先做 BasePath 检查；前缀外 → 404。
- 路径剥 BasePath 后查 `clientFS`；命中真实文件 → 200 + `Cache-Control: public, max-age=3600`（ETag / 304 / gzip 照常）。
- 未命中 → 回 `index.html`，`Cache-Control: no-cache`；`index.html` 或 `clientFS` 不存在 → 文本 404。
- 服务的是整个 `dist`（包括 `ssr.js`、`pages/*.html`），子路径挂载时注意暴露面。
- 调用方不要把 `Config.BasePath` 用 `http.StripPrefix` 再剥一遍；handler 内部已经处理。

### 3.5 `Static() bool` / `Mode() Mode` / `BasePath() string` / `Close() error` / `SetRenderer`

- `Static()`：`Renderer == nil` 时为 true。它只表示“没有 JS 渲染器”；自动模式可能把这种 engine 解析成 SPA，判形态请用 `Mode()`。
- `Mode()`：返回 `New` 解析后的有效模式。`ModeSSR + Static()` = 预渲染/静态；`ModeSSR + !Static()` = 动态 SSR。
- `BasePath()`：返回归一化后的前缀（挂根时 `""`）。
- `Close()`：有 Renderer 时调用其 `Close()`；否则返回 nil。可重复调用。
- `SetRenderer(r Renderer) error`：原子替换渲染器并关闭旧实例（`r` 与旧实例相同时不关闭）；传 nil 卸载。在途渲染完成后才会关闭旧池，不会把正在执行的 goja VM 回收掉。不重新解析 `Mode`。

## 4. URL 与 BasePath 规则

| 场景 | 是否剥前缀 |
| --- | --- |
| `ServeHTTP` 前缀检查 | 不匹配直接 404；匹配后交给后续逻辑 |
| `Render` 的 `page.URL` / `r.URL.Path` | 剥 |
| `RenderHTML` 的 `url` | 不剥 |
| `StaticHandler` / `SPAHandler` 取文件 | 剥 |
| SPA 文件 / `index.html` 查找 | 剥 |
| 预渲染页面查找 | 剥（因为来自 `Render`） |

前端代码的约定：**路由始终写前端视角的路径**。挂在 `/site` 时，前端仍然是 `/about`、`/users/1`；不要写 `/site/about`。

自动补前缀的资源：

- 默认客户端脚本：`ClientScript` 为空，且 `EmbedFS` 里确实存在 `assets/client.js` 时，注入 `<BasePath>/assets/client.js`。
- 显式 `ClientScript`：以 `/` 开头且尚未带 `BasePath + "/"` 时，前面补 `BasePath`；`"-"` 关闭注入。
- 自动注入的 CSS：`<BasePath>/assets/client.css`。
- 前端 `entry-server` 自己返回的 `<link href="/assets/...">` **不会**被改写。子路径部署时，入口里不要写死绝对路径；用 `import './x.css'` 让库自动注入，或写相对路径。

`wf build -base /site` 只影响构建产物里的资源 URL；它不会创建目录、不会改路由、不会影响 Go 的挂载点。

## 5. HTML 拼装（`assemble`）

最终结构：

```html
<!doctype html><html{HTMLAttrs}><head>
  {head}{HeadHTML}
  <script id="__WF_DATA__" type="application/json">{propsJSON}</script>
</head><body{BodyAttrs}>
  {html}
  <script type="module" src="{clientScript}"></script>
</body></html>
```

规则按顺序：

1. **Title**：`page.Head.Title != ""` 且 `head` 中不含子串 `<title` → 在前面插入 `<title>转义后的标题</title>`。
2. **Description**：`page.Head.Description != ""` 且 `head` 中不含 `name="description"` / `name='description'` → 追加 `<meta name="description" content="...">`。
3. **CSS**：`clientFS` 中存在 `assets/client.css`，且 `head` 不含子串 `assets/client.css` → 追加 `<link rel="stylesheet" href="{BasePath}/assets/client.css">`。
4. **自定义 head**：`page.HeadHTML` 原样追加到 `head` 末尾（在数据脚本之前），用于 viewport / favicon / robots 等标签。
5. **数据**：`json.Marshal(page.Props)` 写入 `__WF_DATA__`。`encoding/json` 默认把 `<`、`>`、`&` 转义成 `\u003c`、`\u003e`、`\u0026`，防止 `</script>` 注入。
6. **客户端脚本**：`clientScript()` 非空时，用 `strings.Replace` 在第一个 `</body>` 前插入 `<script type="module" src="...">`。

补充：

- `assemble` **不添加** `<div id="root">`；hydration 根节点由 `entry-server` 的 `html` 提供。
- `Page.HTMLAttrs` / `BodyAttrs` 原样拼到 `<html>` / `<body>` 开标签（空串不留多余空格），调用方负责转义；`lang="zh-CN"`、`class="..."` 等都由此设置。`HeadHTML` 用于 charset / viewport / favicon 等自定义标签。`assemble` 本身仍不主动添加 charset / viewport。
- `props` 为 nil → `__WF_DATA__` 内容是 `null`，不是 `{}`。
- 客户端脚本是 `type="module"`（天然 defer）；无论客户端产物是 ESM 拆分还是单文件 IIFE，都能执行。

## 6. 静态资源、缓存与压缩

`serveAsset` 是所有嵌入资源（静态文件、预渲染页、SPA 外壳）的统一出口。

| 内容 | `Cache-Control` | 备注 |
| --- | --- | --- |
| `StaticHandler` 命中 | `public, max-age=3600` | 带 content hash 的 chunk 适合长缓存 |
| SPA 模式命中真实文件 | `public, max-age=3600` | 同上 |
| SPA 外壳 `index.html` | `no-cache` | 保证发版后能拿到新资源 |
| 预渲染页面 | `public, max-age=60` | 页面内容可能随发版变 |
| 动态 SSR 页面 | 不设置 | 由调用方决定 |
| `Render` 失败响应 | `no-store` | 先删 `Content-Length` 再写 |

ETag / 304：

- ETag = 内容 sha1 前 8 字节的十六进制，带双引号，如 `"a1b2c3d4e5f60708"`。
- 请求带 `If-None-Match` 且值包含该 ETag（子串匹配，兼容 `W/"..."`）→ 304，无 body。
- 不支持 `If-Modified-Since` / `Last-Modified`。

gzip：

- 仅当 MIME 可压缩（`text/*`、javascript、json、xml、svg）且原始体积 ≥ 1024 字节，并且压缩后确实更小。
- 命中 `Accept-Encoding: gzip` → 发压缩体，设 `Content-Encoding: gzip`，并设 `Vary: Accept-Encoding`。
- 资源在进程内首次读取时缓存（`sync.Map`），gzip 副本也只生成一次；嵌入资源在进程生命周期内不会变。

MIME：先查系统 `mime.TypeByExtension`，补了 `.js/.mjs`、`.css`、`.html`、`.json/.map`、`.svg`、`.woff2` 的兜底。

## 7. `routes.json` 与预渲染

### 7.1 格式

```go
type Route struct {
    Path  string         `json:"path"`
    Props map[string]any `json:"props"`
}
```

```json
[
  { "path": "/", "props": { "title": "首页" } },
  { "path": "/about", "props": {} }
]
```

- 顶层必须是数组；BOM 会被去掉。
- `path` 必填；**空字符串会被静默跳过**（`if rt.Path == "" { continue }`）。
- 未知字段被 `encoding/json` 忽略；写成 `"url"` 不会报错，但 `Path` 为空 → 不生成页面。
- `props` 可省略；省略时传给 `render` 的是 `null`。

### 7.2 输出映射

```go
func PageFile(url string) string {
    p := strings.Trim(url, "/")
    if p == "" { return "pages/index.html" }
    return "pages/" + p + ".html"
}
```

| URL | 文件 |
| --- | --- |
| `/` | `pages/index.html` |
| `/about` | `pages/about.html` |
| `/docs/intro` | `pages/docs/intro.html` |
| `/a/b/` | `pages/a/b.html` |

同名路由后写覆盖前写；没有重复检测。

### 7.3 构建期行为

- `PrerenderWithBase` 用 `jsruntime.New(bundle, 2)`（2 台 VM）逐条渲染；单次 5s 超时。
- 任一条失败 → 返回已写文件和 error；CLI 打印错误并以 1 退出。**可能留下部分 `pages/*.html`**。
- `clientScript` 默认 `/assets/client.js`；CLI 传的是 `<base>/assets/client.js`。
- 若 `outDir/assets/client.css` 存在，会把 `outDir` 挂成临时 `EmbedFS`，让 `assemble` 自动注入 CSS `<link>`。
- `-base` 会作为 `Config.BasePath` 传给预渲染引擎，影响自动注入的脚本/CSS 前缀；页面文件名不受影响。

### 7.4 运行期查找

`servePrerendered` 的候选顺序：

1. `/` → `pages/index.html`
2. 非根 → `pages/<trim 后的路径>.html`
3. 再尝试 `pages/<trim 后的路径>/index.html`
4. 都没有 → 404

预渲染产物里没有“通配 / fallback”；这是静态 `Render` 的硬边界。要在未命中时回 SPA 外壳，必须在路由层显式挂 `Engine.SPAHandler()`（§3.4），`Render` 本身不会自动回退。

## 8. 构建入口与产物

### 8.1 入口探测

| 入口 | 顺序 |
| --- | --- |
| SSR | `src/entry-server.tsx` → `.ts` → `.jsx` → `.js` → `src/entry-server.vue.tsx` → `.vue.ts` → `.vue.jsx` → `.vue.js` |
| 客户端 | `src/entry-client.tsx` → `.ts` → `.jsx` → `.js` → `src/main.tsx` → `.ts` → `.jsx` → `.js` |

- 客户端入口找不到 → `wf build` 报错退出（退出码 1）。
- SSR 入口找不到 → `hasServer = false`：跳过 `ssr.js` 和预渲染，产出纯 SPA；即使没传 `-mode spa`。
- `-mode spa` → 无论有没有 SSR 入口都跳过 SSR。
- `-mode template` → 只要求 SSR 入口；不检查客户端入口，不产 `index.html` / `assets/` / `pages/`，只写 `ssr.js`。未知 `-mode` → 退出码 1。

### 8.2 产物布局

```
<distDir>/
├── ssr.js                  # 仅 SSR bundle 存在时
├── assets/
│   ├── client.js           # 入口
│   ├── client.css          # 入口 import 了 CSS 时
│   ├── logo-<hash>.svg     # 入口 import 的静态资源（图片 / 字体 / wasm）
│   └── chunks/*.js         # -split=true（默认）时的 vendor / 动态 chunk
├── index.html              # 非 template 模式生成
└── pages/*.html            # 预渲染时（template 模式不产）
```

- `index.html` 固定包含 `<div id="root"></div>` 和 `<script type="module" src="<base>/assets/client.js">`；存在 `assets/client.css` 时加 `<link>`。
- `-split=false` → 单文件 IIFE：`assets/client.js`，没有 chunks；入口 import 的 CSS 与静态资源仍会落盘为 `client.css` / `<name>-<hash>.<ext>`，不会丢样式。
- `-mode template` → 只产 `ssr.js`；没有 `assets/` / `index.html` / `pages/`，也不要求客户端入口。`-split` 与 `-prerender` 在这条路径下不生效。
- `-out` 指定输出目录；相对路径相对**当前工作目录**（不是 `webDir`）。
- **`wf build` 只清理自己管理的固定产物**：成功后按需删除本次不再产出的 `ssr.js`、`pages/`，template 模式还会删 `index.html` / `assets/`；本次没产 CSS 时，旧的 `assets/client.css` 也会先删掉，避免外壳继续引用过期样式。清理只在产物目录位于前端工程内部时执行。单前端发布可用 `wf release`，默认会用新产物替换整个 `web/dist` 并保留 `.gitkeep`。需要发布的静态文件放在 `web/public`。

### 8.3 `wf install` 的输入

- 只读 `<webDir>/package-lock.json`；不读 `package.json` 的依赖声明。
- lockfile 必须有 `packages` 映射（npm v7+ 生成的格式）；没有 → `lockfile has no packages (run npm install first)`。
- 读取每个包的 `resolved` + `integrity`，16 并发下载 `.tgz`，校验 sha512，解压到 `<webDir>/<modulesDir>/.store/<name>@<version>/`。
- 已存在 `package.json` 的包会跳过（不重复下载）。
- 最后写 `.store/manifests/<project-key>.json`（`<目录名>-<绝对路径哈希前 8 位>.json`），记录本工程 lockfile 的包与根依赖；再把 `manifests/*.json` 合并写回 `.store/manifest.json`，供旧读取方与人工排查。
- 多个工程共用同一个 store 时，先后 `wf install` 不再互相覆盖：读取优先本项目 manifest，不存在才回退合并版。合并版遇到同名 root 依赖不同版本时保留先读到的版本并打印冲突提示；各工程仍以自己那份为准。
- 不做版本解析：`package.json` 里的 `^` / `~` 由 npm 生成 lockfile 时解析，`wf install` 只负责精确拉取。

## 9. CLI 契约

### 9.1 退出码

`cli.Run(args) int` 不调用 `os.Exit`：

| 情况 | 退出码 |
| --- | --- |
| `help` / `-h` / `--help` | 0 |
| 无参数 | 1（打印 usage） |
| 未知命令 | 1 |
| flag 解析失败 | 2 |
| 子命令成功 | 0 |
| 子命令业务失败 | 1 |

`cmd/wf` 只是 `os.Exit(cli.Run(os.Args[1:]))`。

### 9.2 目录解析

- `rootDir` 默认 `.`。
- `webDirOf(root)`：`root/web` 存在且是目录 → 用它；否则用 `root`。
- `-modules auto`：优先选已有 `.store/manifest.json` 的 `wf_modules` / `node_modules`；否则选已存在的目录；都没有 → `wf_modules`。
- `-prerender auto`：`<webDir>/routes.json` 存在 → 启用；`-` / `off` / `none` → 关闭；显式路径 → 原样使用。
- 自动预渲染但没有 SSR bundle → 打印提示并跳过；显式 `-prerender` 但没有 SSR bundle → 报错退出 1。
- `<webDir>/public` 存在 → 构建成功后把其中的普通文件按相对路径复制进产物目录；在所有构建产物之后复制，**同名文件以 public 为准**。`-no-public` 关闭。产物目录落在 `public/` 内时拒绝复制并退出 1（否则会递归）。

### 9.3 `wf build` 的依赖检查

依赖目录为空且存在 `package-lock.json` → 打印“先 install”并退出 1。没有 lockfile 时不在这里拦截，后续 esbuild 会报解析错误。

### 9.4 `wf dev`

- `rootDir` 是应用目录（`main.go` 所在目录），不是 `web/`。
- 默认 `go build -tags dev <dir>`，然后运行 `<binary> dev`。
- 监听 `-watch`（默认 `go.mod` 所在目录），忽略 `node_modules` / `wf_modules` / `dist` / `vendor` / `.git` / `*_test.go`。
- 子进程环境追加 `WF_DEV=1`。
- 编译失败不杀旧进程；子进程 panic 退出后，改代码会重新拉起。
- 实现位于 `dev/supervise`（`supervise.Run` / `supervise.Options`）：它依赖 fsnotify，只应被 CLI / tools 导入，不要放进线上服务。

### 9.5 `dev.Handler` 与 dev server 选项

应用侧统一接线（生产与 dev 用同一份代码，不需要 build tag）：

```go
admin := dev.Handler("web/admin", webui.AdminHandler, dev.WithBasePath("/admin"))
portal := dev.Handler("web/portal", func() http.Handler { return webui.PortalHandler(db) })
```

- 无 tag 构建：直接返回 `fallback()`；`fallback` 为 nil 或返回 nil 时给 404，不碰磁盘。
- `-tags dev`：在 root（前端工程目录）上启动 DevServer 并返回它的 handler；`fallback` 不执行，启动失败 panic。
- `fallback` 必须是构造器（`func() http.Handler`），且应惰性构造 Engine：dev 构建里它不会被执行。
- `-tags dev` 仍会编译 fallback 所在的包；`//go:embed dist` 的包按 [GUIDE §6.1](GUIDE.md) 拆成 `!dev` 声明 + dev 空 FS 桩。
- `dev.NewDevServer(root string, opts ...dev.Option)` 仍在 `-tags dev` 构建里可用；选项在依赖探测之前应用，对 `dev.Handler` 同样生效。

| 选项 | 默认 | 契约 |
| --- | --- | --- |
| `WithBasePath(p)` | 无前缀 | 归一化为 `""` 或 `/admin`；壳 HTML、import map、HMR WebSocket、探活/错误端点与广播 path 全部带前缀。`Handler()` 同时接受带前缀与已 `StripPrefix` 的请求 |
| `WithModulesDir(dir)` | 自动探测 | 显式目录（相对 root 或绝对路径）优先；默认依次看 `<root>/wf_modules`、`<root>/node_modules` 的 manifest 与可用目录，再逐级向上找 `<parent>/wf_modules`，都没有则 `node_modules` |
| `WithAliasRoot(dir)` | 项目根 | 扩大 `/@fs/` 与共享别名的可服务边界（相对 root 或绝对路径）。共享目标是 `../shared` 时通常传共同父目录 `..`；默认行为不变，边界外仍拒绝 |
| `WithExternal(specs...)` | 所有 root 依赖 | 按包名匹配（含子路径）；命中项在 `/@deps` 打包时保持裸导入，由 import map 复用同一份。传空参数关闭自动外置；入口包自身内部的导入不外置 |
| `WithDefine(map)` | `process.env.NODE_ENV="development"`；Vue 依赖自动补 `__VUE_*__` | 合并进 dev 的所有 esbuild 构建/转译 define，调用方同名项优先 |
| `WithPublicDir(dir)` | `<root>/public` | 未命中内部路由的请求回退到该目录：文件按 URL 原样返回（`no-cache`，支持 `Last-Modified`/304），目录请求回目录下的 `index.html`，找不到才回 SPA 外壳。相对 root 或绝对路径均可；传空串关闭。根路径永远给 HMR 外壳，`public/index.html` 顶不掉开发入口 |
| `WithAdapters(adapters...)` | Vue（`adapter/vue` 内置） | 追加框架适配器（`adapter.Adapter`：`Name` / `Extensions` / `SelfAccepts` / `HMRKind`）。扩展名监听、HMR 边界、update kind 与 `connected.capabilities` 统一由注册表驱动；同扩展名后注册者胜出 |
| `WithSSR(entry, factory)` | 关闭 | `entry` 为项目相对路径，`factory` 通常来自 `dev/ssr.Factory(workers)`。两者必须同时给出，否则 `NewDevServer` 返回 error。启动时同步编译一次，之后每次变更异步重编译并原子换池；编译失败保留上一版 |
| `WithHTMLShell(fn)` | 默认外壳 | `fn` 为 `dev.ShellFunc`：`func(dev.ShellData) ([]byte, error)`，返回整页骨架。自定义外壳自行决定 title / meta / `<html>` / `<body>` 属性位置 |
| `WithHTMLShellFile(path)` | 无 | 用磁盘 HTML 文件作骨架（相对 root 或绝对路径）；自动剥离其中指向生产 `client.js` / `client.css` 的标签 |

外置 CJS 依赖里的 `require("react")` 会被改写成顶部静态 `import * as`，不留下浏览器无法执行的 `__require()`。`/@deps/<pkg>/<file>.css`（如 `nprogress/nprogress.css`）返回"导入即注入 `<style>`"的 ESM，而不是当 JS 入口打包。

`compiler.BuildProfile.AliasRoot` 是生产构建的同一开关：`BuildSSRWithOptions` / `BuildClient*WithOptions` 在它非空时允许 `tsconfig` `paths` 目标落在该目录内（共享目录是 `../shared` 时传 `..`）；留空时仍限制在项目根。`dev.WithAliasRoot` 在开发态 SSR 中会把该值传给 `BuildProfile.AliasRoot`。

### 9.6 `DevServer.RenderPage` 与开发态 SSR

`dev.Handler` 适合“所有页面共用一个外壳”的场景。需要按路由给 title / props / SSR
开关时，保留 `*DevServer` 并自己分派页面请求：

```go
ds, err := dev.NewDevServer("web/portal",
    dev.WithSSR("src/entry-server.vue.ts", devssr.Factory(2)),
    dev.WithHTMLShell(renderShell),
)
if err != nil { return err }
defer ds.Close()

assets := ds.Handler()
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
    if devAssetPath(r.URL.Path) { // /src/、/@fs/、/@deps/、/@wf/、/__wf_
        assets.ServeHTTP(w, r)
        return
    }
    ds.RenderPage(w, r, dev.Page{
        URL:         r.URL.Path,
        Title:       "作品广场 · Olai",
        Description: "…",
        Props:       map[string]any{"locale": "zh-CN"}, // → __WF_DATA__
        Bootstrap:   map[string]any{"locale": "zh-CN"}, // → __WF_BOOTSTRAP__
        SSR:         r.URL.Path == "/",
        HTMLAttrs:   `lang="zh-CN"`,
        BodyAttrs:   `class="plaza-body"`,
        HeadHTML:    `<meta name="theme-color" content="#f6f8fc">`,
    })
})
```

`RenderPage` 只接受页面请求；模块、HMR 与 `/@fs` / `/@wf` 资源必须先交给
`ds.Handler()`。子路径挂载时先剥掉 `WithBasePath` 前缀再判断。

`Page` 字段契约：

| 字段 | 契约 |
| --- | --- |
| `URL` | 传给 SSR `render(url, props)` 的 URL；为空时取 `canonicalPath(r.URL.Path)` |
| `Title` / `Description` | 模板/默认外壳替换对应标签；自定义 `ShellFunc` 通过 `ShellData` 自行使用 |
| `Props` | SSR 页面写入 `<script id="__WF_DATA__">`，也是传给 SSR 的 props；必须可 JSON 序列化 |
| `Bootstrap` | 非 nil 时写入 `<script id="__WF_BOOTSTRAP__">`；SPA 页面用它传初始数据 |
| `SSR` | true 且配置了 `WithSSR` 时先 SSR；未配置 `WithSSR` 返回 500；构建失败（renderer=nil）退回 SPA 外壳 |
| `HTMLAttrs` / `BodyAttrs` | 属性片段由调用方自行转义；模板/默认外壳追加到 `<html>` / `<body>` |
| `HeadHTML` | 仅模板/默认外壳自动注入 head；自定义 `ShellFunc` 拿到该字段自行放置 |

- SSR 渲染错误 → `RenderPage` 写 500（响应体是纯文本错误，不写 devui 错误页），并把错误记入 `/__wf_error`。
- 数据脚本都用 `json.Marshal` 输出，`<` / `>` / `&` 被 Unicode 转义，`</script>` 无法提前闭合。
- `ShellData.SSR` 表示这次是否成功走了 SSR；`HTML` / `SSRHead` 是已渲染片段；`Request` 是原始请求（只读，不要跨 goroutine 保存）。
- 骨架可包含 `<!--wf-head-->` / `<!--wf-body-->` / `<!--wf-scripts-->`，服务端原位替换；没有占位符时自动注入 `</head>` / `</body>` 前，并把空的 `<div id="root"></div>` 替换成 SSR 片段。
- `SSRStatus()` 返回 `{entry, rendererReady, builds, failed, lastError}`；`builds` 只统计成功次数。`Close()` 会等待后台 goroutine 退出并关闭当前渲染池。
- `dev/ssr.Factory` 在普通构建返回 nil、`-tags dev` 下返回 `jsruntime.Pool` 工厂；因此 SSR 的引擎链接成本只落在真正调用它的 dev 构建。

### 9.7 `webassets` 契约

`github.com/plunjoin/webfront/webassets` 是应用侧的产物桥接包，默认不要求 `dist` 存在：

```go
func SetFS(name string, f fs.FS)
func SetProvider(fn func(string) (fs.FS, bool))
func Open(name string) (fs.FS, error)
```

- `SetFS` 注册 release overlay 产出的 `embed.FS`；`wf release` 生成的 `init()` 会直接调用它。`name` 统一 `filepath.Clean` 后转 slash 作为 key。应用侧 `<root>/webassets/webassets.go` 只需让该包存在（可以只有 `package webassets`），并由 main 包空导入，供 overlay 注入。
- `SetProvider` 注册兜底提供者，适合应用自己桥接多个 `embed.FS`；回调收到的同样是 clean / slash 后的 name。
- `Open(name)` 按顺序查找：`SetFS` 注册项 → `SetProvider` 返回的 FS → 当前工作目录下的 `name` 目录（`os.DirFS`）。磁盘分支会先 `Stat`，不存在或不是目录返回 error。
- `wf release` 通过 `go build -overlay` 临时注入应用侧 `webassets/overlay_assets.go`；生成的 `init()` 用 `fs.Sub` 定位产物根，再调用 `webfrontassets.SetFS("<out>", root)`。源码树只保留不含 `//go:embed` 的桥接 `webassets.go`。
- 普通 `go build` / `go run .` 不读取 overlay，也不要求 `dist`；`Open` 走磁盘分支。生产二进制要内嵌产物，必须使用 `wf release`，或由应用自己维护 `embed`。

### 9.8 `wf sync`

`wf sync [rootDir]` 只服务 `wf.config.json` 的 embed 占位，不接受任何构建选项。

- 没有 `wf.config.json` → 退出 1；配置解析 / 校验失败 → 退出 2。
- 对每个声明了 `embed` 的 frontend，按 `embed.patterns`（省略时取 `<out>` / `<dir>/dist`）创建缺失目录，并写入空 `.gitkeep`；已存在的 `.gitkeep` 不覆盖。
- 只读 `wf.config.json`，不安装依赖、不构建前端、不生成 overlay、不修改源码。
- 成功退出 0，并打印 `✅ embed 占位已按 wf.config.json 同步`。

## 10. 版本差异

### v0.1.9 → v0.1.10：多前端配置、overlay embed 与共享别名根

- 项目根新增 `wf.config.json`：`frontends[]` 描述多个前端（`dir` / `out` / `mode` / `base` / `modules` / `split` / `noPublic` / `embed`）。`wf build` 按声明顺序构建全部前端；`wf release` 构建后执行一次 `go build`。配置模式拒绝单前端的 `-mode` / `-out` / `-prerender` / `-base` / `-split` / `-no-public`。
- `wf sync [rootDir]` 只读配置，为 `embed.patterns` 创建缺失目录和 `.gitkeep`；不安装、不构建、不生成 overlay。
- 配置里的 `embed` 让 `wf release` 生成临时 `-overlay`：虚拟 `webassets/overlay_assets.go` 替换成 `//go:embed` + `fs.Sub` + `SetFS`，产物通过硬链接进入临时目录；源码树不落 embed 文件，用户已有的 `-overlay` 会合并。
- 新增 `webassets` 包：`SetFS(name, fs)`、`SetProvider(fn)`、`Open(name)`；`Open` 先查注册 FS，再问 provider，最后读当前工作目录的 `name` 目录。`name` 统一 `Clean` 后转 slash。普通 `go build` / `go run .` 不要求 dist。
- 新增 `dev.WithAliasRoot(dir)` 与 `compiler.BuildProfile.AliasRoot`：默认仍以项目根为别名边界；设置（如 `..`）后允许 `tsconfig` `paths` 目标落在该共同父目录内（如 `../shared`），dev 用 `/@fs/` 服务，生产构建同样放行；边界外仍拒绝。
- `go run .` 在接管前按 `package-lock.json` 自动安装缺失依赖；`WF_AUTODEV_DEPS=0` 只关闭自动安装，`WF_AUTODEV=0` 关闭整个接管。示例 `_examples/basic` 支持 `PORT` 环境变量。

### v0.1.8 → v0.1.9：发布构建与 `go run .` 自动开发模式

- 新增 `wf release [flags] [appDir] [-- go build 参数...]`：按需安装依赖，前端构建成功后才替换 `web/dist` 并执行 `go build`；失败保留旧产物，`dev` tag 会被拒绝。`-out` 用于应用自定义嵌入目录。
- 新增 `dev/autodev`：空导入后，普通 `go run .` 自动以 `-tags dev` 重启本地包，获得 DevServer 与前端 HMR；`WF_AUTODEV=0` 关闭。
- `dev` / `dev/supervise` 的文件监听跳过 `.wf-release-*`，避免 Windows 监听句柄阻塞发布暂存目录的替换与清理。

### v0.1.7 → v0.1.8：URL 规范化、CSS 边界与开发态 SSR

- 目录 / index / 文件尾斜杠请求返回 302 到 canonical 模块 URL，query 保留、basePath 保留；`ServeMux` 的 clean-path / 补斜杠重定向也补挂载前缀，透传 `Hijack` / `Flush`。
- CSS 顶层 `@import` 变成 JS 模块 import（每个 CSS 文件独立 HMR 边界）；条件 `@import` 保留原文并排除出模块图；相对 `url()` 改写成 `/@wf/asset/`。
- 新增 `dev.WithSSR` / `dev.SSRRenderer` / `dev.SSRRendererFactory` / `dev/ssr.Factory`：开发态 SSR bundle 后台重编译、原子换池、失败保留旧版、恢复整页刷新；`DevServer.SSRStatus()` 暴露状态。
- 新增 `dev.WithHTMLShell` / `dev.WithHTMLShellFile` / `dev.Page` / `dev.ShellData` / `dev.ShellFunc` / `DevServer.RenderPage`：开发页可按路由定制骨架、title、props 与 SSR 开关。
- 新增 `webfront.Page.HTMLAttrs` / `BodyAttrs` / `HeadHTML` 与 `Engine.SetRenderer`：生产引擎可直接设置 `<html>` / `<body>` 属性、追加 head 标签，并原子热换渲染器。
- `jsruntime` shim 增加 no-op `console`，修复 Vue development runtime 在 goja 中 `console is not defined` 的 `ReferenceError`。

### v0.1.6 → v0.1.7：HMR 协议 v2、模块图与静态资源

- dev HMR 升级到协议 v2：`connected` 握手携带 `protocol` / `buildId` / `capabilities`；一次防抖窗口只发一条 `batch`（单调 `seq`、`updates`、`prunes`），客户端严格按序执行并兼容旧消息。
- 新增 `module` 包：`CanonicalID` 统一项目根相对身份，Windows 大小写不敏感；`Graph` 维护 `Node{Version,Hash,SelfAccept,HMRKind,Imports,Importers}` 与反向索引，HMR 沿 importers 冒泡到最近边界。
- Vue SFC 组件级热替换：`CompileSFCResultWithOptions(..., SFCOptions{HMR:true})` 注入 `__hmrId` / `__file` 与 `accept`；模板/样式改动走 `rerender` 保留状态，脚本或依赖变化走 `reload`。生产构建不注入 HMR。
- 静态资源：dev 下 `.svg` / 图片 / 字体 / `.wasm` 导入返回 `/@wf/asset/` URL，`?raw` / `?url` 可用；构建期用 `BuildProfile` 的 `LoaderFile` 产出 hash 资源，SSR 用 `LoaderDataURL` 内联。
- 新增 `compiler.BuildProfile` 与 `BuildSSRWithOptions` / `BuildClientWithOptions` / `BuildClientFiles` / `BuildClientFilesWithOptions` / `BuildClientSplitWithOptions`；非 split 客户端构建通过 `BuildClientFiles` 同时返回 JS、CSS 与静态资源。
- 新增 `adapter.Adapter` / `adapter.Registry`、默认 `adapter/vue` 与 `dev.WithAdapters`：扩展名监听、HMR 边界、update kind 与 `connected.capabilities` 由注册表驱动。

### v0.1.5 → v0.1.6：tag-free dev 接线与 public/

- 新增 `dev.Handler(root, fallback, opts...)`：生产构建返回 `fallback()`，`-tags dev` 构建返回 DevServer。应用根目录不再需要 `dev_mode.go` + `dev_stub.go`。
- `dev` 包的重依赖（esbuild / fsnotify / websocket）全部移入 `//go:build dev` 文件；`Option` 改为不依赖 `DevServer` 的 `func(*config)`，两种构建都能编译。
- `wf dev` 的进程级热重载从 `dev.Supervise` 移到 `dev/supervise`（`supervise.Run` / `supervise.Options`），避免生产构建因 import `dev` 而带上 fsnotify。
- `-tags dev` 不再要求 `dist` 已构建：GUIDE §6.1 给出 `//go:build` 拆分的 embed 声明与空 FS 桩。
- `wf build` 复制 `<web>/public/**` 到产物目录（所有产物之后，同名以 public 为准；`-no-public` 关闭；产物目录落在 public 内时拒绝）。`dev.WithPublicDir` 让 dev 期直接托管同一目录。

### v0.1.4 → v0.1.5：共享 store 与 dev 选项

- `wf install` 增加 `.store/manifests/<project-key>.json`：每个工程一份 root 依赖表，多个工程共用 store 时互不覆盖；`manifest.json` 变成合并版，兼容旧读取方。
- `dev.NewDevServer` 新增 `WithBasePath` / `WithModulesDir` / `WithExternal` / `WithDefine`；`Handler()` 支持直接挂载子路径，也兼容调用方自行 `StripPrefix`。
- `/@deps` 默认外置所有 root 依赖，CJS 的 `require()` 改写成静态 import；新增 CSS 子路径的"导入即注入样式"模块。

### v0.1.3 → v0.1.4：tsconfig JSX 与 CJS 具名导出

- 构建与 dev 的 esbuild 调用显式传入项目根 `tsconfig.json` / `jsconfig.json` 原文；别名插件解析出的 `.tsx` 也遵守 `jsx` 设置，不再退化为 `React.createElement`。
- `wf dev` 的 `/@deps` 为 CommonJS 入口补具名导出；`import { useState } from "react"` 可直接使用，ESM 依赖与 `default` 导出行为不变。

### v0.1.2 → v0.1.3：导入别名与子路径解析

- 新增 `compiler.LoadAliases` / `ResolveAlias` / `AliasPlugin`：默认 `@/ → src/`，并读取 `tsconfig.json` / `jsconfig.json` 的 `compilerOptions.paths`（含 `extends` / `references` 链）；`wf build` 与 `wf dev` 共用。
- `wf dev` 把别名写进 `index.html` 的 import map；别名指向 `src/` 之外的路径时通过 `/@fs/` 提供，只允许项目目录内的文件。
- `wf dev` 的 HMR 广播与 import map 使用同一套 URL 映射；`.mjs` / `.cjs` 也支持按需转译。
- `resolveSubpath` 支持"子目录自带 `package.json`"的包（如 `react-remove-scroll-bar/constants`）：按该子目录的 `exports` / `module` / `main` 解析，最后回退 `index.*`。

### v0.1.1 → v0.1.2：配置简化 + SSR/SPA 共存

- `Config.Mode` 可省略：按 `Renderer` → `pages/*.html` → `index.html` 自动解析；显式值仍然优先。
- 新增 `Engine.SPAHandler()`：同一个 engine 可以 SSR 为主，同时给某个子路径提供 SPA fallback。
- 新增 `Engine.Mode()`：自动解析结果可见。
- `ModeSPA` + `Renderer` 从“矛盾组合”改为有效组合；`ServeHTTP` 出外壳，显式 `RenderTemplate*` 仍可用。
- `wf build` 成功后清理本次不再产出的 `ssr.js` / `pages/`（预渲染 0 个页面也算未产出；template 模式还会清理 `index.html` / `assets/`），避免旧产物把自动识别带偏。清理只在前端工程内部的输出目录执行。
- `wf build -mode template` 只产 `ssr.js`；新增 `RenderTemplate` / `RenderTemplateTo`。

### v0.1.0 → v0.1.1：`Render` 的错误响应

v0.1.0 的 `Render` 在渲染失败时只返回 error，不写响应；调用方普遍写 `_ = eng.Render(...)`，浏览器因此可能收到空白的 200。v0.1.1 起：

- `Render` 失败时自己写 500（生产纯文本 / 开发 HTML 错误页），再返回 error；
- 升级后**删掉**调用方在 `err != nil` 分支里再写响应的代码；
- 需要自定义 fallback 的，改用 `RenderHTML`。

### v0.1.1 新增

- Vite 同款开发错误覆盖层（前端编译 / 浏览器异常 / Go 重启 / SSR 失败）；
- `wf dev`：Go 源码变更自动重编译重启，浏览器自动恢复；
- 构建期错误使用 esbuild 的 code frame。

## 11. 已知边界

| 边界 | 说明 |
| --- | --- |
| 无流式 SSR | 只有同步 `renderToString`，不支持 `renderToPipeableStream` + Suspense |
| goja 语言能力 | 不支持 `async function*` / `Intl`；SSR 产物目标 ES2017 |
| `ModeIslands` | 未实现；显式设置时 `ServeHTTP` 退化为 SSR 分支，自动识别不会选它 |
| 静态模式无自动 fallback | 纯静态 / `ModeSSR` + `Renderer == nil` 时未命中就是 404；需要回退请在路由层显式挂 `SPAHandler`，库不会自动把 404 变成 200 |
| `Render` 不看 `Mode` | 配了 Renderer 就会动态渲染，哪怕有效模式是 `ModeSPA` |
| 自动识别靠产物 | `dist` 里残留的 `pages/*.html` 会把形态判成静态；`wf build` 会清理固定产物，手动塞入的文件需自己清，或显式写 `Mode` |
| 构建只清理固定产物 | 在前端工程内部的输出目录里，`ssr.js` / `pages/` / template 下的 `index.html` / `assets/` 会被清理；`-out` 指到工程根或工程外时跳过清理，用户自己放进 `dist` 的其他旧文件仍会被 embed |
| 不清理旧 `public/` 文件 | 从 `public/` 删除的文件不会从 `dist/` 自动删除；发布构建前清空产物目录，或手动删除 |
| 无 Vite 配置 / `import.meta.env` / PostCSS | 别名内置：默认 `@/ → src/`，并读取 `tsconfig` 的 `paths`（`wf build` 与 `wf dev` 一致）；没有 `vite.config` 可配其他别名，见 [接入指南 §8](GUIDE.md) |
| 无目录列表 / Range | `StaticHandler` 只做整文件 + ETag + gzip |
| 单次渲染默认 5s 超时 | `jsruntime.NewWithTimeout` / `Pool.SetTimeout` 可调 |
| 预渲染内容固定 | 动态数据只能客户端补或改用动态 SSR |
| `-mode template` 不产 CSS / hydration | 只输出 `ssr.js`；页面是纯 HTML，样式与交互需自行处理 |
