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

/** 接收 base、next（两个编辑快照），返回有序目录是否变化。入口改名也需要用户重新确认，无异常。 */
function catalogChanged(base: DisplaySettings, next: DisplaySettings): boolean {
  return base.features.length !== next.features.length ||
    base.features.some((feature, i) => feature.id !== next.features[i]?.id || feature.since !== next.features[i]?.since ||
      feature.label !== next.features[i]?.label)
}

/** 接收 base、next（两个编辑快照），返回目录或本机版本是否变化。新增和删除的覆盖同样使已有表单失效，无异常。 */
export function displayChanged(base: DisplaySettings, next: DisplaySettings): boolean {
  return catalogChanged(base, next) ||
    [...Object.keys(base.revisions), ...Object.keys(next.revisions)].some(id => base.revisions[id] !== next.revisions[id])
}

/** 接收 set（接口返回的显示快照）和可选 expected（本次提交的完整选择），返回已核对的快照。
 * 畸形读取和不匹配的保存回执均抛错。版本仅属于已写入的键，初次使用允许空版本表。 */
export function checkedDisplaySettings(set: DisplaySettings, expected?: DisplaySettings): DisplaySettings {
  const invalid = new Error('项目显示设置不完整，请重新读取后核对')
  if (!Array.isArray(set?.features) || !set.features.length || typeof set.pending !== 'boolean' ||
      !set.values || typeof set.values !== 'object' || Array.isArray(set.values) ||
      !set.revisions || typeof set.revisions !== 'object' || Array.isArray(set.revisions) ||
      !presets.some(item => item.id === set.values.preset)) throw invalid
  const ids = new Set(['preset'])
  for (const feature of set.features) {
    if (typeof feature?.id !== 'string' || !feature.id.trim() || ids.has(feature.id) ||
        typeof feature.label !== 'string' || !feature.label.trim() || !presets.some(item => item.id === feature.since) ||
        !['show', 'hide', 'inherit'].includes(set.values[feature.id])) throw invalid
    ids.add(feature.id)
  }
  if (Object.keys(set.values).length !== ids.size) throw invalid
  for (const [id, revision] of Object.entries(set.revisions)) {
    if (!ids.has(id) || typeof revision !== 'string' || !revision.trim()) throw invalid
  }
  // 初次使用没有版本。每个非默认选择都对应一行已保存记录，缺版本时不能将响应当作可编辑基线。
  // 已恢复默认的覆盖可以保留墓碑版本，后续编辑仍需以该版本防止并发复活。
  for (const id of ids) {
    const initial = id === 'preset' ? 'full' : 'inherit'
    if (set.values[id] !== initial && !Object.hasOwn(set.revisions, id)) throw invalid
  }
  // 保存后服务端会重读数据库。并发更新可能已改变这份响应，此时保留原稿供用户核对。
  if (expected && (set.pending || catalogChanged(expected, set) ||
      Object.keys(set.values).some(id => set.values[id] !== expected.values[id]))) {
    throw new Error('显示设置保存结果与选择不一致，请重新核对')
  }
  return set
}
