/** 权限差异只对比已确认值与当前表单，不保存权限、不向其他设备传播勾选状态。 */
type Change = { label: string; saved: boolean; selected: boolean }

/** PermissionChanges 接收各项权限的新旧开关，返回待确认的新增与移除范围。没有变更时不显示，不发请求。 */
export function PermissionChanges({ entries }: { entries: Change[] }) {
  const added = entries.filter(e => e.selected && !e.saved).map(e => e.label)
  const removed = entries.filter(e => e.saved && !e.selected).map(e => e.label)
  if (!added.length && !removed.length) return null
  return <div role="status" className="space-y-1 rounded-lg bg-surface-subtle p-3 text-sm">
    <strong>保存后生效</strong>
    {!!added.length && <p>新增许可 · {added.join('、')}</p>}
    {!!removed.length && <p>撤回许可 · {removed.join('、')}</p>}
  </div>
}
