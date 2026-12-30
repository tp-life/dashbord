/** 研究任务编辑器。用户主动核对时才读取仓库定位，未保存的表单不进入路由、持久化缓存或外部服务。 */
import { PreviewTasks } from './PreviewQueue'
import { useEffect, useRef, useState } from 'react'
import { Card, CodelabView, Notice, type CodelabRepo } from './runtime'
import { errText } from './shared'
import { inspect, type Analysis, type Point, type ResearchGoal, type ResearchTask, type Step, type SubmitResearch } from './researchModel'

type Props = { scope: string; repos: CodelabRepo[]; goals: ResearchGoal[]; initial?: ResearchTask; busy: boolean; canTrace: boolean; rev: number; reload: () => void; submit: SubmitResearch; cancel: () => void }

/** redisWritePath 接收是否提供候选文件位置 linked（布尔值），返回可修改的教学样例，无网络操作或错误。
 * 这里仅给出常见的 Redis 7 路径。仓库版本、函数位置和调用关系都必须经本人选择的本机提交核对。 */
function redisWritePath(linked: boolean): Step[] {
  const steps = [
    { symbol: 'setCommand', flow: '解析命令参数和过期选项', file: 'src/t_string.c' },
    { symbol: 'setGenericCommand', flow: '检查 NX、XX 等条件，区分拒绝写入和成功写入的分支', file: 'src/t_string.c' },
    { symbol: 'setKey', flow: '更新键空间，核对覆盖旧值时过期时间如何处理', file: 'src/db.c' },
  ]
  return linked ? steps : steps.map(({ symbol, flow }) => ({ symbol, flow }))
}

/** Details 接收单个符号的本机即时解析及可选追踪回调，返回静态候选、动态待查和版本比较。基线缺失时不能断言函数刚刚新增。 */
export function Details({ point, follow }: { point: Point; follow?: (symbol: string) => void }) {
  const now = point.calls ?? [], prior = point.prior ?? []
  const added = now.filter(v => !prior.includes(v)), removed = prior.filter(v => !now.includes(v))
  return <div className="min-w-0 space-y-2 break-words text-xs">
    {!point.readable && <Notice tone="warn">工作区文件缺失或与提交不一致，以下只展示已提交版本。</Notice>}
    <p className="break-all font-mono">{point.file} · 第 {point.line} 行</p>
    {point.change && (point.change === 'unresolved' ? <p>基线版本未定位，可能已移动、改名或超出解析范围。</p> :
      <div className="space-y-1 rounded-lg bg-surface-subtle p-2">
        <p>{point.change === 'same' ? '函数内容相同' : '函数内容变化'} · 第 {point.before} 行 → 第 {point.line} 行</p>
        <p>新增候选　{added.join('、') || '无'}</p><p>移除候选　{removed.join('、') || '无'}</p>
      </div>)}
    <details><summary className="cursor-pointer">静态调用候选 · {now.length}{follow ? '　选择下一节点' : ''}</summary>
      <div className="mt-1 flex flex-wrap gap-1">{now.map(v => follow ? <button type="button" className="ui-btn ui-btn-sm max-w-full truncate" key={v} onClick={() => follow(v)}>{v}</button> : <span key={v}>{v}</span>)}</div>
    </details>
    <p className="text-muted">未解析的动态调用或表达式　{point.unknown?.join('、') || '未发现，仍可能有遗漏'}</p>
    {point.truncated && <Notice tone="warn">候选过多或过长，列表和变化仅覆盖已显示部分。</Notice>}
  </div>
}

/** ResearchBuilder 接收已核对工作区、仓库摘要与写入回调，返回路径编辑器。来源不可用时可主动切换手填，所有失败保留已写文字。 */
export function ResearchBuilder({ scope, repos, goals, initial, busy, canTrace, rev, reload, submit, cancel }: Props) {
  const [title, setTitle] = useState(initial?.title ?? '')
  const [goal, setGoal] = useState(initial?.goal ?? '')
  const [notes, note] = useState(initial?.notes ?? '')
  const [repo, selectRepo] = useState(initial?.repo ?? '')
  const [steps, setSteps] = useState<Step[]>(initial?.steps ?? [{ symbol: '' }, { symbol: '' }])
  const [versions, setVersions] = useState<string[]>([])
  const [base, chooseBase] = useState('')
  const [preview, show] = useState<Analysis>()
  const [reader, read] = useState<number>()
  const [pending, wait] = useState(false)
  const [problem, fail] = useState('')
  const request = useRef<AbortController | null>(null)
  const repoReady = !!repo && canTrace && repos.some(r => r.id === repo && r.cloned)
  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => {
    // 宿主撤权或切换仓库时销毁阅读器，迟到的分析不能恢复过期预览。保留个人说明以便另存手填版本。
    if (!repoReady) { request.current?.abort(); wait(false); read(undefined); show(undefined); setVersions([]) }
  }, [repoReady, repo])
  /** change 接收新节点列表，清除仅对应旧顺序的预览，无返回值。运行中的控件锁定，变更记录不得重用旧行号。 */
  function change(next: Step[]) { show(undefined); fail(''); setSteps(next) }
  /** patch 接收节点下标和部分内容，无返回值。本人说明不发送给解析器，只有改动定位才需重新核验。 */
  function patch(i: number, fields: Partial<Step>) {
    const next = steps.map((s, j) => j === i ? { ...s, ...fields } : s)
    if ('flow' in fields) setSteps(next)
    else change(next)
  }
  /** probe 接收是否实际检索函数，异步返回。版本目录与路径预览分开请求，点核对前不解析源码。 */
  async function probe(resolve: boolean) {
    // 用户连续核对时只允许最后一次请求更新版本列表，避免迟到的旧提交覆盖新选择。
    request.current?.abort()
    const ctl = request.current = new AbortController()
    wait(true); fail(''); show(undefined)
    try {
      const data = await inspect(scope, { repo, head: resolve ? versions[0] : '', base: resolve ? base : '', steps: resolve ? steps : [] }, ctl.signal)
      if (ctl.signal.aborted) return
      setVersions(data.versions)
      if (resolve) show(data)
      else chooseBase(initial?.head && data.versions.includes(initial.head) && initial.head !== data.head ? initial.head : '')
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '请核对本机源码与版本')) }
    finally { if (!ctl.signal.aborted) wait(false) }
  }
  /** save 无参数，提交本人选中的函数、相对位置和理解，返回异步任务。不保存旧的动态建议、调用候选和整个版本目录。 */
  async function save() {
    if (repo && !preview) return
    const pins = steps.map((s, i) => ({ symbol: s.symbol, flow: s.flow, ...(repo ? { file: s.file, line: preview?.steps?.[i].line } : {}) }))
    await submit({ kind: 'task', task: { title, notes, goal, steps: pins, ...(repo ? { repo, base, head: preview?.head } : {}) } })
  }
  if (reader !== undefined && repoReady) {
    const chosen = steps[reader]
    return <div className="space-y-2">
      <button className="ui-btn" onClick={() => read(undefined)}>返回路径编辑</button>
      <p className="text-xs text-muted">选择代码文件后点「选作研究节点」。这里只带回相对文件名和可识别的符号，提交前还需按版本核对。</p>
      <div className="h-[72vh] overflow-hidden rounded-lg border border-hairline">
        <CodelabView payload={{ view: 'reader', repoId: repo, rev, start: chosen.file ? { file: chosen.file } : undefined, onReload: reload, onBack: () => read(undefined),
          onResearch: p => { patch(reader, { file: p.file, symbol: p.symbol || chosen.symbol }); read(undefined) } }} />
      </div>
    </div>
  }
  return <fieldset className="min-w-0 space-y-4 text-sm" disabled={pending || busy}>
    <Card title="研究一次调用" description="先明确要解释的行为，再沿调用顺序记录数据和分支。没有仓库也可独立完成。">
      <div className="space-y-3">
        <input className="ui-input w-full" aria-label="研究问题" placeholder="例如 一次 SET 写入怎样更新字典和过期时间？" maxLength={120} value={title} onChange={e => setTitle(e.target.value)} />
        <div className="grid min-w-0 gap-2 sm:grid-cols-2">
          <label>学习目标<select className="ui-select mt-1 w-full" aria-label="关联学习目标" value={goal} onChange={e => setGoal(e.target.value)}>
            <option value="">独立任务</option>
            {goal && !goals.some(g => g.id === goal) && <option value={goal}>原目标不可用，请重新选择</option>}
            {goals.map(g => <option value={g.id} key={g.id}>{g.goal.title}</option>)}
          </select></label>
          <label>路径来源<select aria-label="路径来源" className="ui-select mt-1 w-full" value={repo} onChange={e => {
            // 新建时先从入口发现下一步，不要求先知道整条路径。切换仓库时清掉旧地址，保留已有个人说明。
            const next = steps.map(({ symbol, flow }) => ({ symbol, flow }))
            if (e.target.value && next.length === 2 && !next[1].symbol && !next[1].flow) next.pop()
            selectRepo(e.target.value); setVersions([]); chooseBase(''); change(next)
          }}>
            <option value="">手填路径</option>
            {repo && !repos.some(r => r.id === repo) && <option value={repo}>原仓库不可用</option>}
            {repos.map(r => <option key={r.id} value={r.id}>{r.display_name || r.id}{!r.cloned && ' · 未克隆'}</option>)}
          </select></label>
        </div>
        {!repo && !initial && !steps.some(s => s.symbol || s.flow) && !title && <button className="ui-btn ui-btn-sm" onClick={() => {
          setTitle('Redis SET 怎样把值写入键空间？')
          change(redisWritePath(false))
        }}>填入 Redis SET 手写示例</button>}
        {repo && repoReady && <div className="space-y-2">
          <p className="text-xs text-muted">读取本机 Git 提交的 Go 或 C 函数。调用按名称静态推测，未运行仓库程序，未展开宏和条件编译。核对不会更改工作树。</p>
          {!initial && !steps.some(s => s.symbol || s.flow || s.file) && <div className="space-y-1">
            <button className="ui-btn ui-btn-sm" onClick={() => {
              if (!title.trim()) setTitle('Redis SET 怎样把值写入键空间？')
              change(redisWritePath(true))
            }}>填入 Redis SET 候选路径</button>
            <p className="text-xs text-muted">按 Redis 7 的相对路径填写，不读取源码。请选择提交基线并核对，文件或符号不同可手动修改。</p>
          </div>}
          <button className="ui-btn" onClick={() => probe(false)}>读取本机版本</button>
          {!!versions.length && <p className="break-all font-mono text-xs">当前提交 {versions[0]}</p>}
          {versions.length === 1 && <Notice>本机仅有一次提交，浅克隆可能缺少历史。如需对比，请先在本机准备历史版本。</Notice>}
          <select className="ui-select w-full" aria-label="比较基线" value={base} onChange={e => { chooseBase(e.target.value); show(undefined) }}>
            <option value="">仅查看当前提交</option>
            {versions.slice(1).map(id => <option value={id} key={id}>对比 {id.slice(0, 12)}</option>)}
          </select>
        </div>}
        {repo && !repoReady && <Notice tone="warn">本机未克隆、来源停用或无权访问。请在源码阅读中关联对应版本，或选择手填路径。</Notice>}
        {!repo && (!canTrace || !repos.length) && <Notice>当前没有可追踪的仓库。可先手填路径，之后另存关联版本。</Notice>}
        {initial?.head && <p className="break-all text-xs text-muted">原记录 {initial.head}。另存不会改写原任务和作答。</p>}
      </div>
    </Card>
    <Card title="调用顺序与数据流" description="从一个入口核对静态候选，点击候选添加下一步，或手填 2 至 12 个节点。可记录关键结构、输入输出和分支。">
      <div className="space-y-3">
        {steps.map((step, i) => <section key={i} className="space-y-2 rounded-lg border border-hairline p-3">
          <div className="flex flex-wrap items-center gap-2">
            <strong>{i + 1} · {i ? '下一步' : '入口'}</strong>
            {repoReady && <button className="ui-btn ui-btn-sm" onClick={() => read(i)}>从源码选取</button>}
            {i > 0 && <button className="ui-btn ui-btn-sm" onClick={() => { const next = [...steps]; next.splice(i - 1, 2, steps[i], steps[i - 1]); change(next) }}>上移</button>}
            {steps.length > 1 && <button className="ui-btn ui-btn-sm" onClick={() => change(steps.filter((_, j) => j !== i))}>移除</button>}
          </div>
          {repo && <input aria-label={'相对文件 ' + (i + 1)} placeholder="仓库相对文件，如 src/t_string.c" className="ui-input w-full font-mono" value={step.file ?? ''} onChange={e => patch(i, { file: e.target.value })} />}
          <input aria-label={'函数名 ' + (i + 1)} className="ui-input w-full font-mono" placeholder="函数名" value={step.symbol} onChange={e => patch(i, { symbol: e.target.value })} />
          <input aria-label={'数据流 ' + (i + 1)} className="ui-input w-full" placeholder="关键数据和分支（可选）" value={step.flow ?? ''} onChange={e => patch(i, { flow: e.target.value })} />
          {preview?.steps?.[i] && <Details point={preview.steps[i]} follow={steps.length < 12 ? symbol => {
            const list = [...steps]
            list.splice(i + 1, 0, { file: step.file, symbol })
            change(list)
          } : undefined} />}
        </section>)}
        <div className="flex flex-wrap items-center gap-2">
          <button className="ui-btn" disabled={steps.length >= 12} onClick={() => change([...steps, { symbol: '' }])}>添加节点</button>
          {repoReady && <button className="ui-btn" disabled={steps.some(s => !s.file || !s.symbol)} onClick={() => probe(true)}>核对调用与版本</button>}
          {pending && <span>正在读取本机提交…</span>}
        </div>
        {canTrace && <PreviewTasks kinds={['trace']} scope={scope} disabled={pending || busy}
          input={repoReady && versions[0] && steps.every(s => s.file && s.symbol) ? {
            kind:'trace',repo,head:versions[0],base,steps:steps.map(({file,symbol}) => ({ file,symbol })),
          } : undefined}
          deliver={value => {
            if (busy || pending || value.kind !== 'trace' || !repos.some(r => r.id === value.input.repo && r.cloned)) return false
            // 不恢复此前的私人理解，只有定位完全相同的节点才沿用当前编辑器中的流转说明。
            selectRepo(value.input.repo)
            chooseBase(value.input.base)
            setVersions(value.data.versions)
            setSteps(value.input.steps.map((s,i) => s.file === steps[i]?.file && s.symbol === steps[i]?.symbol ? steps[i] : s))
            show(value.data)
            fail('')
            return true
          }} />}
        {problem && <Notice tone="error">{problem}</Notice>}
        <textarea aria-label="路径笔记" className="ui-textarea w-full" rows={3} value={notes} onChange={e => note(e.target.value)} placeholder="记下版本差异、持久化分支、待验证问题或实测依据…" />
        <p className="text-xs text-muted">保存后任务、定位、个人笔记与作答随学习模块同步和备份。请移除凭据和未获授权的内容。</p>
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!title.trim() || steps.length < 2 || steps.some(s => !s.symbol.trim()) || !!repo && (!preview || !repoReady)} onClick={save}>保存研究任务</button>
          <button className="ui-btn" onClick={cancel}>取消编辑</button>
        </div>
      </div>
    </Card>
  </fieldset>
}
