/** 学习目标页面。表单与远端投影分离，刷新只更新列表，用户确认前不会写入路线或成绩。 */
import { useEffect, useState } from 'react'
import { ArrowDown, ArrowUp, Plus, Target, Trash2 } from 'lucide-react'
import { api, Card, Field, Notice, Page, PageHeader, Tag, useShell } from './runtime'
import { errText } from './shared'

type Step = { id: string; title: string; minutes: number; requires: string[]; concept: string; concept_id?: string; source: string }
const labels = { active: '进行中', paused: '已暂停', completed: '已完成', archived: '已归档', trashed: '回收站' }
type Goal = {
  title: string; subject: string; deadline: string; minutes: number; criteria: string; accepted: string[]
  assessment: string; status: keyof typeof labels; template: string; nodes: Step[]
}
type Edit = { id: string; operation: string; version: string; goal: Goal }
type Item = Omit<Edit, 'operation'> & { conflicts: string[]; history: { id: string; after: Goal }[] }
type Concept = { id: string; name: string; uses: { goal: string; title: string; step: string; source: string }[] }

/** conceptIndex 接收目标投影，返回按稳定标识组织的知识点与引用。回收站隐藏的目标仍保留历史，恢复后可重新关联。
 * 此索引可由路线重建，不单独同步。未设置标识的旧数据只在原步骤显示，避免名称相同造成误关联。
 */
function conceptIndex(items: Item[]) {
  const index = new Map<string, Concept>()
  for (const item of items) {
    if (item.goal.status === 'trashed') continue
    for (const node of item.goal.nodes) {
      if (!node.concept_id) continue
      const entry: Concept = index.get(node.concept_id) ?? { id: node.concept_id, name: node.concept, uses: [] }
      entry.uses.push({ goal: item.id, title: item.goal.title, step: node.title, source: node.source })
      index.set(entry.id, entry)
    }
  }
  return [...index.values()]
}

/** readGoal 接收目标投影中的目标或历史版本，返回可供表单安全迭代的集合，不改变服务端版本或写入原记录。 */
function readGoal(goal: Goal): Goal {
  return { ...goal, accepted: goal.accepted ?? [], nodes: goal.nodes.map(n => ({ ...n, requires: n.requires ?? [] })) }
}

const templates = {
  go: { title: '掌握 Go 并发', subject: 'Go 编程', criteria: '独立实现协程池并通过取消和关闭测试\n解释如何避免数据竞争', steps: ['梳理 goroutine 生命周期', '练习 Channel 关闭规则', '用互斥锁保护共享状态', '实现可取消的协程池'] },
  english: { title: '完成一次英语工作汇报', subject: '英语', criteria: '脱稿介绍项目进度三分钟\n回答两个临场问题', steps: ['整理汇报词汇', '听读一段项目汇报', '脱稿复述进度', '模拟现场问答'] },
}

/** newStep 接收标题和可选前置标识（字符串），返回独立节点。随机源不可用时浏览器抛出异常。 */
function newStep(title = '', previous?: string): Step {
  return { id: newID(), title, minutes: 15, requires: previous ? [previous] : [], concept: '', source: '' }
}

/** newID 无参数，返回符合 UUID v4 格式的字符串。局域网 HTTP 下也可使用浏览器随机源，缺失时抛错。 */
function newID(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  return Array.from(bytes, (b, i) => ([4, 6, 8, 10].includes(i) ? '-' : '') + b.toString(16).padStart(2, '0')).join('')
}

/** createEdit 接收可选模板名，返回可预览草案。每次复制重建节点身份，不复用成绩或私有引用。 */
function createEdit(template?: keyof typeof templates): Edit {
  const model = template && templates[template]
  const id = newID()
  const nodes: Step[] = []
  for (const title of model?.steps || ['']) nodes.push(newStep(title, nodes.at(-1)?.id))
  return { id, operation: id, version: '', goal: {
    title: model?.title || '', subject: model?.subject || '', deadline: '', minutes: 45, criteria: model?.criteria || '',
    accepted: [], assessment: '', status: 'active', template: template || '', nodes,
  } }
}

/** checks 接收验收文本（字符串），返回按原顺序去空去重的条件，不生成任何评分或异常。 */
function checks(text: string) {
  return [...new Set(text.split('\n').map(line => line.trim()).filter(Boolean))]
}

/** GoalForm 接收草案、可复用概念列表、忙状态及编辑/提交/关闭回调。返回路线编辑器，提交错误由外层保留并展示。 */
function GoalForm({ edit, concepts, busy, change, submit, cancel }: {
  edit: Edit; concepts: Concept[]; busy: boolean; change: (v: Edit) => void; submit: (v: Edit) => void; cancel: () => void
}) {
  const g = edit.goal
  const total = g.nodes.reduce((sum, n) => sum + n.minutes, 0)
  /** patch 接收部分 Goal，更新本地表单，无返回值。已确认过的提交改动后改用新操作号，避免误用旧回执。 */
  function patch(fields: Partial<Goal>) {
    change({ ...edit, operation: edit.version ? newID() : edit.id, goal: { ...g, ...fields } })
  }
  /** update 接收节点标识和字段补丁，按标识更新，不修改依赖或节点顺序，无返回值和异常。 */
  function update(id: string, fields: Partial<Step>) {
    patch({ nodes: g.nodes.map(n => n.id === id ? { ...n, ...fields } : n) })
  }
  /** move 接收原位置和方向（数值），仅调整显示顺序。越界忽略，无返回值和异常。 */
  function move(index: number, by: number) {
    if (!g.nodes[index + by]) return
    const nodes = [...g.nodes]
    nodes.splice(index + by, 0, ...nodes.splice(index, 1))
    patch({ nodes })
  }
  return <Card title={edit.version ? '编辑目标' : '规划新目标'} description="确认前可以修改每一步。跳过自评会保留「未评估」。">
    <fieldset disabled={busy} className="min-w-0 space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="想达成什么"><input className="ui-input" value={g.title} maxLength={120} placeholder="例如，独立完成英语工作汇报" onChange={e => patch({ title: e.target.value })} /></Field>
        <Field label="学科"><input className="ui-input" value={g.subject} placeholder="例如，英语" onChange={e => patch({ subject: e.target.value })} /></Field>
        <Field label="每天可用分钟"><input className="ui-input" type="number" min={1} max={1440} value={g.minutes || ''} onChange={e => patch({ minutes: Number(e.target.value) })} /></Field>
        <Field label="截止日期（可选）"><input className="ui-input" type="date" value={g.deadline} onChange={e => patch({ deadline: e.target.value })} /></Field>
        <Field label="验收条件（每行一项）"><textarea className="ui-textarea" rows={3} value={g.criteria} onChange={e => patch({ criteria: e.target.value, accepted: g.accepted.filter(c => checks(e.target.value).includes(c)) })} /></Field>
        <Field label="当前起点"><select className="ui-select" value={g.assessment} onChange={e => patch({ assessment: e.target.value })}>
          <option value="">跳过自评</option><option value="beginner">刚入门</option><option value="familiar">了解基础</option><option value="experienced">有实践经验</option>
        </select></Field>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-ink">学习路线</h3>
        <span className="text-xs text-muted">{g.nodes.length} 步 · 共 {total} 分钟{g.minutes > 0 && total > 0 && ' · 约 ' + Math.ceil(total / g.minutes) + ' 天'}</span>
      </div>
      {g.nodes.map((n, i) => <div key={n.id} className="space-y-2 rounded-lg border border-hairline p-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-muted">第 {i + 1} 步</span>
          <input className="ui-input min-w-32 flex-1" aria-label="节点名称" placeholder="这一步要练什么" value={n.title} onChange={e => update(n.id, { title: e.target.value })} />
          <input className="ui-input w-20" type="number" aria-label="节点分钟" min={1} max={1440} value={n.minutes || ''} onChange={e => update(n.id, { minutes: Number(e.target.value) })} />
          <span className="text-xs text-muted">分钟</span>
          <button className="ui-icon-btn" aria-label="上移" disabled={!i} onClick={() => move(i, -1)}><ArrowUp size={15} /></button>
          <button className="ui-icon-btn" aria-label="下移" disabled={i === g.nodes.length - 1} onClick={() => move(i, 1)}><ArrowDown size={15} /></button>
          <button className="ui-icon-btn" aria-label="移除节点" disabled={g.nodes.length === 1} onClick={() => patch({ nodes: g.nodes.filter(x => x.id !== n.id).map(x => ({ ...x, requires: x.requires.filter(k => k !== n.id) })) })}><Trash2 size={15} /></button>
        </div>
        <div className="grid gap-2 sm:grid-cols-2">
          <div className="min-w-0 space-y-2">
            {concepts.length > 0 && <select className="ui-select w-full" aria-label="关联已有知识点" value={concepts.some(c => c.id === n.concept_id) ? n.concept_id : ''} onChange={e => {
              const entry = concepts.find(c => c.id === e.target.value)
              update(n.id, { concept: entry?.name ?? '', concept_id: entry?.id })
            }}>
              <option value="">单独记录知识点</option>
              {concepts.map(c => <option key={c.id} value={c.id}>{c.name} · {c.uses[0].title} / {c.uses[0].step}</option>)}
            </select>}
            <input className="ui-input w-full" aria-label="知识点" placeholder="知识点名称（可选）" value={n.concept} onChange={e => {
              // 手改名称只建立本节点的新引用。重命名共享概念需要单独的跨目标确认，不能在此偷偷修改其他路线。
              const concept = e.target.value
              const linked = concepts.some(c => c.id === n.concept_id)
              update(n.id, { concept, concept_id: concept.trim() ? (linked ? newID() : n.concept_id || newID()) : undefined })
            }} />
            {concepts.some(c => c.id === n.concept_id) && <p className="text-xs text-muted">已关联。改名会在本步骤建立独立知识点。</p>}
          </div>
          <input className="ui-input" aria-label="来源定位" placeholder="资料章节、页码或时间位置（可选）" value={n.source} onChange={e => update(n.id, { source: e.target.value })} />
        </div>
        {g.nodes.length > 1 && <details className="text-xs text-muted"><summary className="cursor-pointer">前置步骤 · {n.requires.map(id => g.nodes.find(x => x.id === id)?.title).join('、') || '无'}</summary>
          <div className="mt-2 flex flex-wrap gap-3">{g.nodes.map((x, j) => x.id !== n.id && <label key={x.id} className="flex items-center gap-1">
            <input type="checkbox" checked={n.requires.includes(x.id)} onChange={e => update(n.id, { requires: e.target.checked ? [...n.requires, x.id] : n.requires.filter(k => k !== x.id) })} />{j + 1}. {x.title}
          </label>)}</div>
        </details>}
      </div>)}
      <button className="ui-btn" onClick={() => patch({ nodes: [...g.nodes, newStep()] })}><Plus size={15} />添加步骤</button>
      <div className="flex justify-end gap-2 border-t border-hairline pt-3">
        <button className="ui-btn" onClick={cancel}>取消</button>
        <button className="ui-btn ui-btn-primary" onClick={() => submit(edit)}>{busy ? '正在保存…' : edit.version ? '保存修订' : '确认创建'}</button>
      </div>
    </fieldset>
  </Card>
}

/** GoalsView 接收刷新序号 rev 与刷新回调 onReload，返回学习目标列表。网络或并发错误保留当前草案。 */
export function GoalsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const [items, setItems] = useState<Item[] | null>(null)
  const [edit, setEdit] = useState<Edit | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [scope, setScope] = useState('current')
  const [conceptID, setConceptID] = useState('')
  const { notify } = useShell()
  useEffect(() => {
    let stale = false
    api<{ items: Item[] }>('/api/practice/goals').then(data => { if (!stale) setItems(data.items.map(item => ({
      ...item, goal: readGoal(item.goal), history: item.history.map(r => ({ ...r, after: readGoal(r.after) })),
    }))) })
      .catch(e => { if (!stale) setError(errText(e, '读取学习目标失败')) })
    return () => { stale = true }
  }, [rev])
  /** save 接收已确认 Edit，异步写入并通知宿主刷新。失败提示具体原因，重试可复用同一操作号。 */
  async function save(value: Edit) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await api('/api/practice/goals', { method: 'POST', body: JSON.stringify(value) })
      setEdit(null)
      setConceptID('')
      setScope(['trashed', 'archived'].includes(value.goal.status) ? value.goal.status : 'current')
      onReload()
      notify('学习目标已保存')
    } catch (e) { setError(errText(e, '保存失败，请重试')) }
    finally { setBusy(false) }
  }
  /** revise 接收当前投影和变更字段，构造携带原版本的修订。返回 Edit；随机源不可用时抛错。 */
  function revise(item: Item, fields: Partial<Goal>): Edit {
    return { id: item.id, operation: newID(), version: item.version, goal: { ...item.goal, ...fields } }
  }
  const concepts = conceptIndex(items ?? [])
  const selected = concepts.find(c => c.id === conceptID)
  const list = items?.filter(({ id, goal }) => selected
    ? selected.uses.some(use => use.goal === id)
    : scope === 'current' ? !['archived', 'trashed'].includes(goal.status) : goal.status === scope)
  return <Page>
    <PageHeader title="学习目标" description="把想学的内容拆成步骤，按自己的验收条件核对成果。" actions={!edit &&
      <button className="ui-btn ui-btn-primary" onClick={() => setEdit(createEdit())}><Plus size={15} />新建目标</button>} />
    {error && <Notice tone="error">{error} <button className="underline" onClick={() => { setError(''); onReload() }}>刷新列表</button></Notice>}
    {edit ? <>
      {edit.version && items?.find(i => i.id === edit.id)?.version !== edit.version && <Notice tone="warn">其他设备已更新目标。请先复制要保留的内容，取消后重新编辑。</Notice>}
      <GoalForm edit={edit} concepts={concepts} busy={busy} change={setEdit} submit={save} cancel={() => { setEdit(null); setError('') }} />
    </> : <>
      <div className="flex flex-wrap gap-2">
        {Object.entries({ current: '我的目标', archived: '已归档', trashed: '回收站' }).map(([id, title]) =>
          <button key={id} className={'ui-btn ui-btn-sm ' + (scope === id ? 'ui-btn-primary' : '')} onClick={() => { setScope(id); setConceptID('') }}>{title}</button>)}
      </div>
      {concepts.length > 0 && <div className="flex flex-wrap items-center gap-2">
        <label htmlFor="practice-concept" className="text-sm text-muted">按知识点查看</label>
        <select id="practice-concept" className="ui-select max-w-full" value={selected?.id || ''} onChange={e => setConceptID(e.target.value)}>
          <option value="">全部知识点</option>
          {concepts.map(c => <option key={c.id} value={c.id}>{c.name} · {new Set(c.uses.map(u => u.goal)).size} 个目标 · {c.uses[0].title}</option>)}
        </select>
      </div>}
      {selected && <Card title={selected.name} description="汇总当前与已归档目标中的引用，各目标分别验收。">
        {selected.uses.map((u, i) => <p className="break-words py-1 text-sm" key={i}>{u.title} · {u.step}{u.source && ' · ' + u.source}</p>)}
      </Card>}
      {scope === 'current' && !selected && <Card title="从模板开始" description="复制后可调整时间、学习顺序和验收条件。">
        <div className="flex flex-wrap gap-2">{(['go', 'english'] as const).map(k =>
          <button className="ui-btn" key={k} onClick={() => setEdit(createEdit(k))}><Target size={15} />{templates[k].title}</button>)}</div>
      </Card>}
      {!list && !error && <div className="ui-skeleton h-32 rounded-xl" />}
      {list?.length === 0 && <p className="py-6 text-center text-sm text-muted">{scope === 'current' ? '还没有目标。你也可以直接刷题、看源码或复习卡片。' : '这里暂时没有目标'}</p>}
      {list?.map(item => {
        const g = item.goal
        /** change 接收局部目标字段，返回保存任务。写入失败时展示错误，原投影不变。 */
        const change = (fields: Partial<Goal>) => save(revise(item, fields))
        return <Card key={item.id} title={g.title} description={[g.subject, labels[g.status], '每天 ' + g.minutes + ' 分钟', g.deadline && '截至 ' + g.deadline, ({ beginner: '刚入门', familiar: '了解基础', experienced: '有实践经验' } as Record<string,string>)[g.assessment] || '未评估'].filter(Boolean).join(' · ')}>
          <fieldset disabled={busy} className="min-w-0 space-y-3">
            <ol className="divide-y divide-hairline-soft">{g.nodes.map((n, i) => <li className="flex flex-wrap items-baseline gap-2 py-2 text-sm" key={n.id}>
              <span className="text-muted">{i + 1}.</span><span className="font-medium text-ink">{n.title}</span><span className="text-xs text-muted">{n.minutes} 分钟</span>
              {n.concept && <Tag>{n.concept}</Tag>}
              {!!n.requires.length && <span className="text-xs text-muted">前置 {n.requires.map(id => g.nodes.find(x => x.id === id)?.title).join('、')}</span>}
              {n.source && <div className="w-full break-words pl-5 text-xs text-muted">{n.source}</div>}
            </li>)}</ol>
            <div className="space-y-2 border-t border-hairline pt-3 text-sm"><h3 className="font-medium">验收条件</h3>
              {checks(g.criteria).map(c => <label key={c} className="flex gap-2"><input type="checkbox" disabled={g.status !== 'active'} checked={g.accepted.includes(c)} onChange={e => change({ accepted: e.target.checked ? [...g.accepted, c] : g.accepted.filter(x => x !== c) })} />{c}</label>)}
            </div>
            <div className="flex flex-wrap gap-2">
              {g.status === 'active' ? <>
                <button className="ui-btn" onClick={() => setEdit(revise(item, {}))}>编辑路线</button>
                <button className="ui-btn" onClick={() => change({ status: 'paused' })}>暂停</button>
                <button className="ui-btn" disabled={!checks(g.criteria).every(c => g.accepted.includes(c))} onClick={() => change({ status: 'completed' })}>完成目标</button>
              </> : <button className="ui-btn" onClick={() => change({ status: 'active' })}>{g.status === 'completed' ? '重新开启' : '恢复目标'}</button>}
              {!['archived', 'trashed'].includes(g.status) && <button className="ui-btn" onClick={() => change({ status: 'archived' })}>归档</button>}
              {g.status !== 'trashed' && <button className="ui-btn ui-btn-ghost" onClick={() => change({ status: 'trashed' })}>移入回收站</button>}
            </div>
            {item.history.length > 1 && <details className="text-xs text-muted">
              <summary className="cursor-pointer">修订历史 · {item.history.length} 版{item.conflicts.length > 0 && ' · 含并发分支'}</summary>
              {[...item.history].reverse().map(({ id, after }) => <div key={id} className="mt-2 flex flex-wrap items-center justify-between gap-2">
                <span>{item.conflicts.includes(id) && '并发分支 · '}{after.title} · {after.minutes} 分钟 · {labels[after.status]} · {after.nodes.map(n => n.title).join(' → ')}</span>
                <button className="ui-btn ui-btn-sm" onClick={() => setEdit(revise(item, after))}>查看并恢复</button>
              </div>)}
            </details>}
          </fieldset>
        </Card>
      })}
    </>}
  </Page>
}
