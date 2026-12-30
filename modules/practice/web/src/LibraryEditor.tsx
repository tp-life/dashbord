/** 私有库的编辑和交换只接受纯文本。预览、选取和检查文件不触发写入，不把本机文件、来源引用或授权放入版本。 */
import { useState } from 'react'
import { Card, Field, Notice } from './runtime'
import { createContent, libraryKinds, privacy, type Content, type Draft, type Kind, type Preview, type Shelf } from './library'

/** LibraryEditor 接收独立草案、权限快照及确认和退出回调，返回版本编辑器。取消不影响原版，服务器校验失败保留输入。 */
export function LibraryEditor({draft,shelf,cancel,save}:{draft:Draft;shelf:Shelf;cancel:()=>void;save:(draft:Draft)=>void}) {
  const [c,edit]=useState(draft.content)
  const [tags,label]=useState(draft.tags?.join('，')||'')
  const [star,favorite]=useState(!!draft.favorite)
  const [index,select]=useState(0)
  const unit=c.units[index]
  const missing=c.units.findIndex(u=>!u.prompt.trim()||!u.reference.trim())
  const duplicate=shelf.records.some(e=>e.action==='save' && e.content.kind===c.kind && e.content.title===c.title.trim())
  /** update 接收本单元改动，无返回值。仅复制目标单元，避免修改来源快照或已打开的其他历史记录。 */
  function update(changes: Partial<typeof unit>) {
    edit({...c,units:c.units.map((u,n)=>n===index?{...u,...changes}:u)})
  }
  /** move 接收目标位置或删除标志，无返回值。删除只作用于当前草案，至少保留一个单元。 */
  function move(target:number|'remove') {
    if(target==='remove'&&(c.units.length===1||!window.confirm('从草案中移除此单元？')))return
    const units=c.units.slice()
    units.splice(index,1)
    if(target!=='remove')units.splice(target,0,unit)
    edit({...c,units})
    select(target==='remove'?Math.min(index,units.length-1):target)
  }
  /** submit 无参数，返回空。标题和标签规范化，保留参考内容中的换行、缩进和公式。 */
  function submit() {
    save({parent:draft.parent,content:{...c,title:c.title.trim(),summary:c.summary?.trim()||undefined},
      tags:tags.split(/[,，]/).map(s=>s.trim()).filter(Boolean),favorite:star})
  }
  return <Card title={(draft.parent?'修订':'保存')+' · '+libraryKinds[c.kind]} description="问题供闭卷复述，参考内容在主动揭示后对照。可先修改草案中的私人信息。">
    <div className="min-w-0 space-y-3">
      <Field label="标题"><input className="ui-input w-full" aria-label="内容标题" maxLength={120} value={c.title} onChange={e=>edit({...c,title:e.target.value})}/></Field>
      <Field label="简介与学习目标"><textarea aria-label="内容简介" className="ui-textarea w-full" rows={2} value={c.summary||''} onChange={e=>edit({...c,summary:e.target.value})}/></Field>
      <div className="flex flex-wrap items-center gap-3">
        <input aria-label="内容标签" className="ui-input min-w-0 flex-1" placeholder="标签，用逗号分隔" value={tags} onChange={e=>label(e.target.value)}/>
        <label><input type="checkbox" checked={star} onChange={e=>favorite(e.target.checked)}/> 收藏</label>
      </div>
      <select className="ui-select w-full" aria-label="编辑单元" value={index} onChange={e=>select(Number(e.target.value))}>
        {c.units.map((u,i)=><option key={i} value={i}>{i+1} · {u.prompt.slice(0,50)||'未命名'}</option>)}
      </select>
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn" disabled={index===0} onClick={()=>move(index-1)}>前移</button>
        <button className="ui-btn" disabled={index===c.units.length-1} onClick={()=>move(index+1)}>后移</button>
        <button className="ui-btn" disabled={c.units.length>=200} onClick={()=>{edit({...c,units:[...c.units,{prompt:'',reference:''}]});select(c.units.length)}}>添加单元</button>
        <button className="ui-btn" disabled={c.units.length===1} onClick={()=>move('remove')}>移除单元</button>
      </div>
      <Field label={c.kind==='deck'?'卡片正面':'回忆问题'}><textarea aria-label="回忆问题" className="ui-textarea w-full" rows={3} value={unit.prompt} onChange={e=>update({prompt:e.target.value})}/></Field>
      <Field label={c.kind==='deck'?'卡片背面':'参考内容'}><textarea aria-label="参考内容" className="ui-textarea w-full" rows={7} value={unit.reference} onChange={e=>update({reference:e.target.value})}/></Field>
      {!draft.parent&&duplicate&&<Notice>同一分类已有同名条目。确认后保留独立副本，不合并历史。</Notice>}
      <Notice>{privacy(c.kind,shelf)}</Notice>
      {missing>=0&&<p className="text-xs text-muted">第 {missing+1} 个单元尚未填写完整</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn" onClick={cancel}>取消编辑</button>
        <button className="ui-btn ui-btn-primary" disabled={!c.title.trim()||missing>=0} onClick={submit}>{draft.parent?'保存修订':'确认存入内容库'}</button>
      </div>
    </div>
  </Card>
}

const sources:Partial<Record<Kind,string>>={route:'目标路线',course:'学科模板',question:'专项训练题',solution:'已保存的解题思路',interview:'面试问答',design:'系统设计推演',research:'源码研究任务',project:'实战课程',deck:'手写卡组'}
type Choice={id:string;title:string}

/** LibraryIntake 接收预检函数和草案回调，返回来源选择与文件入口。只有本人选择分类后才请求候选，载入正文需另行确认。 */
export function LibraryIntake({preview,begin}:{preview:Preview;begin:(d:Draft)=>void}) {
  const [kind,choose]=useState<Kind>('route')
  const [options,list]=useState<Choice[]>()
  const [id,pick]=useState('')
  const [file,attach]=useState<File>()
  const [error,warn]=useState('')
  const [reading,busy]=useState(false)
  /** checkFile 无参数，返回文件预检任务。大小、编码、结构和摘要均需通过，错误不清空原目录，不自动保存。 */
  async function checkFile(){
    if(!file||reading)return
    busy(true);warn('')
    try{
      if(file.size>1024*1024)throw new Error()
      const body=new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
      await preview<Content>('preview',body,content=>begin({content}))
    }catch{warn('请提供不超过 1 MiB 的 UTF-8 内容库文件。')}
    finally{busy(false)}
  }
  return <fieldset disabled={reading} className="min-w-0 space-y-3">
    <div className="flex flex-wrap gap-2">
      <select aria-label="新内容类型" className="ui-select min-w-0" value={kind} onChange={e=>{choose(e.target.value as Kind);list(undefined);pick('')}}>
        {Object.entries(libraryKinds).map(([k,v])=><option key={k} value={k}>{v}</option>)}
      </select>
      <button className="ui-btn ui-btn-primary" onClick={()=>begin({content:createContent(kind)})}>手动新建</button>
      {sources[kind]&&<button className="ui-btn" onClick={()=>preview<Choice[]>('source',{kind},rows=>{list(rows);pick(rows[0]?.id||'')})}>从{sources[kind]}选取</button>}
    </div>
    {options&&(!options.length?<Notice>没有可选项，可以手动新建。</Notice>:<div className="space-y-2">
      <p>仅复制文本为独立回忆单元，不改变原记录。{kind==='deck'?'只保留手写且有正反面的非挖空卡，排除面试卡和外部来源。':'不会带入原始编号、作答进度、附件、录音或代码文件。'}</p>
      <select aria-label="内容来源" className="ui-select w-full" value={id} onChange={e=>pick(e.target.value)}>
        {options.map(v=><option key={v.id} value={v.id}>{v.title} · {v.id.slice(0,6)}</option>)}
      </select>
      <button className="ui-btn" disabled={!id} onClick={()=>preview<Content>('source',{kind,id},content=>begin({content}))}>载入所选正文</button>
    </div>)}
    <details className="space-y-2">
      <summary className="cursor-pointer">导入内容库文件</summary>
      <p>预检将文件发送到当前工作台以核对版本和摘要，通过后可编辑并另存为新条目。</p>
      <input aria-label="内容库文件" type="file" accept=".json,application/json" className="max-w-full" onChange={e=>{attach(e.target.files?.[0]);warn('')}}/>
      <button className="ui-btn" disabled={!file} onClick={checkFile}>预检内容文件</button>
      {error&&<Notice tone="error">{error}</Notice>}
    </details>
  </fieldset>
}

/** LibraryExport 接收不可变版本号、正文及预检函数，返回仅含正文的下载入口。敏感来源要求额外授权，用户可取消并先制作脱敏副本。 */
export function LibraryExport({version,content,preview}:{version:string;content:Content;preview:Preview}) {
  const [text,show]=useState('')
  const [checksum,stamp]=useState('')
  const [review,confirm]=useState(false)
  const [permission,permit]=useState(false)
  const sensitive=content.kind==='interview'||content.kind==='design'
  /** saveFile 无参数，无业务返回。导出使用本机对象地址，下载后撤销一次性许可、清空预览并释放地址。 */
  function saveFile(){
    if(!text||!review||sensitive&&!permission)return
    // 每次确认均重新核对工作区、考试和不可变版本。即使网络失败也不沿用这次私人许可。
    confirm(false);permit(false)
    void preview('download',{id:version,checksum,reviewed:review,private:permission},result=>{
      const link=document.createElement('a')
      const url=URL.createObjectURL(new Blob([JSON.stringify(result)],{type:'application/json'}))
      link.href=url;link.download='practice-library.json'
      try{link.click()}finally{window.setTimeout(()=>URL.revokeObjectURL(url),1000)}
      show('');stamp('')
    })
  }
  return text?<div className="space-y-2">
    <Notice>文件含问题、参考正文和简介。复述、成绩、个人标签、收藏、来源标识及版本历史不导出。请检查文本内的姓名、私密链接及密钥，必要时先复制脱敏。</Notice>
    <pre aria-label="内容文件预览" className="max-h-64 overflow-auto whitespace-pre-wrap break-all text-xs">{text}</pre>
    <label className="block"><input type="checkbox" checked={review} onChange={e=>confirm(e.target.checked)}/> 已检查全部正文并确认有权导出</label>
    {sensitive&&<label className="block"><input type="checkbox" checked={permission} onChange={e=>permit(e.target.checked)}/> 单独允许本次导出私人面试或设计内容</label>}
    <button className="ui-btn" disabled={!review||sensitive&&!permission} onClick={saveFile}>下载内容文件</button>
    <button className="ui-btn" onClick={()=>{show('');confirm(false);permit(false)}}>取消导出</button>
  </div>:<button className="ui-btn" onClick={()=>preview<{checksum:string}>('export',content,result=>{stamp(result.checksum);show(JSON.stringify(result))})}>检查导出内容</button>
}
