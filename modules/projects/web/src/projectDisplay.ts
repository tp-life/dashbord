/** 项目功能预设只影响导航的可见性，模块装配与仓库能力仍由原有入口核对。 */
export const presets = [
  { id: 'light', name: '轻量', hint: '项目、计划和基础 Git' },
  { id: 'standard', name: '标准', hint: '增加协作、运行、版本和部署' },
  { id: 'full', name: '完整', hint: '包括运维、智能辅助和扩展区' },
] as const

export type DisplayFeature = { id: string; label: string; since: typeof presets[number]['id'] }
export type DisplaySettings = {
  features: DisplayFeature[]
  values: Record<string, string>
  revisions: Record<string, string>
  pending: boolean
}

/** 接收 feature（本机入口）和 values（用户的预设及覆盖），返回是否展示。缺少配置保持升级前行为，显式选择优先，无异常。 */
export function featureVisible(feature: DisplayFeature, values: Record<string, string>): boolean {
  const override = values[feature.id]
  if (override === 'hide' || override === 'show') return override === 'show'
  const level = presets.findIndex(preset => preset.id === values.preset)
  return level < 0 || level >= presets.findIndex(preset => preset.id === feature.since)
}

/** 接收 set（可缺失的工作区设置），返回隐藏项。未在目录声明的基础导航保持可见，不会把展示选择当作授权。 */
export function hiddenFeatures(set?: DisplaySettings): ReadonlySet<string> {
  return new Set(set?.features.filter(feature => !featureVisible(feature, set.values)).map(feature => feature.id))
}

/** 接收 base、next（两个编辑快照），返回目录或本机版本是否变化。新增和删除的覆盖同样使已有表单失效，无异常。 */
export function displayChanged(base: DisplaySettings, next: DisplaySettings): boolean {
  return base.features.length !== next.features.length ||
    base.features.some((feature, i) => feature.id !== next.features[i]?.id || feature.since !== next.features[i]?.since) ||
    [...Object.keys(base.revisions), ...Object.keys(next.revisions)].some(id => base.revisions[id] !== next.revisions[id])
}
