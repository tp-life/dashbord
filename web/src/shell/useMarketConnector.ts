// 只检查本机已授权的外部页面。安装清单、旧版偏好或同名插件均不能单独启用这些挂载点。
import { usePlugins } from '@workbench/shell'

/** 无参数，订阅本机连接器状态并返回可挂载的页面和实例。未安装、停用或尚未加载时返回空值，无网络异常。 */
export function useMarketConnector() {
  const { plugins, runtime } = usePlugins()
  for (const plugin of plugins) {
    if (plugin.id !== 'market-v2' || plugin.kind !== 'connector' || !plugin.enabled || plugin.install_state !== 'ready') continue
    if (plugin.connector?.expected_manifest_id !== plugin.id || plugin.manifest.id !== plugin.id) continue
    const mount = runtime[plugin.id]?.page
    if (mount) return { plugin, mount }
  }
  return null
}
