//go:build !dev

package webassets

// 这里的变量由 wf release 通过 Go 的 -overlay 临时补齐。
// 源码树里没有 //go:embed 指令，普通 go build / go run 不会嵌入产物；
// 开发态由 Open 的磁盘分支直接从当前目录读取。
