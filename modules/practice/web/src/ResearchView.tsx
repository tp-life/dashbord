/** 源码研究的个人任务列表。来源不可用时仍能手填、复述和查看研究记录。注销和锁定立即卸载个人内容。 */
import { useEffect, useRef, useState } from 'react'
import { api, Card, codelabApi, Notice, Page, PageHeader, type CodelabRepo } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText, newID } from './shared'
import { researchPlan, type DraftGoal } from './reusePlan'
import { ResearchBuilder } from './ResearchBuilder'
import { ResearchReview } from './ResearchReview'
import { studyPath, type ResearchBoard, type ResearchGoal, type ResearchEvent, type ResearchTask, type SubmitResearch } from './researchModel'

type Props = { draftGoal: DraftGoal; rev: number; enabled: boolean; reload: () => void }
type View = { page: 'list' } | { page: 'create'; initial?: ResearchTask } | { page: 'detail'; id: string; blind: boolean }

/** ResearchView 接收刷新序号、源码功能状态和刷新回调，返回当前身份的任务页面。请求取消和身份切换后旧结果不会覆盖页面。 */
export function ResearchView({ draftGoal, rev, enabled, reload }: Props) {
  const [board, show] = useState<ResearchBoard>()
  const [error, fail] = useState('')
  const [locked, lock] = useState(false)
  useEffect(() => {
    /** clear 无参数，撤销可见研究内容，无返回值。重新打开时由服务端重取身份范围。 */
    function clear() { lock(true); show(undefined) }
    window.addEventListener(lockEvent, clear)
    window.addEventListener('dashbord:logout', clear)
    return () => { window.removeEventListener(lockEvent, clear); window.removeEventListener('dashbord:logout', clear) }
  }, [])
  useEffect(() => {
    if (locked) return
    const ctl = new AbortController()
    api<ResearchBoard>(studyPath, { signal: ctl.signal, cache: 'no-store' }).then(data => {
      if (!ctl.signal.aborted) { show(data); fail('') }
    }).catch(e => { if (!ctl.signal.aborted) fail(errText(e, '读取研究任务失败')) })
    return () => ctl.abort()
  }, [rev, locked])
  return <Page>
    <PageHeader title="源码研究" description="追踪一次调用，记录数据变化，再合上源码独立还原。" actions={<button className="ui-btn" onClick={() => { lock(false); reload() }}>刷新研究记录</button>} />
    {error && <Notice tone="error">{error}</Notice>}
    {locked ? <Notice>工作区已锁定。请在原账号重新加载。</Notice> : board ?
      <ResearchSpace draftGoal={draftGoal} key={board.scope} board={board} rev={rev} enabled={enabled} reload={reload} /> : !error && <Notice>正在读取研究任务…</Notice>}
  </Page>
}

/** ResearchSpace 接收当前任务投影及来源状态，返回列表、编辑器或闭卷页面。实时刷新保留未交内容，所有写入按操作号幂等重试。 */
function ResearchSpace({ draftGoal, board, rev, enabled, reload }: Props & { board: ResearchBoard }) {
  const [view, go] = useState<View>({ page: 'list' })
  const [repos, setRepos] = useState<CodelabRepo[]>([])
  const [goals, setGoals] = useState<ResearchGoal[]>([])
  const [archived, filter] = useState(false)
  const [search, find] = useState('')
  const [busy, wait] = useState(false)
  const [problem, fail] = useState('')
  const [message, tell] = useState('')
  const [waiting, expect] = useState('')
  const request = useRef<AbortController | null>(null)
  const pending = useRef<{ key: string; id: string } | null>(null)
  const { items, scope, available } = board
  const canTrace = enabled && available
  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => {
    // 来源目录与目标列表是可选提示。一个端口不可用时不能阻断另一个，也不能借旧目录申请执行权限。
    const ctl = new AbortController()
    if (canTrace) codelabApi.listRepos().then(data => { if (!ctl.signal.aborted) setRepos(data.items ?? []) }).catch(() => { if (!ctl.signal.aborted) setRepos([]) })
    else setRepos([])
    api<{ items: ResearchGoal[] }>('/api/practice/goals', { headers: { 'X-Practice-Scope': scope }, signal: ctl.signal, cache: 'no-store' }).then(data => {
      if (!ctl.signal.aborted) setGoals(data.items.filter(g => g.goal.status !== 'trashed'))
    }).catch(() => { if (!ctl.signal.aborted) setGoals([]) })
    return () => ctl.abort()
  }, [rev, scope, canTrace])
  useEffect(() => { if (waiting && items[waiting]) expect('') }, [items, waiting])

  /** navigate 接收下一页面，清空仅适用于当前表单的消息，无返回值。离开编辑页后新的相同输入也视为独立操作。 */
  function navigate(next: View) { pending.current = null; tell(''); fail(''); go(next) }
  /** submit 接收任务或学习事件，返回服务端确认的事件。网络失败保留原操作号与输入，回复迟到或身份失效时不再改写页面。 */
  const submit: SubmitResearch = async cmd => {
    if (request.current) return
    const ctl = request.current = new AbortController()
    const key = JSON.stringify(cmd)
    if (pending.current?.key !== key) pending.current = { key, id: newID() }
    const id = pending.current.id
    wait(true); fail(''); tell('')
    try {
      const saved = await api<ResearchEvent>(studyPath, { method: 'POST', headers: { 'X-Practice-Scope': scope }, signal: ctl.signal, timeoutMs: 12000,
        body: JSON.stringify({ ...cmd, id, root: cmd.root ?? id }) })
      if (ctl.signal.aborted) return
      pending.current = null
      if (cmd.kind === 'task') {
        expect(saved.id); go({ page: 'detail', id: saved.id, blind: false }); tell('研究任务已保存。')
      } else if (cmd.kind === 'note') tell('已追加研究笔记。')
      else if (cmd.kind === 'archive' || cmd.kind === 'restore') {
        filter(cmd.kind === 'archive'); go({ page: 'list' }); tell(cmd.kind === 'archive' ? '已归档，历史仍然保留。' : '已恢复研究任务。')
      }
      reload()
      return saved
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '保存失败，已保留输入')) }
    finally { request.current = null; wait(false) }
  }
  const rows = Object.values(items).filter(r => r.archived === archived && r.task.title.toLowerCase().includes(search.trim().toLowerCase())).sort((a, b) => b.at - a.at || a.id.localeCompare(b.id))
  const current = view.page === 'detail' ? items[view.id] : undefined
  return <div className="min-w-0 space-y-4 text-sm">
    {problem && <Notice tone="error">{problem}</Notice>}
    {message && <Notice>{message}</Notice>}
    {board.missing && <Notice tone="warn">部分笔记或复述正在等待原任务同步，其他记录可继续使用。</Notice>}
    {view.page === 'create' ? <ResearchBuilder scope={scope} initial={view.initial} canTrace={canTrace} repos={repos} goals={goals} rev={rev} reload={reload} busy={busy} submit={submit} cancel={() => navigate({ page: 'list' })} /> :
      view.page === 'detail' ? current ? <ResearchReview key={current.id} record={current} goals={goals} scope={scope} linked={canTrace && repos.some(r => r.id === current.task.repo && r.cloned)} rev={rev} reload={reload} busy={busy} submit={submit} startBlind={view.blind}
        back={() => navigate({ page: 'list' })} copy={() => navigate({ page: 'create', initial: current.task })} /> :
        <div className="space-y-2"><Notice>{waiting === view.id ? '正在同步保存结果…' : '当前任务不可用，请刷新记录。'}</Notice><button className="ui-btn" onClick={() => navigate({ page: 'list' })}>返回研究列表</button></div> :
        <>
          <div className="flex flex-wrap items-center gap-2">
            <button className="ui-btn ui-btn-primary" onClick={() => navigate({ page: 'create' })}>新建研究任务</button>
            <button className="ui-btn" onClick={() => filter(!archived)}>{archived ? '查看进行中' : '查看已归档'}</button>
            {enabled && <a className="ui-btn" href="#practice/repos">我的仓库</a>}
            <input className="ui-input min-w-0 flex-1" aria-label="搜索研究任务" placeholder="按研究问题筛选" value={search} onChange={e => find(e.target.value)} />
          </div>
          {!canTrace && <Notice>源码模块未启用或不支持追踪。手填任务、复述和个人笔记仍可使用。</Notice>}
          {!rows.length && <Card title={search || archived ? '没有匹配的研究任务' : '从一次请求开始'} ><p className="text-muted">选择入口、追踪分支，写下每个节点改变的数据。也可用 Redis SET 手写示例体验闭卷复述。</p></Card>}
          {rows.map(r => <Card key={r.id} title={r.task.title} description={(r.task.head ? '提交 ' + r.task.head.slice(0, 12) : '手填路径') + ' · ' + (r.history ?? []).filter(e => e.kind === 'recall').length + ' 次复述 · ' + new Date(r.at * 1000).toLocaleDateString('zh-CN')}>
            <div className="flex flex-wrap gap-2">
              {!r.archived && <button className="ui-btn" disabled={busy} onClick={() => draftGoal(researchPlan(r))}>按标题与调用符号起草学习目标</button>}
              {!r.archived && <button className="ui-btn ui-btn-primary" onClick={() => navigate({ page: 'detail', id: r.id, blind: true })}>直接闭卷复述</button>}
              <button className="ui-btn" onClick={() => navigate({ page: 'detail', id: r.id, blind: false })}>查看路径与笔记</button>
            </div>
          </Card>)}
        </>}
  </div>
}
