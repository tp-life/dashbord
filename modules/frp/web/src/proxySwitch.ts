/** FRP 本机开关只接受用户看到的版本，禁止将浏览器缓存的端口、密钥和高级选项回写。 */
import { api } from './runtime'
import type { FrpProxy } from './FrpPages'

/**
 * 接收 proxy（FrpProxy，当前列表行），返回 Promise 包含客户端应用提示。
 * 旧服务无版本、并发修改或应用失败时抛错。调用方重新读取，不能自动重放可能已生效的操作。
 */
export async function switchProxy(proxy: FrpProxy) {
  if (!proxy.revision) throw new Error('缺少隧道版本，请刷新或更新服务端')
  return api<{ note?: string; warning?: string }>(`/api/frp/proxies/${encodeURIComponent(proxy.id)}/enabled`, {
    method: 'PUT',
    body: JSON.stringify({ enabled: !proxy.enabled, revision: proxy.revision }),
  })
}
