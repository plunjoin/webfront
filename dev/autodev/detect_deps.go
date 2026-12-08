//go:build !dev

package autodev

// detect_deps.go：接管之前补齐前端依赖。只有 !dev 的启动器会用到。

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
)

const (
	// 关闭自动安装的开关。WF_AUTODEV=0 已经会关闭整个接管流程。
	depsEnv = "WF_AUTODEV_DEPS"

	webfrontModule = "github.com/plunjoin/webfront"
)

// installerPkg 从构建信息里恢复 webfront 模块路径：第三方项目可以 go get 后
// 空导入 dev/autodev，模块路径应当仍然指向它实际使用的 webfront 版本。
func installerPkg() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range bi.Deps {
		if dep == nil {
			continue
		}
		// Go 1.27 的 Deps 只列模块，不列包。webfront 可能是直接依赖，
		// 也可能只是某个工具的间接依赖；这两种情况都允许。
		if dep.Path == webfrontModule || dep.Path == webfrontModule+"/dev/autodev" {
			return dep.Path
		}
	}
	if strings.HasPrefix(bi.Main.Path, webfrontModule) {
		// 本仓库自己的例子（github.com/plunjoin/webfront/_examples/basic）
		// 不把自己列进 Deps，退回到已知模块路径。
		return webfrontModule
	}
	return ""
}

// depsEnabled 解释自动安装开关。显式关闭时只提示手动命令，不碰网络或磁盘。
func depsEnabled(v string) bool {
	switch lowerTrim(v) {
	case "0", "off", "false", "no", "disable", "disabled":
		return false
	}
	return true
}

// webDirForDeps 返回当前目录下要检查的前端工程，找不到时返回空串。
// 应用可以就在仓库根（web/），也可以从 _examples/basic 这样的子目录启动。
func webDirForDeps(wd string) string {
	web := filepath.Join(wd, "web")
	if fi, err := os.Stat(web); err == nil && fi.IsDir() {
		return web
	}
	if fi, err := os.Stat(wd); err == nil && fi.IsDir() {
		// 直接 cd 到前端目录时，dev.Handler("./web") 这种接线本身就不成立，
		// 但保留识别 lockfile 的能力，让提示更准确。
		if _, err := os.Stat(filepath.Join(wd, "package-lock.json")); err == nil {
			return wd
		}
	}
	return ""
}

// depsMissing 只在项目声明了 lockfile、却没有可用依赖目录时返回 true。
// 平铺的 node_modules 也算已安装；依赖不全交给 DevServer 报具体解析错误。
func depsMissing(web string) bool {
	if web == "" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(web, "package-lock.json")); err != nil || fi.IsDir() {
		return false
	}
	dirs := make(map[string]bool, 2)
	for _, name := range []string{"wf_modules", "node_modules"} {
		dir := filepath.Join(web, name)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		dirs[name] = true
		for _, e := range entries {
			if e.Name() != ".store" {
				return false
			}
		}
	}
	if len(dirs) == 0 {
		return true
	}
	// 平铺目录只有 .store 时是下载缓存，不算可用依赖；有 manifest 才算完整。
	// 选目录时优先 wf_modules，其次 node_modules。
	for _, name := range []string{"wf_modules", "node_modules"} {
		if _, ok := dirs[name]; !ok {
			continue
		}
		if fi, err := os.Stat(filepath.Join(web, name, ".store", "manifest.json")); err == nil && !fi.IsDir() {
			return false
		}
	}
	return true
}
