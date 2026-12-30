// 章节或片段自测。只消费本人圈定的时间和已经发布的题目。发布和开卷沿用专项训练的工作区、事务、辅助判定与同步。
// 临时选择、试答和手写草稿只属于当前弹窗。题目独立保存，释放原件后仍可在专项训练按资料筛选。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText, newID } from './shared'
import type { Item } from './materials'
import type { Question } from './ExerciseFields'
import { intervalText, type MediaClip } from './mediaTimeline'
import { VariationStudio } from './VariationStudio'
import { useVariationPublication } from './useVariationPublication'
import { lockEvent } from './studyWorkspace'

type Props = { item: Item; clip: MediaClip; scope: string; close: () => void }
// 选择列表仅保留题号、题面和定位，不持有整份训练投影或已揭晓的历史答案。
type Choice = { id: string; prompt: string; clip: MediaClip; changed: boolean }
type Catalog = { catalog: Question[]; incomplete: boolean; reading_refs?: Record<string, {status: string}> }

/** MediaQuiz 接收当前资料投影、冻结的区间、登录范围与关闭函数，返回选题、手写出题及开始训练弹窗。
 * 只列出同一份媒体完整落在本范围的题目。资料分支变化后须重新打开，防止将尚未确认的题目发布到另一版。
 */
export function MediaQuiz({ item, clip, scope, close }: Props) {
  const [base] = useState(item)
  const [studio, edit] = useState(false)
  const [questions, list] = useState<Choice[]>()
  const [picked, choose] = useState<string[]>([])
  const [refresh, reload] = useState(0)
  const [error, warn] = useState('')
  const [starting, wait] = useState(false)
  const pending = useRef({ body: '', id: '' })
  const sending = useRef(false)
  const chapter = base.value.outline?.chapters.find(c => c.id === clip.chapter)
  const stale = item.heads.join() !== base.heads.join()
  /** lock 无参数，授权失效时通知当前工作区释放媒体并撤下题目。无外部写入或返回值。 */
  function lock() { window.dispatchEvent(new Event(lockEvent)) }
  const workspace = { scope, lock }
  const publication = useVariationPublication(workspace, studio && !stale)
  const busy = publication.busy || starting
  const valid = questions && picked.length > 0 && picked.every(id => questions.some(q => q.id === id))

  useEffect(() => {
    let closed = false
    list(undefined); warn('')
    // 只有主动打开自测时才读题库，不随播放进度请求。来源按稳定编号、文件版本与范围逐一核对，不根据题面猜测。
    api<Catalog>('/api/practice/training', { headers: { 'X-Practice-Scope': scope }, timeoutMs: 12000, cache: 'no-store' }).then(board => {
      if (closed) return
      if (board.incomplete) { warn('题库尚未同步完整，请稍后重试。'); return }
      const matching: Choice[] = []
      for (const q of board.catalog) {
        const v = q.variation
        const saved = v?.reading?.clip
        const status = board.reading_refs?.[q.id]?.status
        if (v?.origin !== base.material || !saved || saved.version !== clip.version ||
            saved.start_ms < clip.start_ms || saved.end_ms > clip.end_ms || (status !== 'current' && status !== 'changed')) continue
        matching.push({ id: q.id, prompt: q.prompt, clip: saved, changed: status === 'changed' })
      }
      list(matching)
      choose(ids => ids.filter(id => matching.some(q => q.id === id)))
    }).catch(e => {
      if (closed) return
      if (e?.status === 401 || e?.status === 403) lock()
      else warn(errText(e, '暂时无法读取题库'))
    })
    return () => { closed = true }
  }, [scope, base, clip, refresh, publication.count])

  /** start 无参数，按勾选顺序异步开卷，成功后切换到正式训练。相同请求只用一个操作号，失败保留选择并允许手动重试。
   * 课程播放本身不记分。服务端以题目版本固定题序，复用已看答案的辅助标记，不传递媒体正文或模型许可。
   */
  async function start() {
    if (sending.current || busy || stale || !valid) return
    sending.current = true; wait(true); warn('')
    const set = { title: '片段自测 · ' + intervalText(clip), scene: '音视频学习', mode: 'strict', items: picked }
    const body = JSON.stringify(set)
    if (pending.current.body !== body) pending.current = { body, id: newID() }
    try {
      const result = await api<{id: string}>('/api/practice/training', {
        method: 'POST', headers: { 'X-Practice-Scope': scope }, timeoutMs: 12000,
        body: JSON.stringify({ action: 'start', id: pending.current.id, set }),
      })
      if (sending.current) location.hash = '#practice/paper:' + result.id
    } catch (e) {
      if ([401,403].includes((e as {status?: number}).status ?? 0)) lock()
      else warn(errText(e, '开卷失败，请核对题目版本后重试'))
    } finally { sending.current = false; wait(false) }
  }

  // 撤权或换页后到达的开卷回执不能再把用户带回旧工作区。
  useEffect(() => () => { sending.current = false }, [])
  return <Dialog open mobileFullscreen wide title="片段自测" onClose={() => { if (!busy) close() }}>
    <div className="min-w-0 space-y-3 break-words text-sm">
      <p>{base.value.title} · {chapter && chapter.title + ' · '}{intervalText(clip)}</p>
      <p className="text-xs text-muted">自测只使用本资料、同一文件版本且完整位于此范围的题。已看答案的首练按辅助作答处理。开始后关闭播放器，可在专项训练继续。</p>
      {stale && <Notice tone="warn">资料已更新，请核对位置后重新选择片段。</Notice>}
      {error && <Notice tone="warn">{error} <button className="underline" onClick={() => reload(n => n + 1)}>重读题库</button></Notice>}
      {publication.count > 0 && <p role="status">已发布 {publication.count} 道片段题</p>}
      {studio ? <fieldset disabled={busy || stale} className="min-w-0 space-y-2">
        <p>只发布本人填写的内容和片段定位，随学习同步和备份。不会自动带入字幕。</p>
        <VariationStudio source={{ id: base.material, heads: base.heads, reading: { clip }, text: '', workspace }}
          save={publication.save} close={() => { edit(false); publication.report('') }} />
        {publication.error && <Notice tone="error">{publication.error}</Notice>}
      </fieldset> : <>
        {!questions && !error && <p role="status">正在核对题目范围…</p>}
        {questions?.length === 0 && <p>当前范围还没有题，可以先手写一道。</p>}
        {questions && <div className="max-h-64 overflow-y-auto">
          {questions.map(q => <label key={q.id} className="flex min-h-11 items-center gap-2 border-b border-hairline py-2">
            <input type="checkbox" aria-label={'选择自测题 ' + q.prompt} checked={picked.includes(q.id)}
              disabled={busy || stale || (!picked.includes(q.id) && picked.length >= 50)}
              onChange={e => choose(e.target.checked ? [...picked,q.id] : picked.filter(id => id !== q.id))} />
            <span>{q.prompt}<small className="block text-muted">{intervalText(q.clip)}{q.changed && ' · 资料记录已更新，请核对出题位置'}</small></span>
          </label>)}
        </div>}
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn" disabled={busy || stale || !questions} onClick={() => edit(true)}>为片段出题</button>
          <button className="ui-btn ui-btn-primary" disabled={!valid || stale || busy} onClick={start}>开始片段自测 · {picked.length} 题</button>
        </div>
      </>}
    </div>
  </Dialog>
}
