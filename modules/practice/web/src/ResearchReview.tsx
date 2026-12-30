/** 闭卷还原与复盘。独立作答时卸载阅读器和历史内容，只保留任务问题；交卷后逐项核对，不把阅读动作当作学习成绩。 */
import { useEffect, useRef, useState } from 'react'
import { Card, CodelabView, Notice } from './runtime'
import { errText } from './shared'
import { Details } from './ResearchBuilder'
import { inspect, pathScore, relations, type Analysis, type ResearchEvent, type ResearchGoal, type StudyRecord, type SubmitResearch } from './researchModel'

type Props = { scope: string; record: StudyRecord; goals: ResearchGoal[]; linked: boolean; busy: boolean; rev: number; reload: () => void; submit: SubmitResearch; copy: () => void; back: () => void; startBlind: boolean }

/** Attempt 接收一次复述与原任务，返回符号逐项对照和本人的解释。顺序正确不等同于解释正确或程序已经实际运行。 */
function Attempt({ event, record }: { event: ResearchEvent; record: StudyRecord }) {
  const order = event.order ?? []
  const { steps } = record.task
  const score = pathScore(steps, order)
  return <div className="space-y-2 break-words text-sm">
    <p className="font-semibold">{score.exact ? '路径顺序一致' : '路径仍有差异'} · {score.matched} / {score.total} 个位置一致</p>
    <div className="grid grid-cols-[2rem_1fr_1fr] gap-2 text-xs text-muted"><span>步骤</span><span>你的复述</span><span>原记录</span></div>
    {Array.from({ length: score.total }, (_, i) => <div key={i} className={'grid grid-cols-[2rem_minmax(0,1fr)_minmax(0,1fr)] gap-2 break-all rounded-md py-1 font-mono text-xs ' + (order[i] === steps[i]?.symbol ? 'bg-emerald-500/10' : 'bg-amber-500/15')}>
      <span>{i + 1}</span><span>{order[i] || '遗漏'}</span><span>{steps[i]?.symbol || '多写'}</span>
    </div>)}
    <p className="whitespace-pre-wrap">{event.text}</p>
    <p className="text-xs text-muted">这里只核对函数名和顺序，数据流、条件分支与实际行为请对照下方路径自行复核。</p>
  </div>
}

/** ResearchReview 接收固定任务、可用来源与保存、返回回调，返回阅读、复述或回看页面。仓库版本变化时不跳到可能已失效的行号。 */
export function ResearchReview({ scope, record, linked, goals, busy, rev, reload, submit, copy, back, startBlind }: Props) {
  const [blind, close] = useState(startBlind && !record.archived)
  const [answer, write] = useState('')
  const [explain, describe] = useState('')
  const [memo, note] = useState('')
  const [witness, report] = useState('')
  const [last, display] = useState<ResearchEvent>()
  const [check, setCheck] = useState<Analysis>()
  const [error, fail] = useState('')
  const [loading, wait] = useState(false)
  const [reader, read] = useState<number>()
  const request = useRef<AbortController | null>(null)
  const { task, history, archived, id } = record
  const goal = goals.find(g => g.id === task.goal)
  const order = answer.trim().split(/(?:[\s,，、→>]|->)+/).filter(Boolean)
  useEffect(() => {
    // 同步仓库或用户关闭功能后重新授权，禁止继续显示上一次查询得到的动态信息。
    request.current?.abort(); setCheck(undefined); wait(false)
    // 即使仓库仍然可用，新的工作区版本也可能已改变行号或授权。关闭旧阅读器，再次打开前重新核验。
    read(undefined)
    return () => request.current?.abort()
  }, [linked, rev])
  /** confirmSource 接收可选节点下标，核对版本并按需打开阅读器，返回异步任务。错误只影响阅读入口，保留学习记录。 */
  async function confirmSource(index?: number) {
    request.current?.abort()
    const ctl = request.current = new AbortController()
    fail(''); wait(true); setCheck(undefined)
    try {
      const result = await inspect(scope, task, ctl.signal)
      if (ctl.signal.aborted) return
      if (result.steps?.some((p, i) => p.line !== task.steps[i].line)) throw Error('函数位置有变化，请另存新版后对比。')
      setCheck(result)
      if (index !== undefined && !result.steps?.[index]?.readable) throw Error('本机文件已修改、缺失或无法精确定位。仍可查看提交内的调用关系。')
      read(index)
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '原仓库暂不可用，个人笔记和复述仍可使用。')) }
    finally { if (!ctl.signal.aborted) wait(false) }
  }
  /** finish 无参数，异步保存独立作答。提交确认前始终隐藏原文和历史，错误保留当前输入供重试。 */
  async function finish() {
    const event = await submit({ kind: 'recall', root: id, order, text: explain })
    if (event) { display(event); close(false); write(''); describe('') }
  }
  if (blind) return <Card title={task.title} description="闭卷还原 · 本页已收起源码、参考路径与以往作答。请自行关闭其他窗口中的参考资料。">
    <div className="space-y-3 text-sm">
      <label className="block">从入口开始，按实际顺序写出函数名
        <textarea autoComplete="off" spellCheck={false} aria-label="独立还原路径" value={answer} onChange={e => write(e.target.value)} className="ui-textarea mt-1 w-full font-mono" rows={3} placeholder="用空格、箭头或换行分隔，不需要括号" />
      </label>
      <label className="block">不用源码解释每一步的数据变化、分支和不确定之处
        <textarea aria-label="独立复述说明" value={explain} onChange={e => describe(e.target.value)} className="ui-textarea mt-1 w-full" rows={6} />
      </label>
      {archived && <Notice tone="warn">任务已经归档，本次文字仍可复制。</Notice>}
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-primary" disabled={busy || archived || !order.length || !explain.trim()} onClick={finish}>提交并核对</button>
        <button className="ui-btn" disabled={busy} onClick={() => {
          if ((answer || explain) && !window.confirm('放弃未提交的复述并展开原路径？')) return
          close(false); write(''); describe('')
        }}>放弃本次复述</button>
      </div>
    </div>
  </Card>
  if (reader !== undefined && linked && task.repo) {
    const step = task.steps[reader]
    return <div className="space-y-2">
      <button className="ui-btn" onClick={() => read(undefined)}>关闭源码，回到研究</button>
      <p className="text-xs text-muted">打开前已核对本机文件与提交内容。编辑文件后请重新核对。</p>
      <div className="h-[72vh] overflow-hidden rounded-lg border border-hairline">
        <CodelabView payload={{ view: 'reader', repoId: task.repo, start: { file: step.file!, line: step.line }, rev, onBack: () => read(undefined), onReload: reload }} />
      </div>
    </div>
  }
  return <div className="min-w-0 space-y-4 break-words text-sm">
    <div className="flex flex-wrap gap-2">
      <button className="ui-btn" disabled={busy} onClick={back}>返回研究列表</button>
      {!archived && <button className="ui-btn ui-btn-primary" disabled={busy || loading} onClick={() => { close(true); setCheck(undefined); fail('') }}>关闭资料并复述</button>}
      <button className="ui-btn" disabled={busy} onClick={copy}>另存研究版本</button>
      <button className="ui-btn" disabled={busy} onClick={() => submit({ root: id, visibility: record.visibility, kind: archived ? 'restore' : 'archive' })}>{archived ? '恢复任务' : '归档任务'}</button>
    </div>
    {last?.order && <Card title="本次还原核对"><Attempt event={last} record={record} /></Card>}
    <Card title={task.title} description={task.repo ? '提交内的位置由源码模块核对。静态关系不保证运行时经过该分支。' : '手填路径 · 未核对本机源文件'}>
      <div className="min-w-0 space-y-3">
        {task.goal && (goal ? <a className="text-primary-ink" href={'#practice/goals:' + goal.id}>学习目标 · {goal.goal.title}</a> : <Notice>关联目标不可用，原任务和复述仍保留。</Notice>)}
        {task.repo && <div className="space-y-1">
          <p className="break-all font-mono text-xs">提交 {task.head}</p>
          {task.base && <p className="break-all font-mono text-xs">基线 {task.base}</p>}
          {linked ? <button className="ui-btn ui-btn-sm" disabled={loading} onClick={() => confirmSource()}>{loading ? '正在核对…' : '复查调用和版本差异'}</button> :
            <Notice>仓库未克隆、已停用或未获授权。请在源码阅读中关联对应版本，仍可追加笔记或复述。</Notice>}
        </div>}
        {error && <Notice tone="warn">{error}</Notice>}
        <ol className="space-y-2">{task.steps.map((s, i) => <li className="min-w-0 space-y-1" key={i}>
          {i > 0 && <div className="pl-3 text-xs text-muted">↓　{s.link ? relations[s.link] : '手填关系'}</div>}
          <div className="space-y-1 rounded-lg border border-hairline p-3">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="break-all font-mono">{i + 1}　{s.symbol}</strong>
              {s.file && <span className="break-all font-mono text-xs text-muted">{s.file}:{s.line}</span>}
              {task.repo && linked && <button className="ui-btn ui-btn-sm" disabled={loading} onClick={() => confirmSource(i)}>阅读此处</button>}
            </div>
            {s.flow && <p className="whitespace-pre-wrap">{s.flow}</p>}
            {check?.steps?.[i] && <Details point={check.steps[i]} />}
          </div>
        </li>)}</ol>
        {task.notes && <p className="whitespace-pre-wrap">{task.notes}</p>}
      </div>
    </Card>
    {!archived && <Card title="补充研究笔记" description="把静态推测与实际观察分开记录。实测依据来自本人，不自动判为验证通过。">
      <div className="space-y-2">
        <textarea className="ui-textarea w-full" aria-label="研究笔记" rows={3} value={memo} onChange={e => note(e.target.value)} placeholder="理解、疑问、版本差异或复述遗漏…" />
        <textarea className="ui-textarea w-full" aria-label="实测依据" rows={2} value={witness} onChange={e => report(e.target.value)} placeholder="可选，记录亲自验证的输入、观测方式和实际结果" />
        <button className="ui-btn" disabled={busy || !memo.trim()} onClick={async () => {
          if (await submit({ root: id, kind: 'note', text: memo, witness })) { note(''); report('') }
        }}>追加笔记</button>
      </div>
    </Card>}
    <Card title="复述与笔记历史" description="阅读位置和打开次数不计入还原结果。">
      {!history?.length && <p className="text-sm text-muted">暂无记录。</p>}
      {history?.map(e => <details key={e.id} className="space-y-2 border-t border-hairline py-2">
        <summary className="cursor-pointer">{e.order ? '闭卷复述 · ' + (pathScore(task.steps, e.order).exact ? '顺序一致' : '有差异') : '研究笔记'} · {new Date(e.at * 1000).toLocaleString('zh-CN')}</summary>
        {e.order ? <Attempt event={e} record={record} /> : <p className="whitespace-pre-wrap">{e.text}</p>}
        {e.witness && <p className="whitespace-pre-wrap text-xs text-muted">本人实测记录 · {e.witness}</p>}
      </details>)}
    </Card>
  </div>
}
