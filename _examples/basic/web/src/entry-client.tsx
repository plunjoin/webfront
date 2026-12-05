import React from 'react'
import { createRoot, hydrateRoot } from 'react-dom/client'
import App from './App'

const root = document.getElementById('root')!
const data = document.getElementById('__WF_DATA__')
const props = data ? JSON.parse(data.textContent || '{}') : {}
const app = <App {...props} />

// SSR 和 SSG 带初始数据和服务端标记。纯 SPA 则从空容器挂载。
if (data) {
  hydrateRoot(root, app)
} else {
  createRoot(root).render(app)
}
