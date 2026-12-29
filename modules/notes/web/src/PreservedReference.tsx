/** 笔记保留区块的兼容视图。只有原插槽没有提供者时才使用已授权的外部引用，原 Markdown 不变。 */
import { PluginMount, usePlugins } from '@workbench/shell'
import { rawObject, type RawAttrs } from './blockHtml'
import { BlockPlaceholder, placeholderText } from './blockView'

/**
 * 输入原始属性列表 raw，返回只读引用或原占位组件。外部程序被禁用、身份不符、引用无效时均保留原文。
 * 不传递整篇笔记、笔记标识或其他属性。旧周期随标识传递，缺少可验证序列时降级为快照。
 */
export function PreservedReference({ raw }: { raw: RawAttrs }) {
  const { plugins, runtime } = usePlugins()
  const ref = rawObject(raw)['data-market']
  const id = 'market-v2'
  if (ref && /^(?:cn|hk|us|bn|okx):[a-zA-Z0-9.:-]{1,48}$/.test(ref)) {
    for (const plugin of plugins) {
      if (plugin.id !== id || !plugin.enabled || plugin.install_state !== 'ready' || plugin.connector?.expected_manifest_id !== id || plugin.manifest.id !== id) continue
      const mount = runtime[id]?.noteRefs.quote?.mount
      if (mount) return <PluginMount plugin={plugin} mount={mount} data={{ ref, period: rawObject(raw)['data-period'] || 'intraday' }} label="行情快照" />
    }
  }
  return <BlockPlaceholder text={placeholderText(raw)} />
}
