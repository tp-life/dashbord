/** 复习休假与返学入口。只把用户确认过的安排写入服务端，编辑中收到其他设备修改时保留原版本。 */
import { useRef, useState } from 'react'
import { CalendarDays } from 'lucide-react'
import { Card, Field, Notice } from './runtime'
import { practiceApi, type BreakAction, type BreakProgress } from './api'
import { errText, newID } from './shared'

type Choice = BreakProgress['window']
type Props = { progress: BreakProgress; reload: () => void; busy: boolean }

/** ReviewBreakCard 接收服务端进度、刷新回调和评分忙状态，返回暂停、分批恢复和冲突确认入口。失败保留输入供重试。 */
export function ReviewBreakCard({ progress, reload, busy }: Props) {
  const current = progress.window
  const [base, setBase] = useState<Choice>()
  const [newBreak, setNewBreak] = useState(false)
  const [date, setDate] = useState('')
  const [zone, setZone] = useState('')
  const [cards, setCards] = useState(10)
  const [problems, setProblems] = useState(2)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const retry = useRef({ key: '', id: '' })
  const changed = base && (base.paused !== current.paused || base.heads.join() !== current.heads.join())
  const adjusting = Boolean(base?.return && !base.paused && !newBreak)
  const conflict = current.heads.length > 1
  const remaining = progress.card_backlog + progress.problem_backlog
  const held = progress.card_held + progress.problem_held
  const title = current.incomplete ? '休假记录待核对' : current.paused ? '复习休假中' :
    current.return ? remaining ? '正在分批补习' : '返学积压已清空' : '复习安排'

  /** edit 无参数，冻结当前版本，预填可调整限额及确认时区，无返回值或远端写入。 */
  function edit() {
    setBase(current)
    setNewBreak(false)
    setDate(current.paused ? current.return ?? '' : '')
    setZone(current.heads.length ? current.zone : Intl.DateTimeFormat().resolvedOptions().timeZone || current.zone)
    setCards(current.cards || 10)
    setProblems(current.problems || 2)
    setError('')
  }

  /** save 接收用户明确选择的动作，异步保存并刷新。网络中断时同一内容重试使用相同操作号，冲突要求重新核对。 */
  async function save(mode: BreakAction) {
    if (!base || saving || changed) return
    const body = { mode, parents: base.heads, zone: mode === 'adjust' ? base.zone : zone.trim(),
      ...(mode !== 'normal' && { cards, problems }), ...(mode === 'pause' && date && { return: date }),
      ...(mode === 'adjust' && { return: base.return }) }
    setSaving(true)
    try {
      const key = JSON.stringify(body)
      if (retry.current.key !== key) retry.current = { key, id: newID() }
      await practiceApi.changeBreak({ ...body, id: retry.current.id })
      setBase(undefined)
      setError('')
      reload()
    } catch (e) {
      setError(errText(e, '休假安排未能确认，请重试'))
      reload()
    } finally { setSaving(false) }
  }

  return <Card title={title} actions={!base && !current.incomplete && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={edit}>
    <CalendarDays size={14} />{conflict ? '统一安排' : current.paused ? '恢复或调整' : current.return ? '管理返学安排' : '安排休假'}
  </button>}>
    <div className="space-y-2 text-sm">
      {current.incomplete ? <Notice tone="warn">休假版本不完整或读取失败，暂缓派题。请同步后<button className="underline" onClick={reload}>重新读取</button>。</Notice> :
        current.paused ? <p>{current.return ? current.return + ' 起自动恢复 · ' + current.zone : '等你手动恢复'}。休假期间停止派题和学习提醒，保留已采纳的任务与原始到期日。</p> :
        current.return ? <p>从 {current.return} 起，每天最多补 {current.cards} 个卡片单元、{current.problems} 道题，按 {current.zone} 换日。仍有 {progress.card_backlog} 个卡片单元、{progress.problem_backlog} 道题待补。</p> :
        <p className="text-muted">休假时停止自动派题和提醒，返学后分批补齐积压。原有评分与间隔继续保留。</p>}
      {held > 0 && <p>暂缓 {progress.card_held} 个到期卡片单元、{progress.problem_held} 道到期题，均未记作完成。</p>}
      {conflict && <Notice tone="warn">
        <p>不同设备提交了多份安排。暂停优先，返学时采用较小限额，请核对后统一安排。</p>
        {current.choices.map(c => <p key={c.id}>{new Date(c.at * 1000).toLocaleString('zh-CN')} · {c.mode === 'normal' ? '常规复习' :
          (c.mode === 'resume' ? '立即恢复' : c.mode === 'adjust' ? '调整 ' + c.return + ' 起的补习量' : c.return ? c.return + ' 恢复' : '无限期暂停') + ' · ' + c.zone + ' · 每天 ' + c.cards + ' 卡 / ' + c.problems + ' 题'}</p>)}
      </Notice>}
      {base && <div className="space-y-3 border-t border-hairline pt-3">
        {changed && <Notice tone="warn">当前安排已变化，请核对后<button className="underline" onClick={edit}>载入最新版本</button>。</Notice>}
        <fieldset className="grid min-w-0 gap-3 sm:grid-cols-2" disabled={saving || busy || changed}>
          {adjusting ? <p className="sm:col-span-2">保留 {base.return} 的返学日和 {base.zone} 时区，今天已补习的单元仍占名额。</p> : <>
          <Field label="自动恢复日期（留空则手动恢复）"><input className="ui-input" type="date" value={date} onChange={e => setDate(e.target.value)} /></Field>
          <Field label="休假时区"><input className="ui-input" placeholder="Asia/Shanghai" value={zone} onChange={e => setZone(e.target.value)} /></Field>
          </>}
          <Field label="每日补卡单元（1–500）"><input className="ui-input" type="number" min={1} max={500} value={cards || ''} onChange={e => setCards(Number(e.target.value))} /></Field>
          <Field label="每日补题（1–100）"><input className="ui-input" type="number" min={1} max={100} value={problems || ''} onChange={e => setProblems(Number(e.target.value))} /></Field>
        </fieldset>
        <p className="text-xs text-muted">{!adjusting && '自动恢复从所选日期零点开始。'}按原到期日先后补习，卡片仍受每日总量限制。返学后新到期的单元正常复习。</p>
        {error && <Notice tone="error">{error}</Notice>}
        <div className="flex flex-wrap gap-2">
          {base.paused && <button className="ui-btn ui-btn-primary" disabled={busy || saving || changed} onClick={() => save('resume')}>今天恢复并分批补习</button>}
          {adjusting ? <>
            <button className="ui-btn ui-btn-primary" disabled={busy || saving || changed} onClick={() => save('adjust')}>保存每日补习量</button>
            <button className="ui-btn" disabled={busy || saving || changed} onClick={() => setNewBreak(true)}>另设休假</button>
          </> : <button className="ui-btn" disabled={busy || saving || changed} onClick={() => save('pause')}>{base.paused ? '保存休假安排' : '从现在开始休假'}</button>}
          {(adjusting || (conflict && !base.paused && !base.return)) && <button className="ui-btn" disabled={busy || saving || changed} onClick={() => save('normal')}>取消分批，恢复常规队列</button>}
          <button className="ui-btn ui-btn-ghost" disabled={saving} onClick={() => setBase(undefined)}>取消</button>
        </div>
      </div>}
    </div>
  </Card>
}
