// Package webassets 让应用代码不用直接写 //go:embed。
//
// 默认实现从当前工作目录读取前端产物，适合 go run / wf dev：这时根本不需要 dist。
// wf release 会通过 Go 的 -overlay 注入一个带 //go:embed 的虚拟文件，由应用侧
// 的桥接包把产物交回这里，于是生产二进制自包含，项目里不用保存 embed Go 文件。
package webassets

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

var (
	mu       sync.RWMutex
	embedFS  = make(map[string]fs.FS)
	provider func(string) (fs.FS, bool)
)

// SetFS 把一份已经定位到产物根目录的文件系统注册到指定路径。通常由 wf release
// 生成的 overlay 通过应用侧桥接包调用；应用代码不应直接依赖它。
func SetFS(name string, f fs.FS) {
	key := filepath.ToSlash(filepath.Clean(name))
	mu.Lock()
	embedFS[key] = f
	mu.Unlock()
}

// SetProvider 注册应用侧兜底的文件系统提供者。wf release 注入的 overlay 调用
// SetFS；需要自行桥接多个 module / 工作区时，可以用 SetProvider 返回同一份
// embed.FS。Open 会先查 SetFS，再问 provider。
func SetProvider(fn func(string) (fs.FS, bool)) {
	mu.Lock()
	provider = fn
	mu.Unlock()
}

// Open 返回 name 对应的产物文件系统。
//
// 优先使用 wf release 注入的 embed.FS；没有注入时退化为读取当前工作目录下的
// name 目录。这样同一份应用代码在源码树上开发、在发布后读内嵌资源，都无需
// 改动 import 或手写 embed 声明。
func Open(name string) (fs.FS, error) {
	key := filepath.ToSlash(filepath.Clean(name))
	mu.RLock()
	f, ok := embedFS[key]
	fn := provider
	mu.RUnlock()
	if ok {
		return f, nil
	}
	if fn != nil {
		if embedded, found := fn(key); found {
			return embedded, nil
		}
	}
	info, err := os.Stat(filepath.FromSlash(name))
	if err != nil {
		return nil, fmt.Errorf("前端产物 %s 不可用（未使用 wf release 构建 embed，且目录下也没有产物）: %w", name, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("前端产物 %s 不是目录", name)
	}
	return os.DirFS(filepath.FromSlash(name)), nil
}
