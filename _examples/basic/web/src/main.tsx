// 客户端入口：纯 TSX（无框架，便于展示 HMR 机制）。
// 导出 render()，由开发服务器的引导模块在首屏调用。
export function render() {
  const root = document.getElementById('root')!
  root.innerHTML = `
    <h1>Hello from webfront HMR 👋</h1>
    <p>编辑 <code>src/main.tsx</code> 并保存，页面会热更新（不刷新）。</p>
    <p>渲染时刻：<code>${new Date().toLocaleTimeString()}</code></p>
  `
}

// 接受入口的热更新，用新模块的 render 更新页面。
if (import.meta.hot) {
  import.meta.hot.accept((mod) => mod.render())
}
