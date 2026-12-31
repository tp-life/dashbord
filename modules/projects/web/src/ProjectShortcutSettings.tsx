/** 项目快捷键设置。界面草稿只留在内存，持久化偏好由项目模块按动作同步。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { useResourceVisibility } from './useResourceVisibility'
import { api, Dialog, useLiveEvent } from './runtime'
import { checkedShortcuts, conflictingKeys, type Binding, type ShortcutSet } from './projectShortcuts'

const path = '/api/projects-hub/shortcuts'
const options = Array.from('abcdefghijklmnopqrstuvwxyz/?')

/** 接收 scope（当前激活的工作区标识），返回配置、失败状态与重新读取方法。未确认身份或读取失败时暂停所有单键。 */
export function useShortcutSettings(scope: string) {
  // 后台可能错过设备同步或权限通知。只在新的可见周期读取，用户未保存的选项仍按开始编辑时的版本提交。
  const visibility = useResourceVisibility()
  const [version, setVersion] = useState(0)
  const [read, setRead] = useState<{ scope: string; version: number; visibility: number; data?: ShortcutSet }>()
  /** 无参数和返回值。刷新立即使旧键位失效，避免另一台设备停用后继续响应旧键，无异常。 */
  const reload = useCallback(() => setVersion(n => n + 1), [])
  /** 接收宿主通知，无返回值。偏好变更和事件重置都需要重新获取完整版本，其他事件不影响焦点。 */
  useLiveEvent(event => {
    if (scope && (event.type === 'preferences.changed' || event.type === 'reset')) reload()
  })
  /** 按工作区和读取代数取消过期请求。停用时清除旧结果，超时只提供手动重试，不猜测默认键位。 */
  useEffect(() => {
    if (!scope) {
      setRead(undefined)
      return
    }
    if (!visibility) return
    const control = new AbortController()
    void api<ShortcutSet>(path, { signal: control.signal, timeoutMs: 5000, cache: 'no-store' }).then(data => {
      if (!control.signal.aborted) setRead({ scope, version, visibility, data: checkedShortcuts(data) })
    }).catch(() => {
      if (!control.signal.aborted) setRead({ scope, version, visibility })
    })
    return () => control.abort()
  }, [scope, version, visibility])
  const current = read?.scope === scope && read.version === version && read.visibility === visibility ? read : undefined
  return { set: current?.data, failed: !!current && !current.data, reload }
}

/** 接收读取状态、刷新和关闭回调，返回设置弹窗。提交错误保留原稿及其版本，防止同步刷新把旧表单变成新的覆盖授权。 */
export function ProjectShortcutSettings({ set, failed, reload, close }: ReturnType<typeof useShortcutSettings> & { close: () => void }) {
  const [draft, setDraft] = useState<ShortcutSet>()
  const [busy, setBusy] = useState(false)
  const saving = useRef(false)
  const [error, setError] = useState('')
  const displayed = draft ?? set
  const collisions = conflictingKeys(displayed?.items ?? [])
  const stale = !!draft && !!set && displayed?.items.some(item => draft.revisions[item.id] !== set.revisions[item.id])
  const locked = busy || !!set?.pending || !set

  /** 接收 change（单个动作的纯变换），无返回值。首次修改冻结整表基线，允许用户交换两个键后再保存。 */
  function edit(change: (item: Binding) => string) {
    if (!displayed || locked) return
    setDraft({ ...displayed, items: displayed.items.map(item => ({ ...item, key: change(item) })) })
    setError('')
  }

  /** 接收 retry（仅补登记），返回异步完成状态。网络中断后不自动重发，过期表单只能主动重新载入。 */
  async function save(retry: boolean) {
    if (saving.current || !set || (!retry && (stale || collisions.size || locked))) return
    const command = retry ? { retry: true } : draft && {
      expected: draft.revisions, keys: Object.fromEntries(draft.items.map(item => [item.id, item.key])),
    }
    if (!command) return
    saving.current = true
    setBusy(true)
    setError('')
    try {
      await api(path, { method: 'POST', body: JSON.stringify(command) })
      setDraft(undefined)
      if (!retry) close()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '快捷键保存未确认，请重新读取后核对。')
    } finally {
      saving.current = false
      setBusy(false)
      reload()
    }
  }

  return (
    <Dialog title="项目快捷键" description="仅在项目页面生效。输入框、编辑器、终端和弹窗保留自己的按键。" onClose={() => { if (!saving.current) close() }}>
      <div className="space-y-3 text-[13px]">
        <p className="text-muted">⌘ / Ctrl + K 打开宿主命令面板，Enter 打开焦点项，Esc 关闭最上层弹窗。Git 和运行快捷键仅打开当前项目的对应页面。</p>
        {!set && !failed && <p role="status">正在读取键位…</p>}
        {failed && <p role="alert">读取失败，项目单键已暂停。<button className="ui-btn" onClick={reload}>重试</button></p>}
        <div className="grid gap-x-5 gap-y-2 sm:grid-cols-2">
          {displayed?.items.map(item => (
            <label key={item.id} className="flex items-center justify-between gap-2">
              {item.label}
              <select className="ui-select min-h-11 w-20" data-project-binding={item.id} aria-label={item.label + '快捷键'} value={item.key} disabled={locked} aria-invalid={collisions.has(item.key)}
                onChange={event => edit(row => row.id === item.id ? event.target.value : row.key)}>
                <option value="">停用</option>
                {options.map(key => <option key={key} value={key}>{key.toUpperCase()}</option>)}
              </select>
            </label>
          ))}
        </div>
        {!!collisions.size && <p role="alert" className="text-tone-warn">重复键位 {Array.from(collisions).join('、').toUpperCase()} 无法使用，请分别调整后保存。</p>}
        {set?.pending && <p role="alert">本机修改待同步。<button className="ui-btn" disabled={busy} onClick={() => void save(true)}>重试登记</button></p>}
        {error && <p role="alert" className="text-tone-warn">{error}</p>}
        {stale && <p role="alert">键位在其他页面或设备已更新。<button className="ui-btn" disabled={busy} onClick={() => { setDraft(undefined); setError('') }}>放弃草稿并载入最新键位</button></p>}
        <div className="flex flex-wrap justify-end gap-2">
          <button className="ui-btn" disabled={locked} onClick={() => edit(item => item.default_key)}>恢复默认</button>
          <button className="ui-btn" disabled={locked} onClick={() => edit(() => '')}>全部停用</button>
          <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
          <button className="ui-btn ui-btn-primary" disabled={locked || !draft || stale || !!collisions.size} onClick={() => void save(false)}>保存</button>
        </div>
      </div>
    </Dialog>
  )
}
