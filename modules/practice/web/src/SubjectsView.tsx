/** 学科模板工作区。目录刷新不替换正在编辑的草案，跨设备修订始终指向明确的父版本。 */
import { useEffect, useRef, useState } from 'react'
import { api, Card, Field, Notice, Page, PageHeader } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText, newID } from './shared'
import { kinds } from './ExerciseFields'
import { formats, starters, unit, type Edition, type Instance, type Plan, type Shelf } from './subjectPlans'
import { SubjectEditor, type Draft } from './SubjectEditor'

const path = '/api/practice/subjects'
const blank: Plan = { subject:'',title:'',steps:[unit()],minutes:30,criteria:'',review_days:3,rubric:['准确性','表达清晰'] }
type Screen = '我的学习'|'我的模板'|'学科示例'
type Execute = (body: object, done: (id: string) => void) => Promise<void>

/** SubjectsView 接收可选目标号与跨端刷新序号，返回当前工作区目录。锁定或退出后卸载草案和文件预览，过期响应不能再恢复旧账号内容。 */
export function SubjectsView({ rev, initial }: { rev: number; initial?: string }) {
  const [shelf, show] = useState<Shelf>()
  const [version, reload] = useState(0)
  const [error, warn] = useState('')
  const [locked, lock] = useState(false)
  useEffect(()=>{
    /** clear 无参数，撤下旧工作区并停止刷新，无返回值。 */
    function clear() { lock(true); show(undefined); warn('') }
    window.addEventListener(lockEvent,clear)
    window.addEventListener('dashbord:logout',clear)
    return ()=>{ window.removeEventListener(lockEvent,clear); window.removeEventListener('dashbord:logout',clear) }
  },[])
  useEffect(()=>{
    if (locked) return
    // 保存回执与实时刷新常在同一时刻触发。只接纳最后一次读取，不在 SQLite 取行期间反复中断前一次请求。
    // 退出、锁定和卸载同样撤销展示资格，旧响应不能重新挂载原工作区或清除新请求的错误。
    let current = true
    api<Shelf>(path,{cache:'no-store'}).then(value=>{
      if (current) { show(value); warn('') }
    }).catch(e=>{
      if (!current) return
      if ([401,403].includes(e?.status)) { show(undefined); lock(true) }
      else warn(errText(e,'模板读取失败'))
    })
    return ()=>{ current = false }
  },[rev,version,locked])
  return <Page>
    <PageHeader title="学科模板" description="用同一套题目和评价标准反复练习，每次开始都建立独立的目标和进度。"
      actions={<button className="ui-btn" onClick={()=>{ lock(false); reload(n=>n+1) }}>刷新模板</button>} />
    {error && <Notice tone="error">{error}</Notice>}
    {locked ? <Notice>工作区已锁定，请返回原账号刷新。</Notice> : shelf ? <Workspace initial={initial} key={shelf.scope} shelf={shelf} refresh={()=>reload(n=>n+1)} /> : !error && <Notice>正在读取模板…</Notice>}
  </Page>
}

/** Workspace 接收可选目标号、目录和刷新函数，返回模板、学习实例及导入预览。编辑、复制和学习都冻结当时的版本，不自动切换到后来出现的分支。 */
function Workspace({ shelf, refresh, initial }: { initial?: string; shelf: Shelf; refresh: () => void }) {
  const [screen, page] = useState<Screen>(initial || shelf.runs.length ? '我的学习' : shelf.editions.length ? '我的模板' : '学科示例')
  const [draft, edit] = useState<Draft>()
  const [selected, choose] = useState('')
  const [run, select] = useState(initial || '')
  const [query, search] = useState('')
  const [favorites, filter] = useState(false)
  const [archives, archive] = useState(false)
  const [busy, wait] = useState(false)
  const [error, warn] = useState('')
  const [notice, tell] = useState('')
  const request = useRef<AbortController | undefined>(undefined)
  const pending = useRef<{ key: string; id: string } | undefined>(undefined)
  useEffect(()=>()=>request.current?.abort(),[])
  const rows = [...(shelf.editions || [])].sort((a,b)=>b.at-a.at || b.seq-a.seq || a.id.localeCompare(b.id))
  const parents = new Set(rows.map(r=>r.parent))
  const heads = rows.filter(r=>!parents.has(r.id))
  const filtered = heads.filter(e=>!!e.archived===archives && (!favorites || e.favorite) && [e.plan.title,e.plan.subject,...(e.tags||[]),...e.plan.steps.map(s=>s.name)].join(' ').toLowerCase().includes(query.trim().toLowerCase()))
  // 写入成功后等待新快照。删除、跨账号或过期的深链接不能悄悄落到另一个目标上。
  const current = selected ? rows.find(e=>e.id===selected) : filtered[0]
  const opened = run ? shelf.runs.find(r=>r.id===run) : shelf.runs[0]
  /** perform 接收明确操作和成功回调，返回异步写任务。网络中断时复用原操作号，失败不丢草案且不自动重试。 */
  const perform: Execute = async (payload,done) => {
    if (request.current) return
    const key = JSON.stringify(payload)
    if (pending.current?.key!==key) pending.current={key,id:newID()}
    const controller = request.current = new AbortController()
    wait(true); warn(''); tell('')
    try {
      const res = await api<{id:string}>(path,{method:'POST',signal:controller.signal,headers:{'X-Practice-Scope':shelf.scope},body:JSON.stringify({...payload,id:pending.current.id})})
      if (controller.signal.aborted) return
      pending.current=undefined
      done(res.id); refresh()
    } catch (e) {
      if (controller.signal.aborted) return
      if ([401,403].includes((e as {status:number}).status)) window.dispatchEvent(new Event(lockEvent))
      else warn(errText(e,'操作未确认，请保留当前输入重试'))
    } finally { request.current=undefined; wait(false) }
  }
  /** change 接收待保存草案与可选归档状态，无返回值。收藏、归档与恢复同样保留旧版，其他设备的并发修订仍可访问。 */
  function change(d: Draft, archived=false) {
    void perform({action:'save',parent:d.parent?.id,plan:d.plan,tags:d.tags,favorite:d.favorite,archived},id=>{
      edit(undefined); choose(id); archive(archived); search(''); filter(false); page('我的模板')
      tell(archived ? '已归档，之前的学习实例仍可继续。' : '模板已保存，核对目标后即可开始学习。')
    })
  }
  /** begin 接收内置示例或选定版本，返回空。新副本仅复制正文，默认不继承收藏和归档。 */
  function begin(d: Draft) { warn(''); tell(''); edit(d) }
  return <div className="min-w-0 space-y-4 text-sm">
    {shelf.restricted && <Notice>考试中或训练记录未同步完整，暂时隐藏模板答案与编辑入口。可以从已有进度继续。</Notice>}
    {draft && !shelf.restricted ? <SubjectEditor draft={draft} busy={busy} cancel={()=>{edit(undefined); warn('')}} commit={change} /> :
    <fieldset disabled={busy} className="min-w-0 space-y-4">
      <div className="flex flex-wrap gap-2">
        {(['我的学习','我的模板','学科示例'] as const).map(s=><button key={s} className={'ui-btn '+(s===screen ? 'ui-btn-primary':'')} disabled={shelf.restricted && s!=='我的学习'} onClick={()=>{page(s); warn(''); tell('')}}>{s}</button>)}
        {!shelf.restricted && <button className="ui-btn" onClick={()=>begin({plan:blank})}>自建模板</button>}
      </div>
      {notice && <p role="status">{notice}</p>}
      {screen==='我的学习'||shelf.restricted ? opened ? <>
        <select className="ui-select w-full" aria-label="学习实例" value={opened.id} onChange={e=>select(e.target.value)}>
          {shelf.runs.map(r=><option key={r.id} value={r.id}>{r.title} · {r.id.slice(0,6)}</option>)}
        </select>
        <Track run={opened} source={rows.find(e=>e.id===opened.edition)} perform={perform} restricted={shelf.restricted} />
      </> : run ? <Notice>暂时找不到指定实例，请刷新或检查目标回收状态。<button className="ui-btn" onClick={()=>select('')}>查看现有实例</button></Notice> : <Notice>还没有学习实例，先从学科示例或自建模板开始。</Notice> :
      screen==='学科示例' ? <div className="grid min-w-0 gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {starters.map(p=><Card key={p.subject} title={p.subject} description={p.title}>
          <div className="space-y-3"><p className="text-muted">{p.steps.map(s=>s.name).join(' → ')}</p>
            <p>{p.steps.length} 个环节 · 共 {p.steps.reduce((sum,s)=>sum+s.minutes,0)} 分钟</p>
            <button className="ui-btn" onClick={()=>begin({plan:p})}>使用{p.subject}示例</button>
          </div>
        </Card>)}
      </div> : <>
        <div className="flex flex-wrap items-center gap-3">
          <input className="ui-input min-w-0 flex-1" placeholder="搜索标题、学科、标签或环节" aria-label="搜索模板" value={query} onChange={e=>{ search(e.target.value); choose('') }} />
          <label><input type="checkbox" checked={favorites} onChange={e=>{filter(e.target.checked);choose('')}} /> 仅收藏</label>
          <label><input type="checkbox" checked={archives} onChange={e=>{archive(e.target.checked);choose('')}} /> 已归档</label>
        </div>
        <ImportPlan scope={shelf.scope} begin={begin} />
        {filtered.length>0 && <select aria-label="选择模板" className="ui-select w-full" value={filtered.find(r=>r.id===current?.id)?.id || filtered.find(r=>r.root===current?.root)?.id || ''} onChange={e=>choose(e.target.value)}>
          {filtered.map(e=><option key={e.id} value={e.id}>{e.favorite?'★ ':''}{e.plan.title} · {e.plan.subject} · 第 {e.seq} 版 · {e.id.slice(0,6)}</option>)}</select>}
        {!current ? <Notice>没有匹配的模板。可以修改筛选条件，或从学科示例开始。</Notice> :
          <EditionPanel key={current.id} current={current} editions={rows.filter(r=>r.root===current.root)} parents={parents} choose={choose} begin={begin} change={change} perform={perform}
            learned={id=>{ page('我的学习'); select(id); tell('已创建独立学习目标。可按顺序开始第一项训练。') }} />}
      </>}
    </fieldset>}
    {busy && <p role="status">正在确认操作…</p>}
    {error && <Notice tone="error">{error}</Notice>}
  </div>
}

/** EditionPanel 接收选中版本、同源历史与操作回调，返回路线预览、版本管理与独立学习确认。实例标题和预算不改变模板。 */
function EditionPanel({current:e,editions,parents,choose,begin,change,perform,learned}:{
  current: Edition; editions: Edition[]; parents: Set<string|undefined>; choose: (id:string)=>void; begin: (d:Draft)=>void
  change:(d:Draft,archived?:boolean)=>void; perform: Execute; learned:(id:string)=>void
}) {
  const p=e.plan
  const [title, rename]=useState(p.title)
  const [minutes, adjust]=useState(p.minutes)
  const draft={plan:p,parent:e,tags:e.tags,favorite:e.favorite}
  return <Card title={p.title} description={p.subject+' · 第 '+e.seq+' 版 · '+(e.tags?.join(' · ') || '无标签')}>
    <div className="min-w-0 space-y-3 break-words">
      {editions.filter(r=>!parents.has(r.id)).length>1 && <Notice>这份模板保留了多个分支。可以核对各版，复制或继续修订任意一版。</Notice>}
      <select aria-label="模板历史" className="ui-select max-w-full" value={e.id} onChange={event=>choose(event.target.value)}>
        {editions.map(r=><option key={r.id} value={r.id}>{parents.has(r.id)?'历史':'分支'} · 第 {r.seq} 版 · {r.id.slice(0,6)} · {new Date(r.at*1000).toLocaleString()} {r.archived?'已归档':''}</option>)}
      </select>
      <p className="whitespace-pre-wrap">{p.criteria}</p>
      <p>分项自评 · {p.rubric.join('、')} · 提交 {p.review_days} 天后复习</p>
      <ol className="space-y-2">{p.steps.map((s,i)=><li key={i}>{i+1}. {s.name} · {formats[s.mode]} · {kinds[s.exercise.kind]} · {s.minutes} 分钟<p className="text-muted">{s.evidence}</p></li>)}</ol>
      <div className="flex flex-wrap gap-2">
        {!e.archived && <><button className="ui-btn" onClick={()=>begin(draft)}>修订此版</button>
          <button className="ui-btn" onClick={()=>change({...draft,favorite:!e.favorite})}>{e.favorite?'取消收藏':'收藏'}</button></>}
        <button className="ui-btn" onClick={()=>begin({plan:{...p,title:p.title.slice(0,85)+' · 副本'}})}>复制模板</button>
        <button className="ui-btn" onClick={()=>change(draft,!e.archived)}>{e.archived?'恢复模板':'归档模板'}</button>
      </div>
      {!e.archived && <div className="grid gap-3 border-t border-hairline pt-3 sm:grid-cols-2">
        <Field label="新目标名称"><input aria-label="新目标名称" className="ui-input w-full" maxLength={120} value={title} onChange={event=>rename(event.target.value)} /></Field>
        <Field label="每日分钟"><input className="ui-input w-full" type="number" min={1} max={1440} value={minutes||''} onChange={event=>adjust(Number(event.target.value))} /></Field>
        <p>共 {p.steps.reduce((sum,s)=>sum+s.minutes,0)} 分钟，每次确认都会新建目标、步骤与知识点。历史作答不带入。</p>
        <button className="ui-btn ui-btn-primary" disabled={!title.trim()||!minutes} onClick={()=>perform({action:'learn',edition:e.id,title:title.trim(),minutes},learned)}>确认开始独立学习</button>
      </div>}
      <ExportPlan plan={p} />
    </div>
  </Card>
}

/** Track 接收学习实例、来源版本、写操作和考试限制，返回按原版固定的环节列表。仅新开训练受前置限制，历史和进行中的会话仍能回看。 */
function Track({run,source,perform,restricted}:{run:Instance;source?:Edition;perform:Execute;restricted:boolean}) {
  return <Card title={run.title} description={source ? source.plan.subject+' · 固定第 '+source.seq+' 版 · 已作答 '+(run.steps?.filter(s=>s.count>0).length||0)+' / '+source.plan.steps.length : '独立学习目标'}>
    <div className="min-w-0 space-y-3">
      <a href={'#practice/goals:'+run.id} className="ui-btn">查看目标和路线</a>
      {!run.steps && <Notice>原模板暂不可用，请核对同步状态。已有目标和训练记录保留。</Notice>}
      {run.steps?.map((step,i)=>{
        const unit=source?.plan.steps[i]
        const due=step.due && step.due*1000<=Date.now()
        return <section key={i} className="space-y-2 break-words border-t border-hairline pt-3">
          <strong>{i+1} · {step.name}</strong>
          {unit && <p>{formats[unit.mode]} · {kinds[unit.exercise.kind]} · {unit.minutes} 分钟 · {unit.evidence}</p>}
          {step.count>0 && <p>已作答 {step.count} 次 · {due?'已到复习时间':'下次复习 '+new Date(step.due!*1000).toLocaleDateString()}</p>}
          {source && step.marks && <p>上次自评 · {source.plan.rubric.map((d,n)=>d+' '+step.marks![n]+'/4').join(' · ')}</p>}
          {step.reason && <p className="text-muted">{step.reason}</p>}
          <div className="flex flex-wrap gap-2">
            {step.open?.map(id=><a key={id} className="ui-btn ui-btn-primary" href={'#practice/paper:'+id}>继续训练 · {id.slice(0,6)}</a>)}
            {!restricted && !step.open?.length && !step.reason && <button className="ui-btn ui-btn-primary" onClick={()=>perform({action:'practice',edition:run.edition,goal:run.id,index:i},id=>{window.location.hash='practice/paper:'+id})}>{step.count ? due?'开始复习':'再次练习':'开始训练'} · {step.name}</button>}
            {step.last && <a className="ui-btn" href={'#practice/feedback:'+step.last}>回看上次作答</a>}
          </div>
        </section>
      })}
    </div>
  </Card>
}

/** ExportPlan 接收模板正文，返回含答案的逐字预览。仅本人确认后在浏览器下载，不发送给外部服务，不导出版本链与个人标记。 */
function ExportPlan({plan}:{plan:Plan}) {
  const [allowed, consent]=useState(false)
  // 使用紧凑 JSON，避免缩进使接近上传上限的合法模板无法重新导入。
  const content=JSON.stringify({format:'practice-subject-v1',plan})
  /** download 无参数，本机下载 JSON 后释放临时地址，无业务返回。按钮只在授权有效时可用。 */
  function download() {
    if (!allowed) return
    const link=document.createElement('a')
    const url=URL.createObjectURL(new Blob([content],{type:'application/json'}))
    link.href=url; link.download='practice-subject.json'; link.click()
    window.setTimeout(()=>URL.revokeObjectURL(url),1000)
    consent(false)
  }
  return <details className="space-y-2">
    <summary className="cursor-pointer">导出模板 · 先检查内容</summary>
    <p>只导出所选版本的配置、题目及答案。请检查自由文本中的姓名、链接与私人材料。个人作答、标签、版本和目标标识不导出。</p>
    <pre aria-label="模板导出预览" className="max-h-64 overflow-auto whitespace-pre-wrap break-all text-xs">{content}</pre>
    <label className="flex gap-2"><input type="checkbox" checked={allowed} onChange={e=>consent(e.target.checked)} />我已核对正文与答案，有权导出这些内容</label>
    <button className="ui-btn" disabled={!allowed} onClick={download}>下载模板 JSON</button>
  </details>
}

/** ImportPlan 接收工作区和草案回调，返回显式预检入口。只将选中文件作为普通文本交给工作台校验，禁止加载其中的脚本或链接。 */
function ImportPlan({scope,begin}:{scope:string;begin:(draft:Draft)=>void}) {
  const [file,pick]=useState<File>()
  const [busy,wait]=useState(false)
  const [error,warn]=useState('')
  const ctl=useRef<AbortController | undefined>(undefined)
  useEffect(()=>()=>ctl.current?.abort(),[])
  /** preview 无参数，返回异步检查任务。文件过大或版本未知时保留提示，成功也只打开可撤销的编辑草案。 */
  async function preview() {
    if (!file || ctl.current) return
    const request=ctl.current=new AbortController()
    wait(true); warn('')
    try {
      if (file.size>512*1024) throw new Error('模板文件不能超过 512 KiB')
      const body=new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
      const plan=await api<Plan>(path+'?preview=1',{method:'POST',headers:{'X-Practice-Scope':scope},body,signal:request.signal})
      if (!request.signal.aborted) begin({plan})
    } catch(e) { if (!request.signal.aborted) warn(errText(e,'无法预检，请检查文件编码和模板格式。')) }
    finally { ctl.current=undefined; wait(false) }
  }
  return <details className="space-y-2">
    <summary className="cursor-pointer">导入学科模板</summary>
    <p>预检将所选 JSON 送到当前工作台核对，不保存或执行文件。逐项核对后可以保存为新模板。</p>
    <input aria-label="模板文件" type="file" className="max-w-full" accept=".json,application/json" disabled={busy} onChange={e=>{pick(e.target.files?.[0]);warn('')}} />
    <button className="ui-btn" disabled={!file||busy} onClick={preview}>预检并打开草案</button>
    {error && <Notice tone="error">{error}</Notice>}
  </details>
}
