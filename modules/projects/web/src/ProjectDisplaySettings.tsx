/** 工作区共享项目显示偏好。选项由项目模块拥有，仅在显式保存后改变导航，切换设备不携带焦点、尺寸或打开的弹窗。 */
import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useResourceVisibility } from './useResourceVisibility'
import { api, Dialog, useLiveEvent } from './runtime'
import { checkedDisplaySettings, displayChanged, featureVisible, hiddenFeatures, presets, type DisplaySettings } from './projectDisplay'

const path = '/api/projects-hub/display-options'
export const ProjectDisplay = createContext<ReadonlySet<string>>(new Set<string>())

/** 无参数，返回当前工作区中隐藏的入口集合。独立挂载时保持完整显示，无异常。 */
export function useHiddenFeatures() {
  return useContext(ProjectDisplay)
}

/** 接收 scope（已确认的当前工作区），返回隐藏项、打开设置方法和弹窗。刷新失败保留本工作区最近一次成功结果，禁止跨用户复用。 */
export function useDisplaySettings(scope: string) {
  const [opened, setOpened] = useState('')
  const [state, setState] = useState<{ scope: string; data?: DisplaySettings; failed: boolean }>()
  // 后台可能错过设备同步或权限通知。只在新的可见周期读取，用户未保存的选项仍按开始编辑时的版本提交。
  const visibility = useResourceVisibility()
  const [version, setVersion] = useState(0)
  const request = useRef<AbortController | null>(null)
  /** 无参数和返回值。只在已授权范围内打开，关闭入口自身不受显示配置影响。 */
  const open = useCallback(() => setOpened(scope), [scope])
  /** 无参数和返回值。主动取消过期的读取，防止旧响应覆盖本地保存的回执。 */
  const reload = useCallback(() => {
    request.current?.abort()
    setVersion(n => n + 1)
  }, [])
  /** 接收内核通知，无返回值。仅重读偏好，避免重新挂载正在编辑的项目。 */
  useLiveEvent(event => {
    if (scope && (event.type === 'preferences.changed' || event.type === 'reset')) reload()
  })
  /** 工作区变更后丢弃未保存的本机设置草稿，不把上次弹窗重新打开。 */
  useEffect(() => { setOpened('') }, [scope])
  /** 读取一次当前偏好。超时只提示重试，不使用默认值写回或自动覆盖服务端。 */
  useEffect(() => {
    if (!scope) {
      setState(undefined)
      return
    }
    if (!visibility) return
    const control = new AbortController()
    request.current = control
    void api<DisplaySettings>(path, { signal: control.signal, timeoutMs: 5000, cache: 'no-store' }).then(data => {
      if (!control.signal.aborted) setState({ scope, data: checkedDisplaySettings(data), failed: false })
    }).catch(() => {
      if (!control.signal.aborted) setState(old => ({ scope, data: old?.scope === scope ? old.data : undefined, failed: true }))
    })
    return () => control.abort()
  }, [scope, version, visibility])
  const current = state?.scope === scope ? state : undefined
  const hidden = useMemo(() => hiddenFeatures(current?.data), [current?.data])
  return {
    hidden, open: scope ? open : undefined,
    panel: scope && <>
      {(current?.failed || current?.data?.pending) && <div role="status" className="mb-3 flex flex-wrap items-center gap-2 text-[13px] text-tone-warn">
        {current.failed ? '项目显示设置读取失败，暂时沿用现有入口。' : '项目显示设置待同步登记。'}
        <button type="button" className="ui-btn ui-btn-sm" onClick={current.failed ? reload : open}>{current.failed ? '重试' : '打开设置'}</button>
      </div>}
      {opened === scope && <DisplayDialog key={scope} data={current?.data} failed={!!current?.failed} reload={reload}
        close={() => setOpened('')} saved={data => {
          request.current?.abort()
          setState({ scope, data, failed: false })
          setOpened('')
          reload()
        }} />}
    </>,
  }
}

/** 接收 data（服务器基线）、failed（读取失败）和读取、保存、关闭回调，返回可回退的编辑弹窗。冲突保留草稿并要求用户重新载入。 */
function DisplayDialog({ data, failed, reload, saved, close }: {
  data?: DisplaySettings
  failed: boolean
  reload: () => void
  saved: (data: DisplaySettings) => void
  close: () => void
}) {
  const [draft, setDraft] = useState<DisplaySettings>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const sending = useRef(false)
  const mounted = useRef(false)
  /** 避免迟到保存回执关闭新工作区的对话框，已提交的请求仍由服务端完成。 */
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const shown = draft ?? data
  const stale = !!draft && !!data && displayChanged(draft, data)
  const locked = busy || failed || stale || !data || data.pending
  /** 接收 patch（需要替换的键值），无返回值。首次编辑冻结整份基线，切换预设保留所有个人覆盖。 */
  function edit(patch: Record<string, string>) {
    if (locked || !shown) return
    setDraft({ ...shown, values: { ...shown.values, ...patch } })
    setError('')
  }
  /** 接收 retry（只补登记），返回提交 Promise。阻止快速连续点击，写入未确认时重读核对且不自动重试。 */
  async function save(retry: boolean) {
    if (sending.current || !data || !shown || (retry ? !data.pending : locked || !draft)) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      const body = retry ? { retry: true } : { expected: shown.revisions, values: shown.values }
      const next = await api<DisplaySettings>(path, { method: 'POST', body: JSON.stringify(body) })
      if (!mounted.current) return
      checkedDisplaySettings(next, retry ? data : shown)
      // 补登只确认已经落库的选项，不放弃用户在其他设备更新期间尚未提交的草稿。
      if (retry && draft) reload()
      else saved(next)
    } catch (cause) {
      if (!mounted.current) return
      setError(cause instanceof Error ? cause.message : '保存结果未确认，请重新读取后核对。')
      reload()
    } finally {
      sending.current = false
      if (mounted.current) setBusy(false)
    }
  }
  return (
    <Dialog title="项目功能预设" description="只调整入口显示。隐藏功能会保留数据，显示功能仍需要模块可用并通过权限检查。" onClose={() => { if (!sending.current) close() }}>
      <div className="space-y-3 text-[13px]">
        {!shown && !failed && <p role="status">正在读取显示设置…</p>}
        {shown && <>
          <fieldset disabled={locked} className="grid min-w-0 gap-2 sm:grid-cols-3">
            <legend className="sr-only">基础预设</legend>
            {presets.map(item => <label key={item.id} className={'cursor-pointer rounded-lg border p-2.5 ' +
              (item.id === shown.values.preset ? 'border-primary bg-primary-soft/20' : 'border-hairline')}>
              <span className="flex items-center gap-2 font-medium">
                <input type="radio" name="project-preset" checked={shown.values.preset === item.id} onChange={() => edit({ preset: item.id })} />
                {item.name}
              </span>
              <span className="mt-1 block text-xs text-muted">{item.hint}</span>
            </label>)}
          </fieldset>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>单项覆盖会随预设切换保留</span>
            <button type="button" className="ui-btn ui-btn-sm" disabled={locked}
              onClick={() => edit(Object.fromEntries(shown.features.map(item => [item.id, 'inherit'])))}>全部跟随预设</button>
          </div>
          <div className="grid max-h-[38dvh] min-w-0 gap-x-4 overflow-y-auto sm:grid-cols-2">
            {shown.features.map(item => <label key={item.id} className="flex min-w-0 items-center justify-between gap-2 border-t border-hairline-soft py-1.5">
              <span>{item.label}</span>
              <select className="ui-select h-10 w-auto shrink-0 text-xs" disabled={locked} value={shown.values[item.id]}
                onChange={event => edit({ [item.id]: event.target.value })}>
                <option value="inherit">跟随 · {featureVisible(item, { preset: shown.values.preset }) ? '显示' : '隐藏'}</option>
                <option value="show">始终显示</option><option value="hide">始终隐藏</option>
              </select>
            </label>)}
          </div>
        </>}
        {failed && <p role="alert">读取失败。<button className="ui-btn" onClick={reload}>重试</button></p>}
        {data?.pending && <p role="alert">本机修改待登记。<button className="ui-btn" disabled={busy} onClick={() => void save(true)}>重试登记</button></p>}
        {error && <p role="alert" className="text-tone-warn">{error}</p>}
        {stale && <p role="alert">设置已在别处更新。<button className="ui-btn" disabled={busy} onClick={() => { setDraft(undefined); setError('') }}>放弃草稿并载入新设置</button></p>}
        <div className="flex flex-wrap justify-end gap-2">
          <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
          <button className="ui-btn ui-btn-primary" disabled={locked || !draft} onClick={() => void save(false)}>保存</button>
        </div>
      </div>
    </Dialog>
  )
}
