//go:build dev

package dev

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/plunjoin/webfront/compiler"
)

func TestDevServerImportMapAndDeps(t *testing.T) {
	tmp := t.TempDir()

	// 准备 .store/manifest.json
	storeDir := filepath.Join(tmp, "wf_modules", ".store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 模拟 fake-dep
	pkgDir := filepath.Join(storeDir, "fake-dep@1.0.0")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"fake-dep","version":"1.0.0","module":"index.js"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "index.js"), []byte(`export const hello = "world";`), 0o644); err != nil {
		t.Fatal(err)
	}

	manifest := compiler.StoreManifest{
		Root: map[string]string{
			"fake-dep": "1.0.0",
		},
		Packages: map[string]map[string]string{},
	}
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(storeDir, "manifest.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	handler := ds.Handler()

	// 1. 测试 GET / 返回 HTML 并包含 importmap
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `<script type="importmap">`) {
		t.Fatalf("expected importmap tag in HTML: %s", body)
	}
	if !strings.Contains(body, `"/@deps/fake-dep.js"`) {
		t.Fatalf("expected /@deps/fake-dep.js in importmap: %s", body)
	}

	// 2. 测试 GET /@deps/fake-dep.js 成功打包并返回 ESM
	reqDep := httptest.NewRequest(http.MethodGet, "/@deps/fake-dep.js", nil)
	wDep := httptest.NewRecorder()
	handler.ServeHTTP(wDep, reqDep)
	if wDep.Code != http.StatusOK {
		t.Fatalf("expected 200 for /@deps/fake-dep.js, got %d: %s", wDep.Code, wDep.Body.String())
	}
	depBody := wDep.Body.String()
	if !strings.Contains(depBody, `hello`) {
		t.Fatalf("expected bundled code in /@deps/fake-dep.js, got: %s", depBody)
	}

	// 3. 再次请求测试缓存命中
	wDep2 := httptest.NewRecorder()
	handler.ServeHTTP(wDep2, reqDep)
	if wDep2.Code != http.StatusOK {
		t.Fatalf("expected 200 on cached dep, got %d", wDep2.Code)
	}
}

// TestDevIndexClientScript 保证 dev 外壳只引用外部脚本，且这些脚本本身是
// 合法 JS。外部化是 CSP 的前提：页面里没有一段内联 HMR 逻辑。
func TestDevIndexClientScript(t *testing.T) {
	ds := &DevServer{entry: "/src/main.tsx", rootDeps: map[string]string{}}
	h := ds.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	html := rec.Body.String()

	for _, want := range []string{
		`<script src="/@wf/overlay.js"></script>`,
		`<script type="module" src="/@wf/boot"></script>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index 缺少 %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "<script>") {
		t.Fatalf("index 不应再包含内联脚本:\n%s", html)
	}

	parse := func(name, body string) {
		t.Helper()
		if res := api.Transform(body, api.TransformOptions{Loader: api.LoaderJS}); len(res.Errors) > 0 {
			t.Fatalf("%s 有语法错误: %+v\n%s", name, res.Errors, body)
		}
	}

	// 覆盖层：Shadow DOM 样式 + 重启提示 + 未处理 rejection。
	ov := httptest.NewRecorder()
	h.ServeHTTP(ov, httptest.NewRequest(http.MethodGet, "/@wf/overlay.js", nil))
	if ov.Code != http.StatusOK {
		t.Fatalf("GET /@wf/overlay.js = %d", ov.Code)
	}
	parse("overlay", ov.Body.String())
	for _, want := range []string{"__wfOverlay", "attachShadow", "unhandledrejection", ".wf-ov-panel"} {
		if !strings.Contains(ov.Body.String(), want) {
			t.Fatalf("覆盖层缺少 %q", want)
		}
	}

	// runtime：HMR 记录、批次、重启探活、错误回溯、WebSocket 地址。
	cl := httptest.NewRecorder()
	h.ServeHTTP(cl, httptest.NewRequest(http.MethodGet, "/@wf/client", nil))
	if cl.Code != http.StatusOK {
		t.Fatalf("GET /@wf/client = %d", cl.Code)
	}
	runtime := cl.Body.String()
	parse("client runtime", runtime)
	for _, want := range []string{
		"createHotContext", "__wfHandleMessage", "/__wf_ping", "/__wf_error",
		"location.reload()", "wss://", "__wfSetImporter",
	} {
		if !strings.Contains(runtime, want) {
			t.Fatalf("HMR runtime 缺少 %q", want)
		}
	}

	// boot：只负责动态 import 应用入口。
	boot := httptest.NewRecorder()
	h.ServeHTTP(boot, httptest.NewRequest(http.MethodGet, "/@wf/boot", nil))
	if boot.Code != http.StatusOK {
		t.Fatalf("GET /@wf/boot = %d", boot.Code)
	}
	parse("boot", boot.Body.String())
	for _, want := range []string{`"/src/main.tsx"`, `"/@wf/client"`, "import(ENTRY)"} {
		if !strings.Contains(boot.Body.String(), want) {
			t.Fatalf("boot 缺少 %q:\n%s", want, boot.Body.String())
		}
	}

	// 探活端点必须够轻：204 + 不缓存
	pr := httptest.NewRecorder()
	h.ServeHTTP(pr, httptest.NewRequest(http.MethodGet, "/__wf_ping", nil))
	if pr.Code != http.StatusNoContent {
		t.Fatalf("/__wf_ping 期望 204，实际 %d", pr.Code)
	}
	if got := pr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("/__wf_ping Cache-Control = %q，期望 no-store", got)
	}
}

// TestDevServeSrcErrorIs500 固化另一条契约：编译错误必须变成 500 + 可读文本，
// 而不是 panic（dev server 与编译器同进程，panic 会直接带走整个进程）。
func TestDevServeSrcErrorIs500(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "src"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1) esbuild 侧：语法错误要带代码框（覆盖层原样展示）
	if err := os.WriteFile(filepath.Join(tmp, "src", "Bad.tsx"),
		[]byte(`export default function App() { return <div> }`), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	ds.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/src/Bad.tsx", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("期望 500，实际 %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Bad.tsx") || !strings.Contains(body, "X [ERROR]") {
		t.Fatalf("响应体应是带代码框的错误原文，实际: %s", body)
	}

	// 2) .vue 侧：即使编译链缺依赖（这里没有 @vue/compiler-sfc），
	//    也只能是 500 + 说明，绝不能 panic 掉整个 dev 进程。
	if err := os.WriteFile(filepath.Join(tmp, "src", "Bad.vue"),
		[]byte(`<template><div/></template>`), 0o644); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	ds.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/src/Bad.vue", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf(".vue 期望 500，实际 %d: %s", w.Code, w.Body.String())
	}
	if strings.TrimSpace(w.Body.String()) == "" {
		t.Fatal(".vue 失败时响应体不能为空（覆盖层要展示它）")
	}
}

// TestDevErrorEndpoint 固化"嵌套依赖报错"的救援路径：
// 浏览器只会说 "Failed to fetch dynamically imported module"，真正的错误
// 靠 /__wf_error 取回。since 之后没有新错误时返回 204，避免覆盖层反复弹。
func TestDevErrorEndpoint(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 语法错误的 tsx：esbuild 会给出带代码框的报文
	bad := `export default function App() { return <div> }`
	if err := os.WriteFile(filepath.Join(tmp, "src", "App.tsx"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	h := ds.Handler()

	// 还没出错 → 204
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/__wf_error", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("没有错误时应 204，实际 %d", rec.Code)
	}

	// 触发一次编译错误
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/src/App.tsx", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("坏文件应 500，实际 %d", rec.Code)
	}

	// 取回错误原文
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/__wf_error?since=0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("有错误时应 200，实际 %d", rec.Code)
	}
	var ce struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ce); err != nil {
		t.Fatalf("响应不是合法 JSON: %v\n%s", err, rec.Body.String())
	}
	if ce.Path != "/src/App.tsx" {
		t.Errorf("path = %q", ce.Path)
	}
	if !strings.Contains(ce.Body, "App.tsx") {
		t.Errorf("body 里应有文件名: %s", ce.Body)
	}
	if ce.ID <= 0 {
		t.Errorf("id 必须递增且为正，实际 %d", ce.ID)
	}

	// 已经看过这条 → 204（客户端不会重复弹同一条）
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/__wf_error?since="+strconv.FormatInt(ce.ID, 10), nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("since 已是最新时应 204，实际 %d", rec.Code)
	}
}

// 浏览器不做扩展名补全：`import App from './App'` 会原样请求 /src/App。
// 构建期由 esbuild 解析，dev 期必须自己补，否则 HMR 链路一遇到相对导入就 404。
func TestDevServeSrcResolvesExtension(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	if err := os.MkdirAll(filepath.Join(src, "widgets"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"App.tsx":              "export default function App() { return <div>hi</div> }\n",
		"widgets/index.ts":     "export const w = 1\n",
		"widgets/Card.vue.txt": "x",
		"data.json":            `{"a":1}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	h := ds.Handler()

	cases := []struct {
		url      string
		code     int
		location string
		contain  string
	}{
		{"/src/App", http.StatusFound, "/src/App.tsx", "App"},            // 无扩展名 → canonical URL
		{"/src/App.tsx", http.StatusOK, "", "App"},                       // 带扩展名照旧
		{"/src/widgets", http.StatusFound, "/src/widgets/index.ts", "w"}, // 目录 → index.ts
		{"/src/data.json", http.StatusOK, "", "export"},                  // JSON → ESM
		{"/src/Nope", http.StatusNotFound, "", "模块不存在"},                  // 真的不存在才 404
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.url, nil))
		if rec.Code != c.code {
			t.Errorf("GET %s = %d，期望 %d: %s", c.url, rec.Code, c.code, rec.Body.String())
			continue
		}
		if c.location != "" {
			if got := rec.Header().Get("Location"); got != c.location {
				t.Errorf("GET %s redirect = %q，期望 %q", c.url, got, c.location)
				continue
			}
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.location, nil))
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s（redirect 后）= %d: %s", c.location, rec.Code, rec.Body.String())
				continue
			}
		}
		if !strings.Contains(rec.Body.String(), c.contain) {
			t.Errorf("GET %s 响应体缺少 %q: %s", c.url, c.contain, rec.Body.String())
		}
	}
}

// dev 不做模块解析：别名必须写进 import map，浏览器才能把 "@/x" 解析到 /src/x。
func TestDevAliasImportMap(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	if err := os.MkdirAll(filepath.Join(src, "widgets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "widgets", "Button.tsx"),
		[]byte(`export default function Button() { return <button>ok</button> }`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 额外一条前缀别名，验证 tsconfig paths 也会进 import map。
	if err := os.WriteFile(filepath.Join(tmp, "tsconfig.json"), []byte(`{
  // 注释与尾逗号都要能读
  "compilerOptions": {
    "baseUrl": ".",
    "paths": {
      "@components/*": ["./src/widgets/*"],
      "@config": ["./src/config.ts"],
    },
  },
}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	h := ds.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	html := rec.Body.String()
	for _, want := range []string{
		`"@/": "/src/"`,
		`"@components/": "/src/widgets/"`,
		`"@config": "/src/config.ts"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("import map 缺少 %s:\n%s", want, html)
		}
	}

	// 别名解析出来的 URL 必须真的能被 dev server 提供。无扩展名请求先
	// 302 到真实文件 URL，浏览器后续才能以文件为 base 解析相对 import。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/src/widgets/Button", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/src/widgets/Button.tsx" {
		t.Fatalf("GET /src/widgets/Button = %d %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/src/widgets/Button.tsx", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /src/widgets/Button.tsx = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "button") {
		t.Fatalf("Button 没有编译成 JS: %s", rec.Body.String())
	}
}

// 别名指向 src/ 之外时走 /@fs/，并且不允许越出项目根目录。
func TestDevAliasServesProjectFiles(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "shared", "util.ts"),
		[]byte(`export const shared = "from-shared"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "tsconfig.json"), []byte(`{
  "compilerOptions": { "paths": { "@shared/*": ["./shared/*"] } }
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 项目根之外的文件：即使路径穿越也不该被读到。
	outside := filepath.Join(filepath.Dir(tmp), "wf-alias-outside.txt")
	if err := os.WriteFile(outside, []byte("TOP-SECRET-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })

	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	h := ds.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `"@shared/": "/@fs/shared/"`) {
		t.Fatalf("import map 缺少 @shared/ 映射:\n%s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/shared/util", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/@fs/shared/util.ts" {
		t.Fatalf("GET /@fs/shared/util = %d %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/shared/util.ts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /@fs/shared/util.ts = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "from-shared") {
		t.Fatalf("/@fs 没有返回别名目标: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/@fs/../wf-alias-outside.txt", nil))
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "TOP-SECRET-CONTENT") {
		t.Fatalf("路径穿越不应读到项目根之外: %d %s", rec.Code, rec.Body.String())
	}
}

// dev 是逐文件 Transform，esbuild 不会自己去读 tsconfig；不显式传原文的话
// `jsx: react-jsx` 会退化成 React.createElement（浏览器里直接 ReferenceError）。
func TestDevServeTSXUsesTSConfigJSX(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "tsconfig.json"),
		[]byte(`{"compilerOptions":{"jsx":"react-jsx"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "src", "App.tsx"),
		[]byte(`export default function App() { return <div>hi</div> }`), 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := NewDevServer(tmp)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	ds.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/src/App.tsx", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /src/App.tsx = %d: %s", rec.Code, rec.Body.String())
	}
	code := rec.Body.String()
	if strings.Contains(code, "React.createElement") {
		t.Fatalf("dev 转译退化成 createElement（tsconfig 没生效）:\n%s", code)
	}
	if !strings.Contains(code, "react/jsx-runtime") {
		t.Fatalf("dev 转译没有走 tsconfig 指定的 jsx-runtime:\n%s", code)
	}
}

// HMR 广播与 import map 必须用同一套 URL 映射：src/ → /src/，其余项目内文件 → /@fs/。
func TestDevURLMapping(t *testing.T) {
	root := t.TempDir()
	ds := &DevServer{root: root, aliasRoot: root}
	cases := []struct {
		rel  string
		want string
		ok   bool
	}{
		{"src/App.tsx", "/src/App.tsx", true},
		{"src/widgets/Button.vue", "/src/widgets/Button.vue", true},
		{"shared/util.ts", "/@fs/shared/util.ts", true},
		{"../outside.ts", "", false},
	}
	for _, c := range cases {
		got, ok := ds.devURL(filepath.Join(root, filepath.FromSlash(c.rel)))
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("devURL(%s) = (%q, %v)，期望 (%q, %v)", c.rel, got, ok, c.want, c.ok)
		}
	}
}
