/** 算法专题入口。演算输入和播放游标只存在于本页，正式开卷仍走原有训练用例，避免一次观看被计作独立通过。 */
import { Extension } from './StudyExtensions'
import { useEffect, useId, useMemo, useState } from 'react'
import { Card, Notice } from './runtime'
import { guides, trace, type Frame, type Pattern, type Trace } from './algorithmTrace'

/** 题库预览只包含已保留的题号与当前设备未用的题号，避免把答案写入前端题库或下载到浏览器。 */
export type AlgorithmPool = { key: Pattern; name: string; items: string[]; fresh: string[]; completed: number; independent: number; proofs?: string[] }
/** 周赛由服务端按统一日期给出固定题序。混合抽题只在本页暂存，开卷时统一核对。 */
export type AlgorithmPaper = { title: string; scene: string; mode: 'exam' | 'strict'; minutes?: number; items: string[] }
type Props = {
  weekly?: AlgorithmPaper; challenge: (kind: 'weekly' | 'mixed', paper: AlgorithmPaper) => void
  selected: Pattern; pools: AlgorithmPool[]; targets: { id: string; name: string }[]
  start: (pool: AlgorithmPool, ids: string[], concept: string, fresh: boolean) => void
  resume: (id: string) => void; pending: { head: string; set: { items: string[]; title: string }; current?: unknown }[]
}

/** Graph 接收有向边和当前帧，返回可缩放的顶点图。箭头在目标圆外截止，同向重边合并显示，自环另画弧线。 */
function Graph({ edges, frame, tree }: { edges?: number[][]; frame: Frame; tree?: boolean }) {
  const marker = useId().replace(/[^a-z0-9]/gi, '')
  // 树节点使用层序编号，与下方状态表一一对应，即使节点值相同也不会混淆。
  const points = tree ? [[180, 25], [90, 90], [270, 90], [45, 163], [135, 163], [225, 163], [315, 163]].slice(0, frame.values.length) : [[32, 95], [123, 34], [123, 156], [230, 95], [324, 34], [324, 156]]
  const arcs = edges ?? points.slice(1).map((_, i) => [Math.floor(i / 2), i + 1])
  return <svg viewBox="0 0 360 190" aria-label={tree ? '完全二叉树，圆内为节点值' : '有向图，圆内为顶点号'} role="img" className="mx-auto block w-full max-w-[440px] text-muted">
    <defs><marker id={marker} viewBox="0 0 8 8" refX="8" refY="4" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 0L8 4L0 8Z" fill="currentColor" /></marker></defs>
    {arcs.map(([u, v], index) => {
      const [x, y] = points[u], [a, b] = points[v]
      const length = Math.hypot(a - x, b - y) || 1
      const dx = (a - x) * 21 / length, dy = (b - y) * 21 / length
      const path = u === v ? 'M' + (x - 12) + ' ' + (y - 15) + ' c-24 -22 48 -22 24 0'
        : 'M' + (x + dx) + ' ' + (y + dy) + ' L' + (a - dx) + ' ' + (b - dy)
      return <path key={index} d={path} markerEnd={'url(#' + marker + ')'} fill="none" stroke="currentColor" strokeWidth="1.8" />
    })}
    {points.map(([x, y], i) => <g key={i} transform={'translate(' + x + ' ' + y + ')'}>
      <circle r="18" className={frame.active.includes(i) ? 'fill-primary' : frame.marked.includes(i) ? 'fill-surface-subtle stroke-primary' : 'fill-surface stroke-current'} strokeWidth="2" />
      <text textAnchor="middle" y="5" fontSize={tree ? 12 : 14} fontWeight="600" className={frame.active.includes(i) ? 'fill-white' : 'fill-ink'}>{tree ? frame.values[i] : i}</text>
      {tree && <text x="22" y="3" fontSize="11" className="fill-current">#{i}</text>}
    </g>)}
  </svg>
}

/** TraceView 接收专题 Pattern、演算 Trace、共享游标 number 和解法及对照开关 boolean。
 * 返回该解法当前帧，短轨迹停在尾帧，避免回放另一侧时丢失结果。空轨迹返回空，不产生外部请求。
 */
function TraceView({ pattern, data, position, fast, compare }: { pattern: Pattern; data: Trace; position: number; fast: boolean; compare: boolean }) {
  const last = data.frames.length - 1
  const index = Math.min(position, last)
  const frame = data.frames[index]
  if (!frame) return null
  return <section className="min-w-0 space-y-3">
    {compare && <h4 className="font-semibold">{fast ? '优化解法' : '朴素解法'} · {index + 1} / {last + 1}</h4>}
    {(data.edges || pattern === 'tree') && <Graph edges={data.edges} frame={frame} tree={pattern === 'tree'} />}
      {pattern !== 'tree' && <>
      <div className="flex flex-wrap gap-1.5">{frame.values.map((value, i) =>
        <div key={i} className="relative min-w-9 text-center" style={pattern === 'list' ? { marginRight: 17 } : undefined}>
          <span className="block text-xs text-muted">{data.edges ? '点 ' : pattern === 'list' ? '#' : ''}{i}</span>
          <span className={'mt-1 block rounded-md border px-1.5 py-2 font-mono font-semibold ' +
            (frame.active.includes(i) ? 'border-primary bg-primary text-white' : frame.marked.includes(i) ? 'border-primary bg-surface text-primary-ink' : 'border-hairline bg-surface')}>
            {data.edges && value === -1 ? '∞' : value}
          </span>
          {pattern === 'list' && i + 1 < frame.values.length && <span className="absolute -right-5 bottom-2.5">→</span>}
        </div>)}</div>
      <p className="text-xs text-muted">{data.edges ? '格内为距起点的边数，∞ 表示尚未到达。' : pattern === 'list' && fast ? '实色为慢指针，描边为快指针。重合时只显示实色。' : '上方是下标，实色格为当前访问项，描边格为相关范围。'}</p>
      </>}
      {frame.state && <div className="text-xs text-muted">{pattern === 'tree' ? '各节点到叶子的最优和' : '前缀最优值 · 长度 0 代表空前缀'}
        <div className="mt-1 flex flex-wrap gap-1.5">{frame.state.map((value, i) => <div key={i} className="min-w-9 rounded border border-hairline bg-surface p-1 text-center">
          {pattern === 'tree' ? '#' : ''}{i}<strong className="block font-mono text-sm text-primary-ink">{value ?? '—'}</strong>
        </div>)}</div>
      </div>}
      <div className="min-h-16" aria-live="polite">
        <p>{frame.note}</p>
        {frame.detail && <p className="mt-1 tabular-nums text-muted">{frame.detail}</p>}
        {index === last && <strong className="block pt-1 text-primary-ink">{data.result}</strong>}
      </div>
  </section>
}

/** Player 接收选定模式，返回可输入、切换算法、暂停和回退的演示。解析错误留在当前表单，不回显上次演算的结论。 */
function Player({ pattern }: { pattern: Pattern }) {
  const guide = guides[pattern]
  const [fast, optimize] = useState(true)
  const [text, edit] = useState(guide.base)
  const [param, change] = useState(String(guide.initial ?? ''))
  const [index, seek] = useState(0)
  const [playing, play] = useState(false)
  const [compare, setCompare] = useState(false)
  const data = useMemo(() => {
    // 两侧共享原始输入而非演算中的数组。任何一侧解析失败都停止回放，避免把不同输入的结果放在一起。
    try { return (compare ? [false, true] : [fast]).map(mode => ({ ...trace(pattern, text, param, mode), fast: mode })) }
    catch (e) { return e instanceof Error ? e.message : '请核对演算输入。' }
  }, [pattern, text, param, fast, compare])
  const last = typeof data === 'string' ? 0 : Math.max(0, ...data.map(run => run.frames.length - 1))
  /** reset 无参数，改变输入时回到第一个画面，不复用旧数组下标，无返回值或错误。 */
  function reset() { play(false); seek(0) }
  useEffect(() => {
    // 每步只安排一个定时器。手动切换、卸载或退到后台时停止，避免返回页面时错过讲解。
    if (!playing || index >= last) return
    const stop = () => play(false)
    const timer = window.setTimeout(() => { seek(index + 1); if (index + 1 === last) stop() }, 1350)
    document.addEventListener('visibilitychange', stop)
    return () => { window.clearTimeout(timer); document.removeEventListener('visibilitychange', stop) }
  }, [playing, index, last])
  return <section className="space-y-3 text-sm">
    <p>{guide.signal}</p>
    <div className="flex flex-wrap gap-2">{[false, true].map(value =>
      <button key={String(value)} className={'ui-btn ui-btn-sm ' + (!compare && value === fast ? 'ui-btn-primary' : '')} aria-pressed={!compare && value === fast}
        onClick={() => { reset(); setCompare(false); optimize(value) }}>{value ? '优化解法' : '朴素解法'}</button>)}
      <button className={'ui-btn ui-btn-sm ' + (compare ? 'ui-btn-primary' : '')} aria-pressed={compare}
        onClick={() => { reset(); setCompare(!compare) }}>并排回放</button>
    </div>
    {compare ? <div className="grid gap-2 text-muted lg:grid-cols-2">
      <p>朴素解法 · {guide.simple}</p><p>优化解法 · {guide.fast}</p>
    </div> : <p className="text-muted">{fast ? guide.fast : guide.simple}</p>}
    <div className="flex flex-wrap items-end gap-2">
      <label className="min-w-[9rem] flex-1">{pattern === 'bfs' ? '有向边 · 用空格分隔' : pattern === 'tree' ? '完全二叉树层序 · 最多 7 项' : pattern === 'list' ? '从头到尾的节点值 · 最多 9 项' : '输入数组 · 最多 9 项'}
        <input className="ui-input mt-1 w-full font-mono" aria-label="演算输入" value={text} maxLength={120} onChange={e => { reset(); edit(e.target.value) }} />
      </label>
      {guide.param && <label className="w-24">{guide.param}<input className="ui-input mt-1 w-full" value={param} maxLength={4}
        onChange={e => { reset(); change(e.target.value) }} /></label>}
      <button className="ui-btn" onClick={() => { reset(); edit(guide.base); change(String(guide.initial ?? '')) }}>恢复示例</button>
    </div>
    {typeof data === 'string' ? <Notice tone="warn">{data}</Notice> : <div className="space-y-3 rounded-xl border border-hairline bg-surface-subtle p-3">
      <div className={compare ? 'grid min-w-0 gap-3 lg:grid-cols-2' : ''}>
        {data.map(run => <TraceView key={String(run.fast)} pattern={pattern} data={run} position={index} fast={run.fast} compare={compare} />)}
      </div>
      {compare && <p className="text-xs text-muted">每步推进一个演示画面。先完成的一侧保持结果，画面数量不代表运行耗时。</p>}
      <input className="block w-full" aria-label="演算进度" type="range" value={index} min={0} max={last} onChange={e => { play(false); seek(Number(e.target.value)) }} />
      <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" disabled={!index} onClick={() => { play(false); seek(index - 1) }}>上一步</button>
        <button className="ui-btn ui-btn-primary ui-btn-sm" onClick={() => { if (index === last) seek(0); play(!playing) }}>
          {playing ? '暂停' : index === last ? '重播' : '播放'}</button>
        <button className="ui-btn ui-btn-sm" disabled={index === last} onClick={() => { play(false); seek(index + 1) }}>下一步</button>
        <button className="ui-btn ui-btn-sm" disabled={index === last} onClick={() => { play(false); seek(last) }}>看结果</button>
        <span className="ml-auto tabular-nums text-muted">{index + 1} / {last + 1}</span>
      </div>
    </div>}
    <div className="grid gap-3 sm:grid-cols-2">
      <div><h4 className="font-semibold">适用边界</h4><p>{guide.boundary}</p></div>
      <div><h4 className="font-semibold">容易出错的例子</h4><p>{guide.example}</p></div>
    </div>
    <details><summary className="cursor-pointer text-primary-ink">查看优化思路模板</summary>
      <pre className="mt-2 whitespace-pre-wrap break-words rounded-lg bg-surface-subtle p-3 text-xs">{guide.template}</pre>
    </details>
  </section>
}

/** Challenges 接收本周题目、可选题池、历史会话及开卷回调，返回限时与混合训练选项。
 * 抽签只决定题号，过期后保留原选择并要求重抽。服务端再次核对题目和倒计时，不依赖浏览器时钟。
 */
function Challenges({ weekly, pools, challenge, pending, resume }: Pick<Props, 'weekly' | 'pools' | 'challenge' | 'pending' | 'resume'>) {
  const [drawn, setDrawn] = useState<AlgorithmPool[]>([])
  const available = pools.filter(p => p.fresh.length)
  const valid = drawn.every(p => available.some(q => q.key === p.key && q.fresh[0] === p.fresh[0]))
  const matches = pending.filter(s => weekly && s.set.title === weekly.title && s.set.items.join() === weekly.items.join())
  const seen = weekly?.items.filter(id => !available.some(p => p.fresh.includes(id))).length ?? 0
  /** draw 无参数，从不重复的专题中抽三项，无返回值。按钮仅在候选足够时启用，抽取不产生学习记录。 */
  function draw() {
    const rest = [...available]
    const result: AlgorithmPool[] = []
    while (rest.length && result.length < 3) {
      result.push(...rest.splice(Math.floor(Math.random() * rest.length), 1))
    }
    setDrawn(result)
  }
  return <div className="grid gap-4 border-t border-hairline pt-4 text-sm md:grid-cols-2">
    <section className="space-y-2">
      <h3 className="font-semibold">跨专题随机练习</h3>
      <p className="text-muted">从三个不同专题各抽一道未开卷题。抽到后先核对范围，再开始严格训练。</p>
      {drawn.length > 0 && <p>{drawn.map(p => p.name).join(' · ')}</p>}
      {!valid && <Notice tone="warn">题目已变化，请重新抽题。</Notice>}
      {available.length < 3 ? <p>剩余未开卷专题不足三个。</p> : <div className="flex flex-wrap gap-2">
        <button className="ui-btn" onClick={draw}>{drawn.length ? '重新抽题' : '随机抽三题'}</button>
        {valid && drawn.length === 3 && <button className="ui-btn ui-btn-primary" onClick={() => challenge('mixed', {
          title: '跨专题随机练习', scene: '算法综合', mode: 'strict', items: drawn.map(p => p.fresh[0]),
        })}>开始混合练习</button>}
      </div>}
    </section>
    {weekly && <section className="space-y-2">
      <h3 className="font-semibold">{weekly.title}</h3>
      <p className="text-muted">个人挑战 · {weekly.items.length} 题中已开卷 {seen} 题。每周一按 UTC 换题，不提供提示，暂停仍计时。</p>
      {matches.some(s => s.current) ? matches.filter(s => s.current).map(s => <button key={s.head} className="ui-btn" onClick={() => resume(s.head)}>继续本周挑战</button>)
        : <button className="ui-btn" onClick={() => challenge('weekly', weekly)}>{matches.length ? '重练本周试卷' : '开始本周挑战'} · {weekly.minutes} 分钟</button>}
    </section>}
  </div>
}

/** AlgorithmLab 接收专题号、只读题组、知识点、在途试卷和开卷、接续回调，返回专题区。缺少题组时不开放提交，实际版本由服务端再次检查。 */
export function AlgorithmLab({ selected, pools, targets, start, pending, resume, weekly, challenge }: Props) {
  const [concept, choose] = useState('')
  const pool = pools.find(p => p.key === selected)
  const unfinished = pending.filter(s => s.current && s.set.items.some(id => pool?.items.includes(id)))
  return <Card title="算法专题" description="切换解法，观察同一组输入的每一步。演算不会计分或运行你的代码。">
    <div className="min-w-0 space-y-4 break-words">
      <nav className="flex flex-wrap gap-1.5" aria-label="算法模式">
        {pools.map(p => <a className={'ui-btn ui-btn-sm ' + (p.key === selected ? 'ui-btn-primary' : '')}
          key={p.key} href={'#practice/pattern:' + p.key} aria-current={p.key === selected ? 'page' : undefined}>{p.name}</a>)}
      </nav>
      {pool && guides[selected] ? <>
        <Player pattern={selected} key={selected} />
        <Extension name="lab"><a className="ui-btn" href={'#practice/lab:' + selected}>用专题样例写代码</a></Extension>
        <section className="space-y-2 border-t border-hairline pt-3 text-sm">
          <h3 className="font-semibold">换个场景独立练习</h3>
          <p className="text-muted">本机记录中还有 {pool.fresh.length} / {pool.items.length} 题未开卷。确认后进入严格训练，先作答再看提示。专项成绩与原题复测分别计算。</p>
          <p>首练已交 {pool.completed} 题 · 独立通过 {pool.independent} 题</p>
          {!!pool.proofs?.length && <div className="flex flex-wrap gap-2">
            {pool.proofs.map((id, index) => <a key={id} className="ui-btn ui-btn-sm" href={'#practice/feedback:' + id}>核对首练依据 · {index + 1}</a>)}
          </div>}
          <p className="text-xs text-muted">交卷后只统计首次开卷的首次提交。须正确、无辅助且自评至少基本掌握。离线记录合并后重算，不直接提升掌握等级。</p>
          <label className="block">知识点
            <select className="ui-select ml-2 max-w-[70%]" value={concept} onChange={e => choose(e.target.value)}>
              <option value="">自由练习</option>{targets.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select>
          </label>
          <div className="flex flex-wrap gap-2">
            {unfinished.map(s => <button key={s.head} className="ui-btn" onClick={() => resume(s.head)}>继续 · {s.set.title}</button>)}
            <fieldset className="flex flex-wrap gap-2" disabled={!!concept && !targets.some(t => t.id === concept)}>
              {pool.fresh.length > 0 ? <>
                <button className="ui-btn ui-btn-primary" onClick={() => start(pool, pool.fresh.slice(0, 1), concept, true)}>练一道未开卷题</button>
                {pool.fresh.length > 1 && <button className="ui-btn" onClick={() => start(pool, pool.fresh, concept, true)}>练全部未开卷题 · {pool.fresh.length} 题</button>}
              </> : <button className="ui-btn" onClick={() => start(pool, pool.items, concept, false)}>重新练习本组 · {pool.items.length} 题</button>}
            </fieldset>
          </div>
        </section>
        <Challenges weekly={weekly} pools={pools} pending={pending} resume={resume} challenge={challenge} />
      </> : <Notice>专题暂不可用，请重新选择。</Notice>}
    </div>
  </Card>
}
