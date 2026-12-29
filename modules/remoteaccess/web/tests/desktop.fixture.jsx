/** 用生产插槽和组件验证真实页面切换。测试仅替代宿主路由和事件源。 */
import { StrictMode } from 'react'
import { LiveProvider } from '@workbench/shell'
import { createRoot } from 'react-dom/client'
import { RemoteWorkspaces } from '../src/setup'
import '../../../../web/src/index.css'
const root = createRoot(document.getElementById('root'))
/** 从当前 hash 读取目标页并更新同一个组件树，无参数、返回值或额外副作用。 */
function renderWorkspace() {
  const tab = location.hash.split('/')[1] || 'desktop'
  root.render(
    <StrictMode>
      <LiveProvider>
        <RemoteWorkspaces active tab={tab} />
      </LiveProvider>
    </StrictMode>,
  )
}
window.addEventListener('hashchange', renderWorkspace)
renderWorkspace()
