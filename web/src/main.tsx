/// <reference types="vite/client" />
// First: configures the kernel shell services (key prefix, API client, routing) before any other module runs.
import './shell/hostConfig'
// Rail, ⌘K and home module table, logo, top bar trays and the ticker (after hostConfig: key prefix).
import './shell/shellModules'
import './shell/shellComponents'
import './index.css'
import { createRoot } from 'react-dom/client'
// 离线编辑器随入口一起预加载，断网冷启动无需再加载工作区的延迟组件。
import { OfflineNotebook, shouldOpenOfflineNotebook } from '@workbench-modules/notes/OfflineNotebook'
// 宿主组合根只装配学习模块的独立入口和注销回调，静态导入让 PWA 首次安装时一并缓存渲染依赖。
import { OfflinePractice } from '@workbench-modules/practice/OfflinePractice'
import { installOfflineRevocation, shouldOpenOfflinePractice } from '@workbench-modules/practice/offlineAccess'
import { QuickCapture } from './components/QuickCapture'
import { flagshipApp } from './App'
import { initPwa } from './shell/pwa'
import { installLegacyRedirects } from '@workbench/shell'

// Before the first render: the shell reads its initial module from the (rewritten) address.
installLegacyRedirects()
initPwa()
installOfflineRevocation()

// 独立捕获页不依赖工作台初始化请求，离线启动也能保存草稿。写入仍由后端鉴权。
if (new URLSearchParams(location.search).get('capture') === '1') {
  createRoot(document.getElementById('root')!).render(<QuickCapture standalone />)
} else {
  // 独立页按各自地址及本机授权判断是否探测服务，其他工作区照常挂载。
  void shouldOpenOfflineNotebook().then(async offline => {
    if (offline) createRoot(document.getElementById('root')!).render(<OfflineNotebook />)
    else if (await shouldOpenOfflinePractice()) createRoot(document.getElementById('root')!).render(<OfflinePractice />)
    else flagshipApp.mount('#root')
  })
}

// Installable app + offline shell (public/sw.js). Service workers need a secure context (HTTPS or
// localhost) and are skipped in the Vite dev server so hot reload keeps working.
if (import.meta.env.PROD && 'serviceWorker' in navigator && window.isSecureContext) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {})
  })
}
