/** 私有学习内容库按来源版本保存回忆进度。视图只使用学习自有接口，查询、草稿与一次性授权不写本机持久存储。 */
import { editionPlan, type DraftGoal } from './reusePlan'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText, newID } from './shared'
import { LibraryEditor, LibraryExport, LibraryIntake } from './LibraryEditor'
import { grades, libraryKinds, newest, privacy, type Draft, type Edition, type Perform, type Preview, type Recall, type Shelf, type Start } from './library'

const path='/api/practice/library'

/** LibraryView 接收学习刷新序号，返回当前账号的独立内容库。锁定、权限失效或考试开始时撤下整个工作区，不让旧响应重新显示内容。 */
export function LibraryView({rev,draftGoal}:{rev:number;draftGoal:DraftGoal}){
  const [shelf,show]=useState<Shelf>()
  const [error,warn]=useState('')
  const [locked,lock]=useState(false)
  const [version,reload]=useState(0)
  const reading=useRef(0)
  const acknowledged=useRef<{scope:string;id:string}|undefined>(undefined)
  /** accept 接收已提交操作的工作区和可选回执，无返回值。先作废旧查询再切换到新版本，防止旧快照移除刚确认的场次。 */
  function accept(scope:string,record?:Shelf['records'][number]){
    reading.current++
    acknowledged.current=record ? {scope,id:record.id} : undefined
    show(current=>{
      if(!record||current?.scope!==scope||current.records.some(row=>row.id===record.id))return current
      return {...current,records:[...current.records,record]}
    })
    // 兼容只返回操作号的旧服务，同时载入其他设备合入的版本和授权变化。
    reload(n=>n+1)
  }
  useEffect(()=>{
    /** clear 无参数，丢弃工作区及其未提交草案，无返回值。 */
    function clear(){reading.current++;acknowledged.current=undefined;show(undefined);lock(true);warn('')}
    window.addEventListener(lockEvent,clear)
    window.addEventListener('dashbord:logout',clear)
    return ()=>{window.removeEventListener(lockEvent,clear);window.removeEventListener('dashbord:logout',clear)}
  },[])
  useEffect(()=>{
    if(locked)return
    // 与模板目录一致，只撤销旧响应的展示资格。保存回执与实时通知常连续到达，不能在只读事务取行时反复断开连接。
    const ticket=++reading.current
    /** load 无参数，异步读取当前账号的目录。仅在首次快照缺少刚确认的版本时重读一次，权限或读取异常交由页面处理。 */
    async function load(){
      let data=await api<Shelf>(path,{cache:'no-store'})
      if(ticket!==reading.current)return
      const ack=acknowledged.current
      if(ack && data.scope===ack.scope && !data.records.some(r=>r.id===ack.id)){
        // 旧快照不得盖过刚落库的收藏或学习进度。第二次仍缺失时以服务端为准，避免把恢复点之外的内容补回。
        data=await api<Shelf>(path,{cache:'no-store'})
        if(ticket!==reading.current)return
      }
      acknowledged.current=undefined
      show(data);warn('')
    }
    void load().catch(e=>{
      if(ticket!==reading.current)return
      if([401,403,409].includes(e?.status)){acknowledged.current=undefined;show(undefined)}
      if([401,403].includes(e?.status))lock(true)
      warn(errText(e,'暂时无法载入内容库'))
    })
    return ()=>{reading.current++}
  },[rev,version,locked])
  return <Page>
    <PageHeader title="学习内容库" description="收藏可反复使用的学习材料。每次重新学习都有独立进度，旧版本和复述随时可回看。"
      actions={<button className="ui-btn" onClick={()=>{lock(false);reload(n=>n+1)}}>刷新内容库</button>}/>
    {error&&<Notice tone="error">{error}</Notice>}
    {locked?<Notice>工作区已锁定，请回到原账号刷新。</Notice>:shelf?<Library draftGoal={draftGoal} key={shelf.scope} shelf={shelf} refresh={accept}/>:!error&&<Notice>正在读取内容库…</Notice>}
  </Page>
}

/** Library 接收工作区和刷新回调，返回检索、版本编辑与开练入口。写操作互斥，重试同一请求时沿用原操作号。 */
function Library({shelf,refresh,draftGoal}:{shelf:Shelf;draftGoal:DraftGoal;refresh:(scope:string,record?:Shelf['records'][number])=>void}){
  const [draft,edit]=useState<Draft>()
  const [selected,choose]=useState('')
  const [run,resume]=useState('')
  const [kind,category]=useState('')
  const [filter,group]=useState('active')
  const [query,search]=useState('')
  const [adding,add]=useState(false)
  const [error,warn]=useState('')
  const [busy,wait]=useState(false)
  const request=useRef<AbortController|undefined>(undefined)
  const pending=useRef<{key:string;id:string}|undefined>(undefined)
  const alive=useRef(true)
  useEffect(()=>{
    alive.current=true
    return ()=>{alive.current=false;request.current?.abort()}
  },[])
  /** send 接收操作名称、请求与成功回调，返回异步任务。上传中禁止切换草案，离开页面后取消请求并忽略迟到的文件读取结果。 */
  async function send<T>(op:string,body:object|string,done:(value:T)=>void){
    if(request.current||!alive.current)return
    const ctl=request.current=new AbortController()
    wait(true);warn('')
    try{
      const result=await api<T>(path+(op?'?op='+op:''),{method:'POST',headers:{'X-Practice-Scope':shelf.scope},signal:ctl.signal,body:typeof body==='string'?body:JSON.stringify(body)})
      if(!ctl.signal.aborted)done(result)
    }catch(e){
      if(ctl.signal.aborted)return
      if([401,403].includes((e as {status:number}).status))window.dispatchEvent(new Event(lockEvent))
      else warn(errText(e,'操作尚未确认，请核对后重试'))
    }finally{request.current=undefined;wait(false)}
  }
  /** perform 接收已确认命令和返回编号的回调，返回写入任务。权限与操作一起核对，避免旧页在授权变化后继续保存。 */
  const perform:Perform=async(command,done)=>{
    if(request.current)return
    const key=JSON.stringify(command)
    if(pending.current?.key!==key)pending.current={key,id:newID()}
    await send<{id:string;record?:Shelf['records'][number]}>('',{...command,id:pending.current.id,sync:shelf.sync,backup:shelf.backup},result=>{
      pending.current=undefined;refresh(shelf.scope,result.record);done(result.id)
    })
  }
  /** save 接收草案与可选归档状态，无返回值。修订、恢复及收藏生成新版本，确认后选中准确的操作编号。 */
  function save(d:Draft,archived=false){
    void perform({...d,action:'save',archived},id=>{
      edit(undefined);choose(id);resume('');category('');group(archived?'archive':'active');search('');add(false)
    })
  }
  const editions=shelf.records.filter((e):e is Edition=>e.action==='save').sort((a,b)=>b.at-a.at||b.seq-a.seq||newest(a,b))
  const starts=shelf.records.filter((e):e is Start=>e.action==='start').sort(newest)
  const answers=shelf.records.filter((e):e is Recall=>e.action==='recall').sort(newest)
  // 乱序同步时子记录可先到。只显示待补记录的数量，不能将未知父项挂到同名版本或最新学习场次。
  const arrived=new Set(shelf.records.map(row=>row.id))
  const waiting=shelf.records.filter(row=>row.parent&&!arrived.has(row.parent))
  const parents=new Set(editions.map(e=>e.parent))
  const heads=editions.filter(e=>!parents.has(e.id))
  const terms=query.toLowerCase().trim().split(/\s+/)
  const matches=heads.filter(e=>{
    if(!!e.archived!==(filter==='archive')||filter==='star'&&!e.favorite||kind&&kind!==e.kind)return false
    if(!query.trim())return true
    const text=[e.content.title,e.content.summary,libraryKinds[e.kind],...(e.tags||[]),...e.content.units.flatMap(u=>[u.prompt,u.reference])].join(' ').toLowerCase()
    return terms.every(t=>text.includes(t))
  })
  const current=selected?editions.find(e=>e.id===selected):matches[0]
  const active=starts.find(s=>s.id===run)
  const origin=active&&editions.find(e=>e.id===active.parent)
  const intake=adding||!editions.length
  return <fieldset disabled={busy} className="min-w-0 space-y-4 text-sm">
    {error&&<Notice tone="error">{error}</Notice>}
    {!!waiting.length&&<Notice tone="warn">有 {waiting.length} 条内容修订、学习场次或复述尚缺上游记录。已到达的内容仍保留，请核对同步和备份范围后刷新。</Notice>}
    {draft?<LibraryEditor draft={draft} shelf={shelf} cancel={()=>{edit(undefined);warn('')}} save={save}/>:
    run?active&&origin?<Study key={active.id} start={active} origin={origin} answers={answers.filter(a=>a.parent===active.id)}
      shelf={shelf} perform={perform} exit={()=>{resume('');warn('')}}/>:
      <Notice>等待学习记录和来源版本同步。<button className="ui-btn" onClick={()=>resume('')}>返回内容库</button></Notice>:
    <>
      <div className="flex flex-wrap gap-2">
        <input type="search" aria-label="检索内容" className="ui-input min-w-0 flex-1" placeholder="标题、标签、正文或问题" value={query} onChange={e=>{search(e.target.value);choose('')}}/>
        <select className="ui-select" aria-label="筛选内容类别" value={kind} onChange={e=>{category(e.target.value);choose('')}}>
          <option value="">全部类型</option>{Object.entries(libraryKinds).map(([k,v])=><option key={k} value={k}>{v}</option>)}
        </select>
        <select aria-label="内容状态" className="ui-select" value={filter} onChange={e=>{group(e.target.value);choose('')}}>
          <option value="active">在库</option><option value="star">仅收藏</option><option value="archive">已归档</option>
        </select>
        {!!editions.length&&<button className="ui-btn ui-btn-primary" onClick={()=>{add(!adding);warn('')}}>{adding?'收起新建':'添加内容'}</button>}
      </div>
      {intake&&<Card title="添加内容" description="可自行整理，也可选取已有记录生成待核对的独立文本。"><LibraryIntake preview={send} begin={edit}/></Card>}
      {editions.length>0&&<div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(14rem,1fr)_minmax(0,2fr)]">
        <div className="min-w-0 space-y-2">
          <p className="text-xs text-muted">{matches.length} 条匹配内容 · 每个并发分支单独列出</p>
          <div className="max-h-64 space-y-2 overflow-auto lg:max-h-[65vh]">
            {matches.map(e=><button key={e.id} className={'block w-full rounded-lg border p-3 text-left '+(e.id===current?.id?'border-current':'border-hairline')} onClick={()=>{choose(e.id);warn('')}}>
              <span className="block break-all font-medium">{e.favorite?'★ ':''}{e.content.title}</span>
              <span className="text-xs text-muted">{libraryKinds[e.kind]} · 第 {e.seq} 版 · {e.content.units.length} 个单元</span>
              {!!e.tags?.length&&<span className="block break-all text-xs">{e.tags.join(' · ')}</span>}
            </button>)}
          </div>
        </div>
        {current?<Detail draftGoal={draftGoal} key={current.id} e={current} versions={editions.filter(e=>e.root===current.root)} starts={starts} answers={answers}
          choose={choose} preview={send} edit={edit} save={save} resume={resume} perform={perform} shelf={shelf}/>:
          <Notice>{selected?'目标版本尚未到达，请刷新。':'没有匹配内容，请修改筛选条件。'}</Notice>}
      </div>}
    </>}
    {busy&&<p role="status">正在核对…</p>}
  </fieldset>
}

/** Detail 接收固定版本、家族历史、已有学习场次和操作回调，返回正文预览与版本操作。旧场次始终按实际来源展示，避免混淆修订前后的成绩。 */
function Detail({draftGoal,e,versions,starts,answers,choose,preview,edit,save,resume,perform,shelf}:{
  draftGoal:DraftGoal;e:Edition;versions:Edition[];starts:Start[];answers:Recall[];choose:(id:string)=>void;preview:Preview;edit:(draft:Draft)=>void
  save:(d:Draft,archived?:boolean)=>void;resume:(id:string)=>void;perform:Perform;shelf:Shelf
}){
  const c=e.content
  const draft={content:c,parent:e.id,tags:e.tags,favorite:e.favorite}
  const ids=new Set(versions.map(v=>v.id))
  const sessions=starts.filter(s=>ids.has(s.parent))
  return <Card title={c.title} description={libraryKinds[e.kind]+' · 第 '+e.seq+' 版 · '+c.units.length+' 个单元'}>
    <div className="min-w-0 space-y-3">
      <select aria-label="内容版本" className="ui-select w-full" value={e.id} onChange={event=>choose(event.target.value)}>
        {versions.map(v=><option value={v.id} key={v.id}>第 {v.seq} 版 · {v.id.slice(0,6)} · {new Date(v.at*1000).toLocaleString()} {v.archived?'已归档':''}</option>)}
      </select>
      {c.summary&&<p className="whitespace-pre-wrap break-all">{c.summary}</p>}
      <div className="flex flex-wrap gap-2">
        {!e.archived&&<><button className="ui-btn ui-btn-primary" onClick={()=>perform({action:'start',parent:e.id},resume)}>开始独立学习</button>
          <button className="ui-btn" onClick={()=>edit(draft)}>修订内容</button>
          <button className="ui-btn" onClick={()=>save({...draft,favorite:!e.favorite})}>{e.favorite?'取消收藏':'收藏'}</button></>}
        {!e.archived && e.kind !== 'interview' && e.kind !== 'design' &&
          <button className="ui-btn" onClick={()=>draftGoal(editionPlan(e))}>用标题与单元问题起草目标</button>}
        <button className="ui-btn" onClick={()=>edit({content:{...c,title:c.title.slice(0,110)+' · 副本'}})}>复制内容</button>
        <button className="ui-btn" onClick={()=>save(draft,!e.archived)}>{e.archived?'恢复内容':'归档内容'}</button>
      </div>
      <p className="text-xs text-muted">{privacy(e.kind,shelf)}</p>
      {!!sessions.length&&<div className="space-y-2"><h3 className="font-medium">历次学习</h3>
        {sessions.map(s=>{
          const count=new Set(answers.filter(a=>a.parent===s.id).map(a=>a.position||0)).size
          return <div key={s.id} className="flex flex-wrap items-center gap-2">
            <button className="ui-btn" onClick={()=>resume(s.id)}>{count===s.size?'回看作答':'继续学习'}</button>
            <span>第 {versions.find(v=>v.id===s.parent)?.seq} 版 · 已复述 {count} / {s.size} · {new Date(s.at*1000).toLocaleString()} · {s.id.slice(0,6)}</span>
          </div>
        })}
      </div>}
      <details className="space-y-2">
        <summary className="cursor-pointer">查看问题与参考内容</summary>
        {c.units.map((u,i)=><div key={i} className="space-y-1 whitespace-pre-wrap break-all border-t border-hairline py-2">
          <strong>{i+1} · {u.prompt}</strong><p>{u.reference}</p>
        </div>)}
      </details>
      <LibraryExport version={e.id} content={c} preview={preview}/>
    </div>
  </Card>
}

/** Study 接收场次、固定版本、已合入的所有复述及提交回调。返回先复述再对照的自评页，同一单元跨端多次作答均保留。 */
function Study({start,origin,answers,shelf,perform,exit}:{start:Start;origin:Edition;answers:Recall[];shelf:Shelf;perform:Perform;exit:()=>void}){
  const units=origin.content.units
  const completed=new Set(answers.map(a=>a.position||0))
  const [position,move]=useState(()=>Math.max(0,units.findIndex((_,i)=>!completed.has(i))))
  const [answer,write]=useState('')
  const [shown,reveal]=useState(false)
  const [grade,rate]=useState(0)
  const [sent,receipt]=useState('')
  const unit=units[position]
  const history=answers.filter(a=>(a.position||0)===position)
  /** reset 接收目标下标，清空临时输入，不返回值。仅在本人切换单元或确认成功时调用，跨端刷新不会替换正在书写的复述。 */
  function reset(i:number){move(i);write('');rate(0);reveal(false);receipt('')}
  /** next 接收已保存的操作号，无返回值。按未完成序号继续，全部完成时保留本页供回看。 */
  function next(id:string){
    const target=units.findIndex((_,i)=>i!==position&&!completed.has(i))
    reset(target<0?position:target);receipt(id)
  }
  return <Card title={origin.content.title} description={'第 '+origin.seq+' 版 · 已复述 '+completed.size+' / '+units.length}>
    <div className="min-w-0 space-y-3">
      <button className="ui-btn" onClick={()=>{if(!answer||window.confirm('本次复述尚未提交，确定放弃并返回？'))exit()}}>返回内容库</button>
      {sent&&<p role="status">{completed.size===units.length?'本次独立学习已完成，所有复述均已保留。':'复述已保存。'}</p>}
      <select aria-label="学习单元" className="ui-select w-full" value={position} onChange={e=>{
        if(!answer||window.confirm('切换单元将放弃本次未提交的复述，继续吗？'))reset(Number(e.target.value))
      }}>
        {units.map((u,i)=><option value={i} key={i}>{completed.has(i)?'已答':'待答'} · {i+1} · {u.prompt.slice(0,40)}</option>)}
      </select>
      <h3 className="whitespace-pre-wrap break-all font-medium">{unit.prompt}</h3>
      <textarea className="ui-textarea w-full" aria-label="我的复述" rows={6} disabled={shown} value={answer} placeholder="先独立回忆，再对照参考内容" onChange={e=>write(e.target.value)}/>
      {!shown?<button className="ui-btn" disabled={!answer.trim()} onClick={()=>reveal(true)}>对照参考内容</button>:<>
        <p className="whitespace-pre-wrap break-all border-l-2 border-hairline pl-3">{unit.reference}</p>
        <div className="flex flex-wrap gap-2">{grades.slice(1).map((g,i)=><button className={'ui-btn '+(grade===i+1?'ui-btn-primary':'')} key={g} onClick={()=>rate(i+1)}>{g}</button>)}</div>
        <p className="text-xs text-muted">自评只用于本次复盘，不计入掌握度。{privacy(origin.kind,shelf)}</p>
        <button className="ui-btn ui-btn-primary" disabled={!grade} onClick={()=>perform({action:'recall',parent:start.id,position,answer,grade},next)}>保存复述</button>
        <button className="ui-btn" onClick={()=>{reveal(false);rate(0)}}>继续修改</button>
      </>}
      {!!history.length&&<details className="space-y-2"><summary className="cursor-pointer">本单元历史复述 · {history.length} 次</summary>
        {history.map(a=><div key={a.id}><strong>{grades[a.grade]} · {new Date(a.at*1000).toLocaleString()}</strong>
          <p className="whitespace-pre-wrap break-all">{a.answer}</p></div>)}
      </details>}
    </div>
  </Card>
}
