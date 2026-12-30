/** 个人数据明文副本只在本人主动下载时进入浏览器。每次核对独立，不把预览、许可或文件写入离线缓存。 */
import { useEffect, useRef, useState } from 'react'
import { authLostEvent } from '@workbench/shell'
import { api, useLiveEvent } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText } from './shared'

const path = '/api/practice/settings/personal'
type Selection = { interviews: boolean; memories: boolean }
type Access = { scope: string; allowed: Selection }
type Preview = { counts: Record<string, number>; total: number; preview: string }
const ordinary: Selection = { interviews: false, memories: false }
const labels: Record<string, string> = {
  goal: '目标', revision: '修订', settings: '学习设置', card: '知识卡片', card_review: '复习记录', deck: '牌组',
  tutor_memory: '导师记忆', interview: '面试', interview_msg: '面试消息', attempt: '作答', draft: '代码草稿',
  resume: '停点', session: '会话', lab_revision: '实验版本', library: '内容库', material: '资料',
}

/** saveFile 接收服务端原样返回的 JSON 字符串，无返回值。浏览器不支持文件下载时抛错，短暂保留链接供下载进程取用。 */
function saveFile(documentText: string) {
  const url = URL.createObjectURL(new Blob([documentText], { type: 'application/json' }))
  try {
    const link = document.createElement('a')
    link.href = url
    link.download = 'practice-personal.json'
    link.click()
  } finally {
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}

/** PersonalExport 无参数，返回核对、下载和取消控件。身份变更、设置保存或记录刷新都使旧响应失效，失败时须重新核对。 */
export function PersonalExport() {
  const [access, setAccess] = useState<Access>()
  const [selected, select] = useState(ordinary)
  const [preview, show] = useState<Preview>()
  const [reviewed, confirm] = useState(false)
  const [message, inform] = useState('')
  const [busy, wait] = useState(false)
  const pending = useRef<AbortController | null>(null)

  /** reset 无参数，清理当前页的未使用选择与请求，无返回值。取消本地请求不会自动重试下载。 */
  function reset() {
    pending.current?.abort()
    pending.current = null
    setAccess(undefined)
    select(ordinary)
    show(undefined)
    confirm(false)
    wait(false)
    inform('')
  }
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'practice.changed') reset()
  })
  useEffect(() => {
    const events = [authLostEvent(), lockEvent, 'dashbord:logout']
    for (const name of events) window.addEventListener(name, reset)
    return () => {
      pending.current?.abort()
      for (const name of events) window.removeEventListener(name, reset)
    }
  }, [])

  /** perform 接收操作名字符串，异步读取授权、预览或取回文件。同步占用请求槽阻止双击，迟到响应不能在其他页面触发下载。 */
  async function perform(action: 'open' | 'preview' | 'download') {
    if (pending.current) return
    const ctl = new AbortController()
    pending.current = ctl
    wait(true)
    inform('')
    try {
      const { signal } = ctl
      if (action === 'open') {
        const result = await api<Access>(path, { signal })
        if (!signal.aborted) setAccess(result)
        return
      }
      if (!access) return
      const options = { method: 'POST', signal, headers: { 'X-Practice-Scope': access.scope } }
      if (action === 'preview') {
        const result = await api<Preview>(path + '?op=preview', { ...options, body: JSON.stringify({ selected }) })
        if (!signal.aborted) { show(result); confirm(false) }
      } else if (reviewed && preview) {
        const result = await api<{ document: string }>(path + '?op=download', {
          ...options, body: JSON.stringify({ selected, reviewed, preview: preview.preview }),
        })
        if (signal.aborted) return
        saveFile(result.document)
        reset()
        inform('已请求下载，请妥善保管明文文件。')
      }
    } catch (error) {
      if (ctl.signal.aborted) return
      reset()
      inform(errText(error, '无法导出，请重新核对'))
    } finally {
      if (pending.current === ctl) { pending.current = null; wait(false) }
    }
  }

  /** change 接收敏感类别名和布尔选择，无返回值。选择变化后原预览和勾选失效，未保存的设置不能扩大本次范围。 */
  function change(key: keyof Selection, checked: boolean) {
    select({ ...selected, [key]: checked })
    show(undefined)
    confirm(false)
  }

  return <div className="space-y-2 border-t border-line pt-3 text-sm">
    <strong>个人学习数据</strong>
    <p className="text-xs leading-relaxed text-muted">JSON 明文文件含学习历史、代码、笔记和答案。仅供本人查阅，无法用于整机恢复。文件下载后无法远程撤回。</p>
    {!access ? <button type="button" className="ui-btn" disabled={busy} onClick={() => void perform('open')}>导出个人数据</button> : <>
      <p>默认只含普通学习记录。额外内容须先在本机授予备份许可，再单独勾选。</p>
      <fieldset disabled={busy} className="space-y-2">
        <label className="flex items-center gap-2"><input type="checkbox" disabled={!access.allowed.interviews} checked={selected.interviews} onChange={e => change('interviews', e.target.checked)} />本次包含面试、设计与衍生记录</label>
        <label className="flex items-center gap-2"><input type="checkbox" disabled={!access.allowed.memories} checked={selected.memories} onChange={e => change('memories', e.target.checked)} />本次包含导师记忆</label>
        {preview ? <>
          <details className="rounded-lg bg-surface-subtle p-3">
            <summary>将导出 {preview.total} 条记录，查看分类</summary>
            <ul className="mt-2 grid gap-1 break-words text-xs sm:grid-cols-2">
              {Object.entries(preview.counts).map(([key, count]) => <li key={key}>{labels[key] || key} · {count}</li>)}
            </ul>
          </details>
          <label className="flex items-center gap-2"><input type="checkbox" checked={reviewed} onChange={e => confirm(e.target.checked)} />我已核对范围，确认保存明文副本</label>
          <button type="button" className="ui-btn" disabled={!reviewed} onClick={() => void perform('download')}>下载个人数据</button>
        </> : <button type="button" className="ui-btn" onClick={() => void perform('preview')}>核对导出范围</button>}
      </fieldset>
      <button type="button" className="ui-btn ui-btn-sm" onClick={reset}>取消导出</button>
    </>}
    {message && <p role="status">{message}</p>}
  </div>
}
