package cli

import (
	"encoding/json"
	"fmt"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/plunjoin/webfront/compiler"
)

const webassetsImportPath = "github.com/plunjoin/webfront/webassets"

// ProjectConfig 是项目根目录的 wf.config.json。
//
// 当前只负责发布期的事情：它告诉 webfront 有哪些前端需要构建、产物在哪里、
// 以及发布时要把哪些产物嵌入二进制。dev/HMR 仍由应用里的 dev.Handler 负责，
// 不读这个配置。
type ProjectConfig struct {
	// Frontends 按声明顺序构建；overlay 中的变量也按这个顺序稳定生成。
	Frontends []FrontendConfig `json:"frontends"`
}

// FrontendConfig 描述一个独立前端工程。
type FrontendConfig struct {
	// Dir 是前端源码目录，相对项目根。web/portal 这样的布局直接写相对路径。
	Dir string `json:"dir"`
	// Out 是构建产物路径，相对项目根；省略时为 <Dir>/dist。
	Out string `json:"out"`
	// Mode 取 ssr / spa / template；省略时按源码自动判断，等价于不传 -mode。
	Mode string `json:"mode"`
	// Base 是部署前缀，例如 /admin；webfront.Config.BasePath 应与之保持一致。
	Base string `json:"base"`
	// Modules 是依赖目录名；省略时按 web/package-lock.json 自动探测。
	Modules string `json:"modules"`
	// Split 控制客户端是否拆分 chunk；指针用于区分"没写"与显式 false。
	Split *bool `json:"split"`
	// NoPublic 控制是否跳过 <Dir>/public 复制。
	NoPublic bool `json:"noPublic"`
	// Embed 声明发布时要嵌入的产物。它依赖根目录下的 webassets 桥接包。
	Embed EmbedConfig `json:"embed"`
}

// EmbedConfig 描述 wf release 注入的 embed.FS。
//
// 这些字段只用于生成构建期的临时 overlay，项目源码树里不会留下任何 Go 文件。
type EmbedConfig struct {
	// Package / File 为旧的生成文件写法保留，解析时接受但不写回源码树。
	Package string `json:"package"`
	File    string `json:"file"`
	// Var 是临时 overlay 里的 embed.FS 变量名；省略时按目录名推导。
	Var string `json:"var"`
	// Patterns 是要嵌入的路径模式，相对项目根；省略时自动使用 <Out>。
	Patterns []string `json:"patterns"`
}

// loadProjectConfig 只在项目根存在 wf.config.json 时读取它。没有配置文件时
// 返回 (nil, false, nil)，现有单前端项目的 build/release 行为完全不变。
func loadProjectConfig(root string) (*ProjectConfig, bool, error) {
	path := filepath.Join(root, "wf.config.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, fmt.Errorf("读取 %s: %w", filepath.ToSlash(path), err)
	}
	var cfg ProjectConfig
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, true, fmt.Errorf("解析 %s: %w", filepath.ToSlash(path), err)
	}
	if len(cfg.Frontends) == 0 {
		return nil, true, fmt.Errorf("%s 至少需要配置一个 frontend", filepath.ToSlash(path))
	}
	for i := range cfg.Frontends {
		f := &cfg.Frontends[i]
		if strings.TrimSpace(f.Dir) == "" {
			return nil, true, fmt.Errorf("%s: frontends[%d].dir 不能为空", filepath.ToSlash(path), i)
		}
		if strings.TrimSpace(f.Mode) != "" && !validMode(f.Mode) {
			return nil, true, fmt.Errorf("%s: frontends[%d].mode %q 无效（可选 ssr / spa / template）", filepath.ToSlash(path), i, f.Mode)
		}
		if strings.TrimSpace(f.Base) != "" && !strings.HasPrefix(f.Base, "/") {
			return nil, true, fmt.Errorf("%s: frontends[%d].base 必须以 / 开头", filepath.ToSlash(path), i)
		}
		if f.Embed.Package != "" && !validGoIdent(f.Embed.Package) {
			return nil, true, fmt.Errorf("%s: frontends[%d].embed.package %q 不是合法的 Go 包名", filepath.ToSlash(path), i, f.Embed.Package)
		}
		if f.Embed.Var != "" && !validGoIdent(f.Embed.Var) {
			return nil, true, fmt.Errorf("%s: frontends[%d].embed.var %q 不是合法的 Go 变量名", filepath.ToSlash(path), i, f.Embed.Var)
		}
		if len(f.Embed.Patterns) > 1 {
			return nil, true, fmt.Errorf("%s: frontends[%d].embed.patterns 目前只支持一个目录；多个目录请拆成多个 frontend 配置", filepath.ToSlash(path), i)
		}
		for _, pattern := range f.Embed.Patterns {
			if pattern == "" {
				return nil, true, fmt.Errorf("%s: frontends[%d].embed.patterns 不能包含空字符串", filepath.ToSlash(path), i)
			}
			if strings.ContainsAny(pattern, "*?[") {
				return nil, true, fmt.Errorf("%s: frontends[%d].embed.patterns 暂不支持通配符 %q；请填写目录", filepath.ToSlash(path), i, pattern)
			}
			if filepath.Clean(pattern) == "." {
				return nil, true, fmt.Errorf("%s: frontends[%d].embed.patterns 不能是项目根目录", filepath.ToSlash(path), i)
			}
			if filepath.IsAbs(pattern) || strings.HasPrefix(filepath.Clean(pattern), "..") {
				return nil, true, fmt.Errorf("%s: frontends[%d].embed.patterns 必须位于项目内", filepath.ToSlash(path), i)
			}
		}
	}
	return &cfg, true, nil
}

// frontendProjectDir 把配置里的 frontend.dir 解析成绝对路径。
func frontendProjectDir(root, dir string) string {
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(root, filepath.FromSlash(dir))
}

// frontendWebDir 兼容 wf build 的两种入口：配置文件里的 dir 可以是含 web/ 的
// 应用目录，也可以直接就是前端目录。
func frontendWebDir(root string, f FrontendConfig) string {
	dir := frontendProjectDir(root, f.Dir)
	if fi, err := os.Stat(filepath.Join(dir, "web")); err == nil && fi.IsDir() {
		return filepath.Join(dir, "web")
	}
	return dir
}

// frontendOutDir 解析产物目录：显式 out 相对项目根，否则取 <前端目录>/dist。
func frontendOutDir(root string, f FrontendConfig) string {
	if strings.TrimSpace(f.Out) != "" {
		if filepath.IsAbs(f.Out) {
			return filepath.Clean(f.Out)
		}
		return filepath.Join(root, filepath.FromSlash(f.Out))
	}
	return filepath.Join(frontendWebDir(root, f), "dist")
}

// frontendModules 解析依赖目录名：配置优先，其次沿用 wf 的 auto 探测。
// 当配置写的是 wf_modules / node_modules 这类名字但前端子目录里没有依赖时，
// 继续沿项目根及父目录查找，兼容 web/ 下共享一份依赖的多前端布局。
func frontendModules(root string, f FrontendConfig) string {
	webDir := frontendWebDir(root, f)
	if strings.TrimSpace(f.Modules) != "" {
		if hasUsableModules(webDir, f.Modules) {
			return f.Modules
		}
		if name := findModulesUpward(webDir, f.Modules); name != "" {
			return name
		}
		return f.Modules
	}
	if name := resolveModules(webDir, "auto"); name != "wf_modules" || hasUsableModules(webDir, name) {
		return name
	}
	if name := findModulesUpward(webDir, "wf_modules"); name != "" {
		return name
	}
	return "wf_modules"
}

// hasUsableModules 判断目录下的依赖是否真正可用，而不是只剩空壳。
func hasUsableModules(base, name string) bool {
	if filepath.IsAbs(name) {
		base = filepath.Dir(name)
		name = filepath.Base(name)
	}
	dir := filepath.Join(base, name)
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 1 {
		return true
	}
	for _, d := range []string{base, filepath.Dir(base)} {
		if fi, err := os.Stat(filepath.Join(d, name, ".store", "manifest.json")); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// findModulesUpward 从前端目录向上找可复用的依赖目录，返回相对 webDir 的路径。
func findModulesUpward(webDir, name string) string {
	if name == "" {
		name = "wf_modules"
	}
	for dir := webDir; ; dir = filepath.Dir(dir) {
		if hasUsableModules(dir, name) {
			rel, err := filepath.Rel(webDir, dir)
			if err != nil {
				return ""
			}
			return filepath.ToSlash(filepath.Join(rel, name))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

// relativeToRoot 把绝对路径转成项目根相对路径，已经在根内的相对路径保持不变。
// 这样 collectEmbeds 里所有 rootPatterns 都与 embed.patterns 的配置基准一致。
func relativeToRoot(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// frontendSplit 取显式 split，未配置时用 webfront 默认值 true。
func frontendSplit(f FrontendConfig) bool {
	if f.Split == nil {
		return true
	}
	return *f.Split
}

// buildProject 按配置顺序构建所有前端。返回成功的构建数和一个可继续使用的
// 退出码；失败时立即停止，避免带着半成品发布。
func buildProject(root string, cfg *ProjectConfig, modulesFlag string) (int, int) {
	for i, f := range cfg.Frontends {
		webDir := frontendWebDir(root, f)
		modules := modulesFlag
		if modules == "" || modules == "auto" {
			modules = frontendModules(root, f)
		}
		if needsInstall(webDir, modules) {
			fmt.Printf("[wf build] 前端 %d/%d 安装依赖（%s → %s）\n", i+1, len(cfg.Frontends), filepath.ToSlash(webDir), modules)
			if err := compiler.InstallStore(webDir, modules); err != nil {
				fmt.Fprintln(os.Stderr, "✗ install:", err)
				return i, 1
			}
		}
		mode := f.Mode
		if mode == "" {
			mode = "ssr"
		}
		out := filepath.ToSlash(frontendOutDir(root, f))
		fmt.Printf("[wf build] 前端 %d/%d: %s → %s\n", i+1, len(cfg.Frontends), filepath.ToSlash(f.Dir), out)
		code := runBuild(webDir, modules, frontendSplit(f), "auto", f.Base, out, mode, f.NoPublic)
		if code != 0 {
			return i, code
		}
	}
	return len(cfg.Frontends), 0
}

// generatedEmbedFile 描述一组需要注入的 embed 声明。
type generatedEmbedFile struct {
	Vars []embedVarDecl
}

type embedVarDecl struct {
	Name     string
	Path     string
	Patterns []string
}

// collectEmbeds 把配置里的 embed 声明整理成一次 overlay 注入所需的变量。
// 未写 embed.patterns 时自动包含该前端的产物目录；多个前端可以共用一个
// overlay 文件，此时变量名必须唯一。
func collectEmbeds(root string, cfg *ProjectConfig) ([]generatedEmbedFile, error) {
	result := &generatedEmbedFile{}
	seen := make(map[string]string)
	for i, f := range cfg.Frontends {
		conf := f.Embed
		if conf.Package == "" && conf.File == "" && conf.Var == "" && len(conf.Patterns) == 0 {
			continue
		}
		// embed.patterns 相对项目根；overlay 的 //go:embed 会映射到同一目录，
		// 因此这里不需要再做一次相对路径换算。
		rootPatterns := conf.Patterns
		if len(rootPatterns) == 0 {
			rootPatterns = []string{relativeToRoot(root, frontendOutDir(root, f))}
		}
		patterns := make([]string, len(rootPatterns))
		for j, pattern := range rootPatterns {
			pattern = filepath.ToSlash(filepath.Clean(pattern))
			if filepath.IsAbs(pattern) || strings.HasPrefix(pattern, "../") {
				return nil, fmt.Errorf("frontends[%d].embed.patterns 必须位于项目内", i)
			}
			rootPattern := filepath.Join(root, filepath.FromSlash(pattern))
			rel, err := filepath.Rel(root, rootPattern)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("frontends[%d].embed.patterns 不在项目内", i)
			}
			patterns[j] = filepath.ToSlash(rel)
			if patterns[j] == "." {
				patterns[j] = "all:*"
			}
		}
		name := conf.Var
		if name == "" {
			name = embedVarName("", rootPatterns)
		}
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("frontends[%d].embed.var %q 重复", i, name)
		}
		seen[name] = name
		result.Vars = append(result.Vars, embedVarDecl{
			Name:     name,
			Path:     relativeToRoot(root, frontendOutDir(root, f)),
			Patterns: patterns,
		})
	}
	sort.SliceStable(result.Vars, func(i, j int) bool { return result.Vars[i].Name < result.Vars[j].Name })
	return []generatedEmbedFile{*result}, nil
}

// embedVarName 从产物路径推导变量名：web/portal/dist → PortalFS，
// web/admin/dist → AdminFS。和配置里手写的 var 一起做唯一化处理。
func embedVarName(fallback string, patterns []string) string {
	if fallback != "" {
		return fallback
	}
	for _, p := range patterns {
		parts := strings.Split(filepath.ToSlash(p), "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if parts[i] == "" || parts[i] == "." || parts[i] == "dist" || parts[i] == "public" {
				continue
			}
			name := camelIdent(parts[i]) + "FS"
			if validGoIdent(name) {
				return name
			}
		}
	}
	return "AssetsFS"
}

// overlayArtifact 是 wf release 为一次 go build 准备好的临时 overlay。
type overlayArtifact struct {
	// Path 是 -overlay 参数指向的 JSON 文件。
	Path string
	// Replacement 是 JSON 里 Replace 的目标文件；//go:embed 按它所在目录解析 pattern。
	Replacement string
}

// overlayAssetPackageDir 返回应用侧承接 overlay 的包目录。
// 应用需要在该目录保留一个不含 //go:embed 的桥接源文件；wf release 通过
// -overlay 替换其中的虚拟文件，把 embed.FS 注册给 webfront。
func overlayAssetPackageDir(root string) string {
	return filepath.Join(root, "webassets")
}

// prepareOverlay 把嵌入声明写到构建目录，并生成 Go 的 -overlay JSON。
//
// overlay 的 virtual original 位于应用下 webassets/overlay_assets.go。Go 的
// //go:embed 按 replacement 文件所在目录解析，因此 pattern 保持项目根相对路径
// 即可命中 dist；生成的 init 调用应用侧桥接包的 SetFS 注册 embed.FS。
func prepareOverlay(root string, cfg *ProjectConfig) (*overlayArtifact, error) {
	files, err := collectEmbeds(root, cfg)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, f := range files {
		total += len(f.Vars)
	}
	if total == 0 {
		return nil, nil
	}
	assetsDir := overlayAssetPackageDir(root)
	// 桥接包必须已经存在：它让 overlay 注入的代码与 import 它的代码属于同一个
	// Go 包，注册的 embed.FS 才会进入最终二进制。
	bridge := filepath.Join(assetsDir, "webassets.go")
	if st, err := os.Stat(bridge); err != nil || st.IsDir() {
		if err == nil {
			err = fmt.Errorf("不是普通文件")
		}
		return nil, fmt.Errorf("缺少 %s 桥接文件: %w", filepath.ToSlash(bridge), err)
	}
	stage, err := os.MkdirTemp(assetsDir, "wf_embed_")
	if err != nil {
		return nil, err
	}
	replacement := filepath.Join(stage, "overlay_assets.go")

	rendered := generatedEmbedFile{Vars: make([]embedVarDecl, 0)}
	for _, f := range files {
		rendered.Vars = append(rendered.Vars, f.Vars...)
	}
	// Go 会忽略以 . 或 _ 开头的目录，所以把产物硬链接进临时目录，再让
	// //go:embed 用相对自身的通配模式读取；不复制内容，只在构建期短暂存在。
	for i, v := range rendered.Vars {
		for j, pattern := range v.Patterns {
			source := filepath.Join(root, filepath.FromSlash(pattern))
			fi, err := os.Stat(source)
			if err != nil {
				_ = os.RemoveAll(stage)
				return nil, fmt.Errorf("检查 %s: %w", pattern, err)
			}
			if !fi.IsDir() {
				_ = os.RemoveAll(stage)
				return nil, fmt.Errorf("%s 不是产物目录", pattern)
			}
			name := fmt.Sprintf("assets_%d_%d", i, j)
			if err := linkEmbedTree(source, filepath.Join(stage, name)); err != nil {
				_ = os.RemoveAll(stage)
				return nil, err
			}
			// //go:embed 在 overlay 文件里按原始文件所在目录（webassets/）解析，
			// 因此模式要带上临时目录本身的名字。
			rendered.Vars[i].Patterns[j] = filepath.ToSlash(filepath.Join(filepath.Base(stage), name))
		}
	}
	if err := os.WriteFile(replacement, renderOverlayFile(rendered), 0o644); err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	originalInApp := filepath.Join(assetsDir, "overlay_assets.go")
	replacements := map[string]string{
		filepath.ToSlash(originalInApp): filepath.ToSlash(replacement),
	}
	data, err := json.Marshal(struct {
		Replace map[string]string `json:"Replace"`
	}{Replace: replacements})
	if err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	path := filepath.Join(stage, "overlay.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		_ = os.RemoveAll(stage)
		return nil, err
	}
	return &overlayArtifact{Path: filepath.ToSlash(path), Replacement: filepath.ToSlash(replacement)}, nil
}

// renderOverlayFile 生成由 wf release 临时注入的应用侧 webassets 文件。
// 它只声明 embed.FS 和 SetFS，不要求项目源码里保留生成文件。
func renderOverlayFile(f generatedEmbedFile) []byte {
	var b strings.Builder
	b.WriteString("// Code generated by webfront wf release overlay; DO NOT EDIT.\n\n")
	b.WriteString("package webassets\n\n")
	b.WriteString("import (\n\t\"embed\"\n\t\"fmt\"\n\t\"io/fs\"\n\n\twebfrontassets \"" + webassetsImportPath + "\"\n)\n")
	for _, v := range f.Vars {
		for _, pattern := range v.Patterns {
			b.WriteString("\n//go:embed all:" + pattern + "\n")
		}
		b.WriteString("var " + v.Name + " embed.FS\n")
	}
	b.WriteString("\nfunc init() {\n")
	for _, v := range f.Vars {
		if len(v.Patterns) != 1 {
			b.WriteString("\tpanic(fmt.Sprintf(\"webfront: %s embed pattern 数量不是 1\", " + strconv.Quote(v.Name) + "))\n")
			continue
		}
		base := v.Name + "Root"
		b.WriteString("\t" + base + ", err := fs.Sub(" + v.Name + ", " + strconv.Quote(v.Patterns[0]) + ")\n")
		b.WriteString("\tif err != nil {\n\t\tpanic(fmt.Errorf(\"webfront: 定位 " + v.Name + " 产物根目录: %w\", err))\n\t}\n")
		b.WriteString("\twebfrontassets.SetFS(" + strconv.Quote(v.Path) + ", " + base + ")\n")
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

// ensureOverlayPatterns 为 overlay 中的 //go:embed 建立可匹配的路径。
// 首次构建时 dist 还不存在，因此每个明确的 pattern 目录先放一个 .gitkeep。
// 真实构建后 publishDist 会保留它，不影响线上内容。
func ensureOverlayPatterns(root string, cfg *ProjectConfig) error {
	files, err := collectEmbeds(root, cfg)
	if err != nil {
		return err
	}
	for _, f := range files {
		for _, v := range f.Vars {
			for _, pattern := range v.Patterns {
				dir := filepath.Join(root, filepath.FromSlash(pattern))
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return fmt.Errorf("创建 embed 目录 %s: %w", filepath.ToSlash(dir), err)
				}
				placeholder := filepath.Join(dir, ".gitkeep")
				if _, err := os.Stat(placeholder); os.IsNotExist(err) {
					if err := os.WriteFile(placeholder, nil, 0o644); err != nil {
						return fmt.Errorf("创建 %s: %w", filepath.ToSlash(placeholder), err)
					}
				} else if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// linkEmbedTree 把产物目录硬链接到 overlay 的构建目录。Windows 的普通用户
// 通常没有创建目录符号链接的权限，因此这里逐文件建硬链接，内容仍只在原 dist。
func linkEmbedTree(source, target string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if err := os.Link(path, dst); err != nil {
			return fmt.Errorf("链接 %s: %w", filepath.ToSlash(path), err)
		}
		return nil
	})
}

// parseOverlay 读取 go build 的 -overlay JSON。临时 overlay 只在本命令里生成，
// 用户传入时原样保留。
func parseOverlay(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Replace map[string]string `json:"Replace"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return doc.Replace, nil
}

// mergeOverlayArgs 把临时 overlay 插入 go build 参数里。若已有 -overlay，
// 则把替换项合并进同一份 JSON，避免后一个 -overlay 覆盖前一个。
func mergeOverlayArgs(goArgs []string, artifact *overlayArtifact) ([]string, func(), error) {
	current, err := findLastFlagValue(goArgs, "overlay")
	if err != nil {
		return nil, nil, err
	}
	replace, err := parseOverlay(current)
	if err != nil {
		return nil, nil, fmt.Errorf("读取已有 -overlay: %w", err)
	}
	if replace == nil {
		replace = make(map[string]string)
	}
	generated, err := parseOverlay(artifact.Path)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range generated {
		replace[k] = v
	}
	data, err := json.Marshal(struct {
		Replace map[string]string `json:"Replace"`
	}{Replace: replace})
	if err != nil {
		return nil, nil, err
	}
	path := filepath.Join(filepath.Dir(artifact.Path), "merged-overlay.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return nil, nil, err
	}
	if current == "" {
		return insertBuildFlag(goArgs, "overlay", filepath.ToSlash(path)), func() {}, nil
	}
	// 保留用户原有 overlay，仅在本次构建期间改用合并后的文件。
	mergedArgs, err := replaceLastFlagValue(goArgs, "overlay", filepath.ToSlash(path))
	if err != nil {
		return nil, nil, err
	}
	return mergedArgs, func() {}, nil
}

// insertBuildFlag 把构建选项放在包参数之前。go -C 必须是命令行第一项，
// 因此若用户已经写了 -C，则先保留它，再插入新选项。
func insertBuildFlag(args []string, name, value string) []string {
	out := make([]string, 0, len(args)+2)
	rest := args
	if len(rest) > 0 {
		switch {
		case rest[0] == "-C" || rest[0] == "--C":
			out = append(out, rest[0])
			rest = rest[1:]
			if len(rest) > 0 {
				out = append(out, rest[0])
				rest = rest[1:]
			}
		case strings.HasPrefix(rest[0], "-C=") || strings.HasPrefix(rest[0], "--C="):
			out = append(out, rest[0])
			rest = rest[1:]
		}
	}
	out = append(out, "-"+name, value)
	out = append(out, rest...)
	return out
}

func replaceLastFlagValue(args []string, name, value string) ([]string, error) {
	for i := len(args) - 1; i >= 0; i-- {
		a := args[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") {
			continue
		}
		key, _, attached := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		key = strings.TrimPrefix(key, "-")
		if key != name {
			continue
		}
		out := append([]string{}, args...)
		if attached {
			out[i] = "-" + name + "=" + value
		} else {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s 缺少值", a)
			}
			out[i+1] = value
		}
		return out, nil
	}
	return nil, fmt.Errorf("找不到 -%s", name)
}

// findLastFlagValue 找到 Go 命令行里某个带值选项最后一次出现的位置和值。
// 只用于 -overlay 这种单值选项；选项形式可以是 -overlay x 或 -overlay=x。
func findLastFlagValue(args []string, name string) (string, error) {
	var value string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") {
			continue
		}
		key, v, attached := strings.Cut(strings.TrimPrefix(a, "-"), "=")
		key = strings.TrimPrefix(key, "-")
		if key != name {
			continue
		}
		if !attached {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s 缺少值", a)
			}
			i++
			v = args[i]
		}
		value = v
	}
	return value, nil
}

func validGoIdent(s string) bool {
	if s == "" || token.Lookup(s).IsKeyword() {
		return false
	}
	for i, r := range s {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

func camelIdent(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == ' ' || r == '/' || r == '\\'
	})
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		b.WriteRune(toUpper(r[0]))
		for _, c := range r[1:] {
			if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
				b.WriteRune(c)
			}
		}
	}
	return b.String()
}

func toUpper(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 'a' + 'A'
	}
	return r
}
