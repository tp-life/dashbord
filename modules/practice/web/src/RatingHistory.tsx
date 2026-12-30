/** 单张普通卡片的评分与更正历史。展开才请求，按原挖空编号显示，不能借更正改写练习时间或创建额外成绩。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { newID, errText } from './shared'

const labels = { again: '忘了', hard: '困难', good: '想起', easy: '轻松' }
type Grade = keyof typeof labels
type Change = { id: string; depth: number; grade: Grade; reason: string; parents?: string[] }
type Rating = { id: string; cloze: number; grade: Grade; original?: Grade; changes?: Change[]; heads?: string[]; reviewed_at: string }
type Snapshot = { ratings: Rating[]; scope: string }

/** RatingHistory 接收卡号、刷新序号及通知回调，返回核对入口。读取失败保留输入，工作区切换时清空旧数据。 */
export function RatingHistory({ card, rev, refresh }: { card: string; rev: number; refresh: () => void }) {
  const [open, show] = useState(false)
  const [data, update] = useState<Snapshot>()
  const [draft, edit] = useState<{ review: string; change: Change }>()
  const [error, warn] = useState('')
  const [busy, wait] = useState(false)
  const [reload, read] = useState(0)
  const sending = useRef(false)
  const route = '/api/practice/cards/' + encodeURIComponent(card) + '/ratings'
  useEffect(() => {
    if (!open) return
    let stale = false
    api<Snapshot>(route).then(next => {
      if (stale) return
      if (data && data.scope !== next.scope) edit(undefined)
      update(next)
      warn('')
    }).catch(e => {
      if (stale) return
      if (e.status === 403 || e.status === 401 || e.status === 404) { update(undefined); edit(undefined) }
      warn(errText(e, '评分历史读取失败'))
    })
    return () => { stale = true }
  }, [open, rev, route, reload])

  /** close 无参数，退出前确认是否丢弃未提交理由，无返回值。提交结果未确定时不清除请求号。 */
  function close() {
    if (sending.current || (draft?.change.reason && !window.confirm('舍弃尚未提交的更正？'))) return
    show(false)
    update(undefined)
    edit(undefined)
    warn('')
  }

  /** prepare 接收已核对的原评分及可选旧理由，无返回值。固定当前父版本，离开表单后再打开才采用其他设备的新决定。 */
  function prepare(row: Rating, previous?: Change) {
    edit({ review: row.id, change: { id: newID(), parents: row.heads,
      depth: (row.changes?.at(-1)?.depth ?? 0) + 1, grade: previous?.grade ?? row.grade, reason: previous?.reason ?? '' } })
  }

  /** submit 无参数，返回异步完成信号。保留请求号直到确认，失败时可原样重试或重新核对分支。 */
  async function submit() {
    if (!data || !draft || sending.current) return
    sending.current = true
    wait(true)
    try {
      await api(route, { method: 'POST', body: JSON.stringify(draft), headers: data.scope ? { 'X-Practice-Scope': data.scope } : undefined })
      edit(undefined)
      read(n => n + 1)
      refresh()
    } catch (e) { warn(errText(e, '评分更正失败，请重试')) }
    finally { sending.current = false; wait(false) }
  }

  return <>
    <button className="ui-btn ui-btn-sm ui-btn-ghost" onClick={() => show(true)}>评分历史</button>
    {open && <Dialog mobileFullscreen open title="核对评分" onClose={close}>
      <div className="space-y-3 text-sm">
        <p className="text-muted">更正会按原时间重新计算排期，不增加复习次数。撤销整次复习会同时移除更正。</p>
        {error && <Notice tone="error">{error} <button className="underline" onClick={() => read(n => n + 1)}>刷新历史</button></Notice>}
        {!data && !error && <p role="status">正在读取…</p>}
        {data?.ratings.length === 0 && <p>还没有正式评分。</p>}
        {draft && data && !data.ratings.some(r => r.id === draft.review) && <Notice tone="warn">原评分已撤销，本次更正不能提交。</Notice>}
        {data?.ratings.slice().reverse().map(row => {
          const form = draft?.review === row.id ? draft.change : undefined
          const stale = form && JSON.stringify(row.heads ?? []) !== JSON.stringify(form.parents ?? [])
          const branch = (row.heads?.length ?? 0) > 1
          return <section key={row.id} className="space-y-2 rounded-lg border border-hairline p-3">
            <p>{new Date(row.reviewed_at).toLocaleString()} · {row.cloze ? '空 ' + row.cloze : '整卡'} · 初评 {labels[row.original ?? row.grade]}</p>
            {row.changes?.map(change => <p key={change.id} className="break-words text-xs text-muted">
              第 {change.depth} 版{row.heads?.includes(change.id) ? '（当前）' : ''} · {labels[change.grade]} · {change.reason}
            </p>)}
            {branch && <Notice tone="warn">有多份并发更正，暂按较低等级排期。确认后将同时处理以上当前版本。</Notice>}
            <div className="flex items-center justify-between gap-2">
              <strong>生效等级 · {labels[row.grade]}</strong>
              {!form && <button disabled={!!draft || busy} className="ui-btn ui-btn-sm" onClick={() => prepare(row)}>{branch ? '合并更正' : '更正评分'}</button>}
            </div>
            {form && <fieldset disabled={busy} className="space-y-2">
              <label>更正为 <select className="ui-select" value={form.grade} onChange={e => edit({ review: row.id, change: { ...form, id: newID(), grade: e.target.value as Grade } })}>
                {Object.entries(labels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
              </select></label>
              <textarea className="ui-textarea w-full" aria-label="更正依据" placeholder="说明当时的实际回忆情况或误操作" value={form.reason} maxLength={240}
                onChange={e => edit({ review: row.id, change: { ...form, id: newID(), reason: e.target.value } })} />
              {stale ? <button className="ui-btn" onClick={() => prepare(row, form)}>已核对新版本，保留我的输入</button> :
                <button className="ui-btn ui-btn-primary" disabled={!form.reason.trim() || (!branch && form.grade === row.grade)} onClick={() => void submit()}>确认更正并重算</button>}
              <button className="ui-btn" onClick={() => edit(undefined)}>取消</button>
            </fieldset>}
          </section>
        })}
      </div>
    </Dialog>}
  </>
}
