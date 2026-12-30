/** 成长档案只保留当前工作区的临时查询与预览。图表、个人纪录、首末对比都来自服务端核对后的学习记录。 */
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText } from './shared'

const path='/api/practice/growth'
const kinds:Record<string,string>={attempt:'算法作答',submission:'训练题',card_review:'卡片复习',session:'专注',lab:'项目版本',research:'研究记录',library:'内容库复述',language:'英语练习'}
type Filter={from:string;to:string;goal?:string;concept?:string;kind?:string}
type Row={key:string;group?:string;date:string;title:string;detail:string;kind:string;verified?:boolean;resolved?:boolean}
type Totals={days:number;count:number;seconds:number;verified:number;resolved:number;projects:number;months:Record<string,number>;kind:Record<string,number>}
type Archive={scope:string;today:string;zone:string;filter:Filter;offset:number;rows:Row[];totals:Totals;goals:Record<string,string>;concepts:Record<string,string>;groups:Record<string,number>;rhythm?:{current:number;best:number;week:number;target:number;resting:boolean};topics?:string[];achievements?:Totals}
type Side={row:Row;text:string}
type Pair={first:Side;latest:Side}
type Mode='archive'|'attempts'
// 确认范围只保存当前查询中的比较摘要，不在浏览器持久化作答或项目文件。
type ComparisonImpact={kind:string;title:string;before:number;after:number;first?:string;latest?:string;first_changed?:boolean;latest_changed?:boolean}
type Preview={comparisons?:ComparisonImpact[];key?:string;token:string;before:Totals;after:Totals;from:string;to:string;mode:Mode}

/**
 * ComparisonChanges 接收完整档案的可选比较变化 rows，返回可展开的移除影响清单。
 * 旧版服务端未返回字段或移除不影响首末端点时省略清单，不尝试根据当前页推断完整历史。
 */
function ComparisonChanges({rows}:{rows?:ComparisonImpact[]}) {
  if (!rows?.length) return null
  const lost = rows.filter(row => row.after < 2).length
  return <details className="rounded-lg border border-hairline p-3">
    <summary className="cursor-pointer">全部历史的首末对比 · {lost} 组将无法对比，{rows.length-lost} 组将更换记录</summary>
    <ul className="mt-2 max-h-60 space-y-2 overflow-auto">
      {rows.map((row,index) => <li key={index} className="break-words">
        <strong>{kinds[row.kind] || row.kind} · {row.title}</strong> · {row.before} → {row.after} 条
        <p className="text-muted">{row.after < 2 ? (row.after ? '仅剩一条，无法对比。' : '此组在档案中不再有记录。') :
          [row.first_changed && '首次改为 '+row.first, row.latest_changed && '最近一次改为 '+row.latest].filter(Boolean).join('，')}</p>
      </li>)}
    </ul>
  </details>
}

/** Comparison 接收两次原始成果和关闭回调，返回并排文本。按公共前后缀标出变化区间，大文件也不构建平方级差异矩阵。 */
function Comparison({pair,close}:{pair:Pair;close:()=>void}){
  const sides=[pair.first,pair.latest]
  const lines=sides.map(s=>s.text.replaceAll('\r\n','\n').split('\n'))
  const n=Math.min(lines[0].length,lines[1].length)
  let start=0,end=0
  while(start<n&&lines[0][start]===lines[1][start])start++
  while(end<n-start&&lines[0].at(-1-end)===lines[1].at(-1-end))end++
  return <Card title={'首末对比 · '+pair.latest.row.title} description={pair.first.text===pair.latest.text?'两次内容一致。':'标色部分为首处变化至末处变化之间的内容。'}>
    <div className="grid min-w-0 gap-3 lg:grid-cols-2">
      {sides.map(({row},i)=>{
        const take=lines[i].length-end
        return <section className="min-w-0" key={row.key}>
          <div className="mb-2 font-medium">{i?'最近一次':'首次'} · {row.date} · {row.detail}</div>
          <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-all rounded-lg border p-3 text-xs leading-5">
            {start>0&&lines[i].slice(0,start).join('\n')+'\n'}
            {take>start&&<mark className={i?'bg-emerald-500/20 text-inherit':'bg-amber-500/20 text-inherit'}>{lines[i].slice(start,take).join('\n')+'\n'}</mark>}
            {lines[i].slice(take).join('\n')}{!sides[i].text&&'没有保存正文'}
          </pre>
        </section>
      })}
    </div>
    <button className="ui-btn mt-3" onClick={close}>关闭对比</button>
  </Card>
}

/** GrowthSummary 接收当前档案，返回年度或区间汇总。按月展示真实活动量，未学习的月份保持为零，超长区间只展示活跃月。 */
function GrowthSummary({data}:{data:Archive}){
  const {totals:t,filter:f,achievements:a,rhythm:r}=data
  const year=f.from.slice(0,4)
  const annual=f.from===year+'-01-01'&&f.to===year+'-12-31'
  const months=annual?Array.from({length:12},(_,i)=>year+'-'+String(i+1).padStart(2,'0')):Object.keys(t.months).sort()
  const max=Math.max(1,...Object.values(t.months))
  const metrics=[['学习天数',t.days],['活动次数',t.count],['专注分钟',Math.floor(t.seconds/60)],['验证通过',t.verified],['已解决薄弱点',t.resolved],['参与项目',t.projects]]
  const [error,warn]=useState('')
  /** download 无参数，下载当前统计范围内的汇总，无返回值。文件不含标题、作答、用户标识或代码，浏览器拒绝时在原位置提示。 */
  function download(){
    const lines=[(annual?year+' 年度总结':'学习区间总结'),f.from+' 至 '+f.to+' · '+data.zone,
      [f.goal?'已筛选目标':'全部目标',f.concept?'已筛选知识点':'全部知识点',kinds[f.kind||'']||'全部活动'].join(' · '),'',
      ...metrics.map(([name,value])=>name+' '+value),'','每月活动次数',...months.map(m=>m+'   '+(t.months[m]||0)),
      '','各类活动次数',...Object.entries(t.kind).map(([k,n])=>kinds[k]+' '+n)]
    try{
      const url=URL.createObjectURL(new Blob([lines.join('\n')],{type:'text/plain;charset=utf-8'}))
      const link=document.createElement('a')
      link.download='学习总结-'+f.from+'-'+f.to+'.txt'
      link.href=url
      try{link.click();warn('')}finally{window.setTimeout(()=>URL.revokeObjectURL(url),1000)}
    }catch{warn('浏览器未能保存总结，请检查下载权限。')}
  }
  return <>
    <Card title={annual?year+' 年度总结':'区间总结'} description={'按 '+data.zone+' 统计，专注按开始日归档，重叠时段只计算一次。'}>
      <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 xl:grid-cols-6">
        {metrics.map(([label,value])=><div key={label}><div className="text-xs opacity-70">{label}</div><strong className="text-2xl tabular-nums">{value}</strong></div>)}
      </div>
      {t.count>0&&<div className="mt-4 flex gap-2 overflow-x-auto pb-1" aria-label="每月活动次数">
        {months.map(m=><div key={m} className="flex min-w-10 flex-1 flex-col items-center justify-end gap-1 text-xs tabular-nums">
          <span>{t.months[m]||0}</span>
          <div className="w-3/5 max-w-12 rounded-t bg-teal-600 dark:bg-teal-400" style={{height:(t.months[m]?Math.max(3,70*t.months[m]/max):0)+'px'}}/>
          <span className="whitespace-nowrap opacity-70">{annual?Number(m.slice(-2))+'月':m}</span>
        </div>)}
      </div>}
      <div className="mt-3 flex flex-wrap gap-3 text-xs">{Object.entries(t.kind).map(([kind,n])=><span key={kind}>{kinds[kind]} {n}</span>)}</div>
      <button className="ui-btn mt-3" onClick={download}>{annual?'下载年度总结':'下载区间总结'}</button>
      {error&&<Notice tone="error">{error}</Notice>}
    </Card>
    {r&&a&&<Card title="我的学习节奏" description="周进度与连续天数也计入获准读取的源码学习日期。可在学习设置里调整周目标、休息日或关闭激励。">
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
        <span>本周 {r.week} / {r.target} 天 {r.week>=r.target?'· 已达成':''}</span>
        <progress aria-label="本周学习进度" className="h-2 max-w-full accent-teal-600" value={Math.min(r.week,r.target)} max={r.target}/>
        <span>连续 {r.current} 天</span><span>个人最佳 {r.best} 天</span>
        {r.resting&&<span>今天可以休息，连续记录会保留</span>}
      </div>
      <div className="mt-3 flex flex-wrap gap-2 text-xs">
        {data.topics?.map((title,i)=><span key={i} className="rounded-md bg-teal-500/10 px-2 py-1">专题徽章 · {title} · 已通过不同题目验证</span>)}
        {a.verified>0&&<span className="rounded-md bg-teal-500/10 px-2 py-1">能力里程碑 · 已通过 {a.verified} 次验证</span>}
        {a.resolved>0&&<span className="rounded-md bg-teal-500/10 px-2 py-1">补弱徽章 · 已解决 {a.resolved} 条</span>}
        {Object.keys(kinds).filter(k=>a.kind[k]>=3).map(k=><span key={k} className="rounded-md bg-teal-500/10 px-2 py-1">{kinds[k]}徽章 · {a.kind[k]} 次</span>)}
      </div>
    </Card>}
  </>
}

/** GrowthView 接收学习刷新序号和可选工作台日期（仅在首次取回范围时使用），返回当前工作区的档案。请求或锁定失败时清除敏感内容，禁止旧响应覆盖后续选择。 */
export function GrowthView({rev,initialDay}:{rev:number; initialDay?:string}){
  const [data,show]=useState<Archive>()
  const [filter,edit]=useState<Filter>()
  const [pair,compare]=useState<Pair>()
  const [preview,inspect]=useState<Preview>()
  const [busy,wait]=useState(false)
  const [error,warn]=useState('')
  const [locked,lock]=useState(false)
  const [version,reload]=useState(0)
  const active=useRef<AbortController | undefined>(undefined)
  const current=useRef<Archive | undefined>(undefined)
  // 最近一次主动查询和当前展示的快照可能处在不同年份。刷新只沿用已提交的查询，未应用的筛选单独留在表单。
  const target=useRef<{filter?:Filter;offset:number}>({offset:0})
  const draft=useRef<Filter | undefined>(undefined)
  const removing=useRef(false)
  const removal=useRef<HTMLDivElement>(null)
  const comparison=useRef<HTMLDivElement>(null)
  /** clear 无参数，取消任何在途操作并清除当前账号的页面数据，无返回值，重复调用安全。 */
  function clear(){
    active.current?.abort();current.current=undefined;target.current={offset:0};draft.current=undefined;removing.current=false
    show(undefined);edit(undefined);compare(undefined);inspect(undefined);lock(true);wait(false);warn('')
  }
  /** request 接收动作名 action（字符串）、范围 f（Filter）、操作参数 options 与自动刷新标志 refresh（布尔值）。
   * 返回异步完成信号。每个动作重新核对工作区，网络异常只提示用户，绝不自动重试删除。
   */
  async function request(action:string,f?:(Filter & {key?:string}),options:{group?:string;mode?:Mode;token?:string;offset?:number}={},refresh=false){
    // 移除提交时可能先收到自己的变更通知。先等回执，再由成功分支统一重读，避免中止已经提交的事务或重放写操作。
    if(removing.current)return
    removing.current=action==='remove'
    if(action==='query'&&!refresh){
      target.current={filter:f,offset:options.offset??0}
      draft.current=undefined
    }
    active.current?.abort()
    const ctl=new AbortController()
    active.current=ctl
    wait(true);warn('');compare(undefined);inspect(undefined)
    const zone=Intl.DateTimeFormat().resolvedOptions().timeZone
    const scope=current.current?.scope
    try{
      const result=await api<Archive|Pair|Preview|{removed:number}>(path+(scope?'':'?zone='+encodeURIComponent(zone)+(initialDay?'&day='+encodeURIComponent(initialDay):'')),{
        cache:'no-store',signal:ctl.signal,
        ...(scope?{method:'POST',headers:{'X-Practice-Scope':scope},body:JSON.stringify({action,filter:f,zone,...options})}:{})
      })
      if(ctl.signal.aborted)return
      if('rows' in result){
        current.current=result
        target.current={filter:result.filter,offset:result.offset}
        show(result);edit(draft.current??result.filter)
      }
      else if('first' in result){compare(result)}
      else if('token' in result&&options.mode){inspect({...result,mode:options.mode,key:f?.key})}
      else if('removed' in result){reload(n=>n+1)}
    }catch(e){
      if(ctl.signal.aborted)return
      const status=(e as {status?:number}).status
      if(status===401||status===403){clear();return}
      if(status===409||action==='query'){
        // 范围失效后必须从工作区重新取值，不能把旧设备或上一个账号的筛选带入新的身份。
        target.current={offset:0};draft.current=undefined
        show(undefined);current.current=undefined;edit(undefined)
      }
      warn(errText(e,'无法读取当前档案，请刷新核对'))
    }finally{if(!ctl.signal.aborted){removing.current=false;wait(false)}}
  }
  useEffect(()=>{
    window.addEventListener(lockEvent,clear)
    window.addEventListener('dashbord:logout',clear)
    return ()=>{window.removeEventListener(lockEvent,clear);window.removeEventListener('dashbord:logout',clear);active.current?.abort()}
  },[])
  useEffect(()=>{
    // 由 request 作废可替换的在途读取。卸载与锁定仍会主动取消全部请求，普通刷新不能取消移除操作。
    const query=target.current
    if(!locked)void request('query',query.filter,{offset:query.offset},true)
  },[rev,version,locked])
  useEffect(()=>{if(preview)removal.current?.scrollIntoView({block:'nearest'})},[preview])
  useEffect(()=>{if(pair)comparison.current?.scrollIntoView({block:'nearest'})},[pair])
  /** change 接收局部筛选 patch（Partial<Filter>），暂存表单并撤下不再对应当前范围的预览，无返回值或异常。 */
  function change(patch:Partial<Filter>){
    if(filter){
      draft.current={...filter,...patch}
      edit(draft.current)
    }
    inspect(undefined);compare(undefined)
  }
  /** annual 接收目标年份，保留目标和知识点范围后查询完整日历年，无返回值，越界年份不发请求。 */
  function annual(year:number){if(filter&&year>=1970&&year<=9999)void request('query',{...filter,from:year+'-01-01',to:year+'-12-31'})}
  const dirty=!!filter&&!!data&&(['from','to','kind','concept','goal'] as const).some(k=>(filter[k]||'')!==(data.filter[k]||''))
  return <Page>
    <PageHeader title="成长档案" description="回看学习活动，比较同一问题的第一次和最近一次回答。面试专属记录不参与展示。"
      actions={<button className="ui-btn" disabled={busy} onClick={()=>{lock(false);reload(n=>n+1)}}>刷新档案</button>}/>
    {locked&&<Notice>工作区已锁定，请回到原账号刷新。</Notice>}
    {error&&<Notice tone="error">{error}</Notice>}
    {busy&&<Notice>正在核对学习记录…</Notice>}
    {data&&filter&&<fieldset className="min-w-0 space-y-4 text-sm" disabled={busy}>
      <Card title="回看范围">
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-5">
          {(['from','to'] as const).map(k=><label className="min-w-0" key={k}>{k==='from'?'开始日期':'结束日期'}
            <input type="date" className="ui-input mt-1 w-full min-w-0" value={filter[k]} onChange={e=>change({[k]:e.target.value})}/></label>)}
          {(['goal','concept','kind'] as const).map((k,i)=><label key={k} className="min-w-0">{['学习目标','知识点','活动类型'][i]}
            <select className="ui-select mt-1 w-full min-w-0" value={filter[k]||''} onChange={e=>change({[k]:e.target.value})}>
              <option value="">全部</option>
              {Object.entries([data.goals,data.concepts,kinds][i]).map(([id,label])=><option key={id} value={id}>{label||id}</option>)}
            </select></label>)}
        </div>
        <div className="mt-3 flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!filter.from||!filter.to||filter.from>filter.to} onClick={()=>request('query',filter)}>应用筛选</button>
          <button className="ui-btn" onClick={()=>annual(Number(filter.from.slice(0,4))-1)}>上一年</button>
          <button className="ui-btn" onClick={()=>annual(Number(data.today.slice(0,4)))}>今年</button>
          <button className="ui-btn" disabled={filter.from.slice(0,4)>=data.today.slice(0,4)} onClick={()=>annual(Number(filter.from.slice(0,4))+1)}>下一年</button>
          <button className="ui-btn" onClick={()=>request('query',{from:'1970-01-01',to:data.today})}>全部历史</button>
        </div>
      </Card>
      {dirty?<Notice>筛选已变更，请应用后再回看或整理记录。</Notice>:<>
        <GrowthSummary data={data}/>
        <div ref={comparison}>{pair&&<Comparison pair={pair} close={()=>compare(undefined)}/>}</div>
        <Card title="学习时间线" description={data.totals.count?'按时间从近到远排列，同一题目或项目有多次记录时可对比。':'此范围还没有活动，可切换年份或选择全部历史。'}>
          {data.rows.map(row=><div key={row.key} className="flex flex-wrap items-center justify-between gap-2 border-b py-3">
            <div className="min-w-0 flex-1 basis-48">
              <div className="text-xs opacity-70">{row.date} · {kinds[row.kind]}</div>
              <div className="my-1 break-words font-medium">{row.title}</div>
              <div className="text-xs opacity-80">{row.detail}</div>
            </div>
            {row.group&&data.groups[row.group]>1&&<button className="ui-btn" onClick={()=>request('compare',filter,{group:row.group})}>对比首末 · {data.groups[row.group]} 次</button>}
            <button className="ui-btn" aria-label={'预览移除 '+row.date+' '+row.title} onClick={()=>request('preview',{...filter,key:row.key},{mode:'archive'})}>移除此条</button>
          </div>)}
          {data.totals.count>40&&<div className="mt-3 flex flex-wrap items-center gap-3">
            <button className="ui-btn" disabled={!data.offset} onClick={()=>request('query',filter,{offset:data.offset-40})}>上一页</button>
            {data.offset+1}–{data.offset+data.rows.length} / {data.totals.count}
            <button className="ui-btn" disabled={data.offset+40>=data.totals.count} onClick={()=>request('query',filter,{offset:data.offset+40})}>下一页</button>
          </div>}
        </Card>
        {data.totals.count>0&&<Card title="整理历史" description="下方批量操作覆盖筛选结果的所有页。每次最多处理 500 条，超过时请缩小日期范围。">
          {!preview?<div className="flex flex-wrap gap-2">
            <button className="ui-btn" disabled={data.totals.count>500} onClick={()=>request('preview',filter,{mode:'archive'})}>预览从档案移除</button>
            {filter.kind==='attempt'&&<button className="ui-btn" disabled={data.totals.count>500} onClick={()=>request('preview',filter,{mode:'attempts'})}>预览删除算法原记录</button>}
          </div>:<div ref={removal} className="space-y-3">
            {preview.key&&<p className="break-words">仅移除所选记录 · {data.rows.find(row=>row.key===preview.key)?.title}</p>}
            <strong>{preview.from} 至 {preview.to} · 共 {preview.before.count-preview.after.count} 条</strong>
            <p>全部档案的学习天数从 {preview.before.days} 天变为 {preview.after.days} 天。时间线、月度图、年度总结和个人纪录都会重新计算，已保存报告保持原样。</p>
            <div className="grid gap-2 rounded-lg bg-surface-subtle p-3 text-sm sm:grid-cols-2" aria-label="移除影响预览">
              <p>有效专注（秒） · {preview.before.seconds} → {preview.after.seconds}</p>
              <p>通过验证 · {preview.before.verified} → {preview.after.verified}</p>
              <p>已解决薄弱点 · {preview.before.resolved} → {preview.after.resolved}</p>
              <p>项目数 · {preview.before.projects} → {preview.after.projects}</p>
              {Object.keys(preview.before.kind).filter(k=>preview.before.kind[k]!==preview.after.kind[k]).map(k=>
                <p key={k}>{kinds[k]} · {preview.before.kind[k]} → {preview.after.kind[k] || 0}</p>)}
            </div>
            <ComparisonChanges rows={preview.comparisons} />
            {preview.before.resolved !== preview.after.resolved && <p>复测结果会影响更早作答的解决状态，以上数值已按剩余记录重算。</p>}
            <Notice>{preview.mode==='archive'?'仅从成长档案移除，原作答、项目和复习排期保留。移除标记随学习同步，页面内无法撤销。':'将删除所选算法作答、代码、笔记和评语，同步到其他设备。做题统计、热力图、复习排期和知识点评估也会重算，操作无法撤销。'}</Notice>
            <div className="flex flex-wrap gap-2"><button className="ui-btn" onClick={()=>inspect(undefined)}>取消</button>
              <button className="ui-btn text-red-600" onClick={()=>request('remove',{...filter,key:preview.key},{mode:preview.mode,token:preview.token})}>{preview.mode==='archive'?'确认从档案移除':'确认删除算法原记录'}</button>
            </div>
          </div>}
        </Card>}
      </>}
    </fieldset>}
  </Page>
}
