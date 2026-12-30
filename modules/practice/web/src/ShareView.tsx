/** 学习分享包只在当前工作区内预览和下载。切换账号、退出或进入考试时销毁文件、确认状态和所有未提交选择。 */
import { useContext } from 'react'
import { ExtensionLimits } from './StudyExtensions'
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { lockEvent } from './studyWorkspace'
import { errText } from './shared'

const path='/api/practice/share'
const kinds={library:'内容库',subject:'学科模板',route:'学习路线',material:'书目',exercise:'练习题',card:'卡片'}
const status={new:'新增',duplicate:'重复',seen:'已导入',conflict:'有冲突',invalid:'无法映射'}
type Row={key:string;kind:keyof typeof kinds;title:string;status:keyof typeof status;detail?:string;targets?:{id:string;label:string}[]}
type Receipt={id:string;undo?:string;count:number;refs:{kind:Row['kind']}[]}
type Shelf={scope:string;sources:Row[];decks:{id:string;name:string;suspended:boolean}[];history:Receipt[]|null}
type Choice={key:string;mode:'skip'|'copy'|'merge';title?:string;target?:string}
type Review={token:string;rows:Row[]}
type Response={document:string;review:Review;receipt:Receipt;replayed?:boolean}
const modes={send:'制作分享包',receive:'导入文件',history:'导入记录'}

/** ShareView 接收学习刷新序号，返回当前账号的分享工作区。读取失败时隐藏旧内容，丢弃延迟返回的其他工作区响应。 */
export function ShareView({rev}:{rev:number}){
  const [shelf,show]=useState<Shelf>()
  const [error,warn]=useState('')
  const [locked,lock]=useState(false)
  const [version,reload]=useState(0)
  useEffect(()=>{
    /** clear 无参数、无返回值。立即卸载文件操作，授权恢复后必须重新选择。 */
    function clear(){show(undefined);lock(true);warn('')}
    window.addEventListener(lockEvent,clear)
    window.addEventListener('dashbord:logout',clear)
    return ()=>{window.removeEventListener(lockEvent,clear);window.removeEventListener('dashbord:logout',clear)}
  },[])
  useEffect(()=>{
    if(locked)return
    const ctl=new AbortController()
    api<Shelf>(path,{signal:ctl.signal,cache:'no-store'}).then(v=>{
      if(!ctl.signal.aborted){show(v);warn('')}
    }).catch(e=>{
      if(ctl.signal.aborted)return
      show(undefined);warn(errText(e,'暂时无法读取分享目录'))
      if([401,403].includes(e?.status))lock(true)
    })
    return ()=>ctl.abort()
  },[rev,version,locked])
  return <Page>
    <PageHeader title="学习分享包" description="把选中的材料保存为 JSON 文件，自己决定交给谁。文件不会自动发布。"
      actions={<button className="ui-btn" onClick={()=>{lock(false);reload(n=>n+1)}}>刷新目录</button>}/>
    {error&&<Notice tone="error">{error}</Notice>}
    {locked?<Notice>工作区已锁定，请回到原账号刷新。</Notice>:shelf?
      <Exchange key={shelf.scope} shelf={shelf} refresh={()=>reload(n=>n+1)}/>:!error&&<Notice>正在读取分享目录…</Notice>}
  </Page>
}

/** exercises 接收当前分享预览的原始 JSON 字符串，返回可由专项训练直接导入的纯题包。混合清单或无效输入返回空值。
 * 只读取已通过工作区、考试与私密内容检查的分享结果。按白名单选取题面字段，防止以后新增的标识或来源随题包导出。
 */
function exercises(raw:string):string {
  if(!raw)return ''
  try {
    const pack=JSON.parse(raw) as {format:string;items:{kind:string;exercise?:{subject?:string;kind:string;prompt:string;options?:string[];key?:string;hint?:string;reason?:string}}[]}
    if(pack.format!=='practice.share.v1'||!pack.items.length||pack.items.length>50||pack.items.some(item=>item.kind!=='exercise'||!item.exercise))return ''
    const items=pack.items.map(item=>{
      const {subject,kind,prompt,options,key,hint,reason}=item.exercise!
      return {subject,kind,prompt,options,key,hint,reason}
    })
    return JSON.stringify({format:'practice.exercises.v1',items})
  }catch{return ''}
}

/** download 接收已核对的原始清单字符串及可选下载文件名，无返回值。下载完成后释放临时地址，不把用户内容写入浏览器偏好。 */
function download(raw:string,name='practice-share.json'){
  const url=URL.createObjectURL(new Blob([raw],{type:'application/json'}))
  const a=document.createElement('a')
  a.href=url;a.download=name
  try{a.click()}finally{window.setTimeout(()=>URL.revokeObjectURL(url),1000)}
}

/** FileReview 接收已经通过服务端预检的原始文件，返回逐项正文和完整清单。只用文本节点显示，不解释链接、标记或用户脚本。 */
function FileReview({raw}:{raw:string}){
  const items=useMemo(()=>{
    // 只解析服务端已接受的文件。解析异常时保留原文供检查，绝不用浏览器重编码的内容替代已校验文件。
    try{return JSON.parse(raw).items as ({kind:keyof typeof kinds}&Record<string,unknown>)[]}
    catch{return []}
  },[raw])
  return <div className="space-y-2">
    {items.map((item,index)=>{
      const value=item[item.kind] as Record<string,unknown>
      const title=String(value.title||value.prompt||value.front||'').slice(0,90)
      return <details key={index} open={items.length===1}>
        <summary className="cursor-pointer break-all">{index+1}. {kinds[item.kind]} · {title}</summary>
        <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all py-2 text-xs">{JSON.stringify(value,null,2)}</pre>
      </details>
    })}
    <details><summary className="cursor-pointer">核对文件原文</summary>
      <pre aria-label="分享包原文" className="max-h-64 overflow-auto whitespace-pre-wrap break-all text-xs">{raw}</pre>
    </details>
  </div>
}

/** Exchange 接收当前工作区及刷新回调，返回制作、预检和撤销视图。用户输入只存在组件内，确认时服务端重新比较完整内容。 */
function Exchange({shelf,refresh}:{shelf:Shelf;refresh:()=>void}){
  // 禁用新分享后仍可核对和撤销旧导入。按当前服务状态决定显示内容，避免刷新后复用原下载面板。
  const limits=useContext(ExtensionLimits)
  const [selectedMode,switchMode]=useState<keyof typeof modes>('send')
  const mode=limits.share?'history':selectedMode
  const [kind,filter]=useState('')
  const [search,query]=useState('')
  const [selected,select]=useState<string[]>([])
  const [approved,approve]=useState(false)
  const [file,setFile]=useState<File>()
  const [deck,chooseDeck]=useState(shelf.decks.find(d=>!d.suspended)?.id||'')
  const [review,setReview]=useState<Review>()
  const [choices,decide]=useState<Choice[]>([])
  const [raw,preview]=useState('')
  // 只有纯题包才允许转换。以序列化后的 UTF-8 大小核对导入上限，避免导出的中文题面在另一端无法读取。
  const standalone=useMemo(()=>mode==='send'?exercises(raw):'',[mode,raw])
  const tooLarge=!!standalone&&new TextEncoder().encode(standalone).length>1024*1024
  const [undo,confirm]=useState('')
  const [busy,wait]=useState(false)
  const [message,notify]=useState('')
  const [error,warn]=useState('')
  const request=useRef<AbortController|undefined>(undefined)
  useEffect(()=>()=>request.current?.abort(),[])
  /** clear 无参数、无返回值。选项、文件或接收牌组改变时，旧的预览和二次许可不能继续使用。 */
  function clear(){approve(false);preview('');setReview(undefined);decide([]);confirm('');warn('');notify('')}
  /** submit 接收操作名称、请求字段和可选下载类型，返回异步任务。禁止并发请求，保留失败写入的原决定以便断线后安全重试。 */
  async function submit(action:'export'|'preview'|'import'|'undo',fields:object,target?:'full'|'exercises'){
    if(request.current)return
    const ctl=request.current=new AbortController()
    wait(true);warn('');notify('')
    try{
      if(target){
        // 下载前重读选择。即便页面尚未收到同步通知，也不能沿用撤权、归档或考试前的预览。
        if(!approved||!raw||target==='exercises'&&(!standalone||tooLarge))return
        approve(false)
      }else if(action==='export')clear()
      if(action==='preview'){
        clear()
        if(!file||file.size<1||file.size>2*1024*1024)throw new Error('请选择不超过 2 MiB 的分享文件')
        const bytes=await file.arrayBuffer()
        if(ctl.signal.aborted)return
        try{fields={deck,document:new TextDecoder('utf-8',{fatal:true}).decode(bytes)}}
        catch{throw new Error('文件编码无效，请使用 UTF-8 的 JSON 文件')}
      }
      const result=await api<Response>(path,{method:'POST',headers:{'X-Practice-Scope':shelf.scope},signal:ctl.signal,body:JSON.stringify({action,...fields})})
      if(ctl.signal.aborted)return
      if(target){
        if(result.document!==raw){clear();throw new Error('内容已有变化，请重新预览分享范围')}
        if(target==='full')download(raw)
        else download(standalone,'practice-exercises.json')
        return
      }
      if(action==='export'){preview(result.document);approve(false);return}
      if(action==='preview'){
        preview((fields as {document:string}).document)
        setReview(result.review)
        decide(result.review.rows.map(r=>({key:r.key,mode:r.status==='new'?'copy':'skip'})))
        return
      }
      clear();switchMode('history');setFile(undefined);refresh()
      notify(result.replayed?'这次操作已处理，请核对下方记录。':action==='undo'?'已撤销该批次。':'已导入 '+result.receipt.count+' 项，保护点 '+result.receipt.id.slice(0,10))
    }catch(e){
      if(ctl.signal.aborted)return
      if([401,403].includes((e as {status:number}).status))window.dispatchEvent(new Event(lockEvent))
      else warn(errText(e,'操作未确认，请核对后重试'))
    }finally{request.current=undefined;if(!ctl.signal.aborted)wait(false)}
  }
  const sources=shelf.sources.filter(r=>(!kind||kind===r.kind)&&r.title.toLowerCase().includes(search.trim().toLowerCase()))
  const missing=selected.some(key=>!shelf.sources.some(r=>r.key===key))
  const count=choices.filter(c=>c.mode!=='skip').length
  const history=shelf.history||[]
  const imports=history.filter(r=>!r.undo)
  const undone=new Set(history.map(r=>r.undo))
  return <fieldset disabled={busy} className="min-w-0 space-y-4 text-sm">
    {limits.share ? <Notice>本机已停用新分享，仍可查看和撤销此前的导入。</Notice> : <div className="flex flex-wrap gap-2">{(Object.keys(modes) as (keyof typeof modes)[]).map(k=>
      <button key={k} aria-pressed={mode===k} className={'ui-btn '+(mode===k?'ui-btn-primary':'')} onClick={()=>{if(k!==mode){clear();setFile(undefined);switchMode(k)}}}>{modes[k]}</button>)}</div>}
    {error&&<Notice tone="error">{error}</Notice>}
    {message&&<Notice>{message}</Notice>}
    {mode==='send'&&<Card title="选择公开内容" description="最多 50 项，其中路线最多 20 条。只含公开字段，排除学习历史、个人定位、面试及设计资料、附件、导师记忆和凭据。">
      <div className="space-y-3">
        <div className="flex flex-wrap gap-2">
          <input className="ui-input min-w-0 flex-1" type="search" aria-label="搜索分享内容" placeholder="按标题或题面搜索" value={search} onChange={e=>query(e.target.value)}/>
          <select className="ui-select" aria-label="分享类型" value={kind} onChange={e=>filter(e.target.value)}>
            <option value="">全部类型</option>{Object.entries(kinds).map(([k,label])=><option key={k} value={k}>{label}</option>)}
          </select>
        </div>
        <div className="max-h-72 overflow-auto">{sources.map(r=><label key={r.key} className="flex items-baseline gap-2 py-2">
          <input type="checkbox" checked={selected.includes(r.key)} disabled={selected.length>=50&&!selected.includes(r.key)} onChange={e=>{clear();select(e.target.checked?[...selected,r.key]:selected.filter(v=>v!==r.key))}}/>
          <span className="shrink-0 text-xs opacity-70">{kinds[r.kind]}</span><span className="break-all">{r.title}</span>
        </label>)}{!sources.length&&<Notice>没有符合条件的公开内容。</Notice>}</div>
        {missing&&<Notice>选中内容已有变化，请清空重选。</Notice>}
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={!selected.length||missing} onClick={()=>submit('export',{selected})}>预览分享包（{selected.length}）</button>
          <button className="ui-btn" disabled={!selected.length} onClick={()=>{clear();select([])}}>清空选择</button>
        </div>
        {raw&&!missing&&<>
          <FileReview raw={raw}/>
          {standalone&&<details className="space-y-2">
            <summary className="cursor-pointer">核对专项训练题包 · 含答案和解析</summary>
            <p>只含题型、题干、选项、参考答案、提示与解析。可在专项训练中直接批量导入。已看答案的题请在作答时申报辅助。</p>
            <pre aria-label="专项训练题包原文" className="max-h-64 overflow-auto whitespace-pre-wrap break-all text-xs">{standalone}</pre>
          </details>}
          {tooLarge&&<Notice tone="warn">专项训练题包超过 1 MiB，请减少题量后重新预览。</Notice>}
          <label className="flex items-center gap-2"><input type="checkbox" checked={approved} onChange={e=>approve(e.target.checked)}/>我已核对全部正文与答案，确认无隐私信息且有权分享。</label>
          <button className="ui-btn ui-btn-primary" disabled={!approved} onClick={()=>submit('export',{selected},'full')}>下载 JSON 文件</button>
          {standalone&&<button className="ui-btn ml-2" disabled={!approved||tooLarge} onClick={()=>submit('export',{selected},'exercises')}>下载专项训练题包</button>}
        </>}
      </div>
    </Card>}
    {mode==='receive' && limits.subjects && <Notice>本机已停用学科模板，请在预检后跳过模板条目。</Notice>}
    {mode==='receive'&&<Card title="预检文件" description="仅接收 2 MiB 以内、无附件的 practice.share.v1 文件。预检不会写入，冲突默认跳过。">
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <input type="file" className="max-w-full" aria-label="选择学习分享包" accept=".json,application/json" onChange={e=>{clear();setFile(e.target.files?.[0])}}/>
          <select className="ui-select max-w-full" aria-label="接收牌组" value={deck} onChange={e=>{clear();chooseDeck(e.target.value)}}>
            <option value="">不接收卡片</option>{shelf.decks.filter(d=>!d.suspended).map(d=><option key={d.id} value={d.id}>牌组 · {d.name}</option>)}
          </select>
          <button className="ui-btn" disabled={!file} onClick={()=>submit('preview',{})}>预检分享包</button>
        </div>
        {review&&<>
          <FileReview raw={raw}/>
          {review.rows.map((r,i)=><Decision key={r.key} row={r} index={i} choice={choices[i]} change={choice=>decide(choices.map((v,n)=>i===n?choice:v))}/>)}
          <button className="ui-btn ui-btn-primary" disabled={!count} onClick={()=>submit('import',{document:raw,deck,choices,token:review.token})}>确认导入 {count} 项并保留保护点</button>
        </>}
      </div>
    </Card>}
    {mode==='history'&&<Card title="导入保护点" description="整包撤销会收回新增内容并恢复合并前的值。已修改、学习或被引用的内容可能阻止撤销。">
      {!imports.length&&<Notice>还没有导入记录。</Notice>}
      {imports.map(r=><div key={r.id} className="flex flex-wrap items-center gap-3 py-2">
        <span className="font-mono">{r.id.slice(0,10)}</span><span>{r.count} 项 · {[...new Set(r.refs.map(v=>kinds[v.kind]))].join('、')}</span>
        {undone.has(r.id)?<span>已撤销</span>:undo===r.id?<><button className="ui-btn" onClick={()=>submit('undo',{receipt:r.id})}>确认整包撤销</button>
          <button className="ui-btn" onClick={()=>confirm('')}>取消</button></>:<button className="ui-btn" onClick={()=>confirm(r.id)}>撤销这批导入</button>}
      </div>)}
    </Card>}
  </fieldset>
}

/** Decision 接收单行预检、原始位置、选择和替换回调，返回允许的处理方式。更改模式时丢弃旧目标，避免无意写入另一条同名记录。 */
function Decision({row:r,index,choice:c,change}:{row:Row;index:number;choice:Choice;change:(value:Choice)=>void}){
  const copy=r.status==='new'||r.status==='conflict'
  return <div className="space-y-1 py-1">
    <p className="break-all">{index+1}. {kinds[r.kind]} · {status[r.status]} · {r.title}</p>
    {r.detail&&<p className="break-all text-xs opacity-75">{r.detail}</p>}
    <div className="flex flex-wrap gap-2">
      <select className="ui-select max-w-full" aria-label={'第 '+(index+1)+' 项处理方式'} value={c.target||c.mode} onChange={e=>{
        const value=e.target.value
        change(value==='skip'||value==='copy'?{key:r.key,mode:value}:{key:r.key,mode:'merge',target:value})
      }}>
        <option value="skip">跳过</option>
        {copy&&<option value="copy">{r.status==='new'?'新增':'保留两份'}</option>}
        {r.targets?.map(t=><option key={t.id} value={t.id}>{t.label}</option>)}
      </select>
      {c.mode==='copy'&&r.kind==='route'&&<input className="ui-input" aria-label="新路线名称" placeholder="同名路线请改名" value={c.title||''} onChange={e=>change({...c,title:e.target.value})}/>}
    </div>
  </div>
}
