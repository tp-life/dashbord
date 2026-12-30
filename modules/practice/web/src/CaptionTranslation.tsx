// 逐批核对字幕。原件、原轨和已接受的译文均由播放器持有，只有明确选择预览的文字才发往工作台。
// 翻译稿和发送许可只属于当前会话，不进入同步、备份、长期记忆、卡片或训练证据。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { QuoteLine, type Quote } from './TutorBudget'
import { errText } from './shared'
import { intervalText, type Cue, type MediaClip } from './mediaTimeline'
import { lockEvent } from './studyWorkspace'

const path = '/api/practice/tutor'
const languages = { 'zh-Hans':'简体中文', 'zh-Hant':'繁体中文', en:'英语', ja:'日语', ko:'韩语', fr:'法语', de:'德语', es:'西班牙语', pt:'葡萄牙语', ru:'俄语' }
type Preview = { id: string; expires: number; quote: Quote; route: { model:string; provider:string; site:string; proxy:boolean }; prompt: { system:string; user:string; limit:number } }
type Pair = { index:number; text:string }
type Edits = Record<number,string>
export type CaptionContext = {
  scope:string; material:string; heads:string[]; version:string; checkpointKey?: CryptoKey
  file: File; panel?: 'speech' | 'translation'; toggle:(panel?: 'speech' | 'translation') => void
}
type Props = {
  context:CaptionContext; track:string; cues:Cue[]; selected?:MediaClip; current?:Cue
  reviewed:Edits; apply:(edits:Edits) => void
}

/** release 接收可选的授权号，异步销毁服务端预览及结果，无返回值。断网发送失败时靠短期许可到期清除，绝不重放正文。 */
function release(id?:string) {
  if (id) void api(path,{ method:'POST', timeoutMs:8000, body:JSON.stringify({action:'stop',id}) }).catch(() => undefined)
}

/** validLine 接收一条已修剪的字幕正文或译文，返回能否作为单条字幕使用。过长或会生成额外时间行的内容须先手动校正。 */
function validLine(text:string) {
  return !!text && Array.from(text).length<=2000 && !/\0|\r|\n[ \t]*\n|-->/.test(text)
}

/** CaptionTranslation 接收当前工作区、媒体和字幕版本、可用原句、所选区间、已核对译文和本机应用回调，返回一次性核对弹窗。
 * 每批最多三十句，手填无需联网。变更选区或语言先销毁旧许可，预览和确认都必须绑定同一份原句。
 */
export function CaptionTranslation({ context, track, cues, selected, current, reviewed, apply }:Props) {
  // 原句按时间排序，原文件的段号可能乱序。整章选区只包含完整落在其内的句子，不能顺带附上相邻的内容。
  const [initial] = useState(() => selected ? cues.filter(c => selected.cue ? c.number===selected.cue :
    c.start_ms>=selected.start_ms && c.end_ms<=selected.end_ms) : [current ?? cues[0]])
  const [from, start] = useState(String(initial[0]?.number ?? ''))
  const [to, end] = useState(String(initial.at(29)?.number ?? initial.at(-1)?.number ?? ''))
  const [language, target] = useState('zh-Hans')
  const [changes, edit] = useState<Edits>({})
  const [omitted, skip] = useState(new Set<number>())
  const [translations, write] = useState<Edits>()
  const [preview, show] = useState<Preview>()
  const [consent, agree] = useState(false)
  const [busy, wait] = useState(false)
  const [error, warn] = useState('')
  const request = useRef<AbortController | null>(null)
  const ticket = useRef<string | undefined>(undefined)
  // 区间内可能存在跨越结束边界的重叠字幕，只在完整落入选区的候选中切片。
  const available = selected && !selected.cue ? initial : cues
  const first = available.findIndex(c => c.number===Number(from))
  const last = available.findIndex(c => c.number===Number(to))
  const inBounds = first>=0 && last>=first && last-first<30
  const rows = inBounds ? available.slice(first,last+1) : []
  const chosen = rows.filter(c => !omitted.has(c.number)).map(c => ({ ...c, text:(changes[c.number] ?? c.text).trim() }))
  const total = chosen.reduce((n,c) => n+Array.from(c.text).length,0)
  const ready = !!chosen.length && total<=4000 && chosen.every(c => validLine(c.text))
  const canApply = translations && chosen.length>0 && chosen.every(c => validLine(translations[c.number]?.trim() ?? ''))
  /** close 无参数，结束本轮校对，卸载时自动注销未使用的许可，无业务返回值。 */
  const close = () => context.toggle()

  /** cancel 无参数，中断本次请求并作废预览，无返回值。保留本人输入以便改用手工翻译，离开时清理其余临时状态。 */
  function cancel() {
    request.current?.abort()
    request.current=null
    release(ticket.current)
    ticket.current=undefined
    show(undefined); agree(false); wait(false); warn('')
  }
  useEffect(() => {
    /** offline 无参数，网络中断即使重新上线也需重新预览，手写或已进入校对的内容继续留在页面。 */
    function offline() { cancel(); warn('已断网，未完成的翻译已停止。可以手动填写，联网后需重新预览。') }
    window.addEventListener('offline',offline)
    return () => {
      window.removeEventListener('offline',offline)
      request.current?.abort()
      release(ticket.current)
    }
  },[])
  useEffect(() => {
    if (!preview) return
    // 到期只取消这一张预览。关闭窗口或已完成翻译后清除计时，避免旧回调打断下一轮。
    const timer = window.setTimeout(() => {
      if (ticket.current===preview.id) { cancel(); warn('授权已到期，请重新核对选文。') }
    },Math.max(0,preview.expires*1000-Date.now()))
    return () => clearTimeout(timer)
  },[preview])

  /** nextBatch 接收已应用的译文 Edits，选择下一批待校对句子，无返回值。
   * 从许可范围起点查漏，保留明确排除的句子。遇到过长的单句停下供手改，不能截断或悄悄跳过。只调整表单，不发起请求。
   */
  function nextBatch(done: Edits) {
    const pool = selected ? initial : available
    const index = pool.findIndex(c => !done[c.number] && !omitted.has(c.number))
    if (index < 0) { warn('当前范围内勾选的字幕均已校对。'); return }
    let size = 0
    let until = index
    // 选连续范围，已处理或手动排除的句子作为批次边界，避免被默认重新勾选。
    for (let i = index; i < Math.min(pool.length, index + 30); i++) {
      const c = pool[i]
      if (done[c.number] || omitted.has(c.number)) break
      const line = (changes[c.number] ?? c.text).trim()
      size += Array.from(line).length
      if (!validLine(line) || size > 4000) break
      until = i
    }
    start(String(pool[index].number)); end(String(pool[until].number)); warn('')
  }

  /** acceptBatch 接收是否继续 boolean，应用已检查的译文，无返回值。每批都清除许可，只有再次预览确认才可能发送。 */
  function acceptBatch(more: boolean) {
    if (!translations || !canApply) return
    const edits = Object.fromEntries(chosen.map(c => [c.number,translations[c.number].trim()]))
    apply(edits)
    if (!more) { close(); return }
    cancel(); write(undefined)
    nextBatch({...reviewed,...edits})
  }

  /** submit 接收预览或发送操作，异步完成一次授权步骤。重复点击立即退出，超时或未知扣费不重试，撤销后的响应不得再写入编辑区。 */
  async function submit(action:'preview'|'run') {
    if (request.current || !ready || translations || (action==='run' && (!preview || !consent || ticket.current!==preview.id))) return
    if (!navigator.onLine || !context.scope) { cancel(); warn('未联网或工作区已失效，可以手动填写译文。'); return }
    const controller = new AbortController()
    request.current=controller
    wait(true); warn('')
    const clip = { version:context.version, start_ms:chosen[0].start_ms, end_ms:Math.max(...chosen.map(c => c.end_ms)) }
    const input = { purpose:'caption_translation', source:{ kind:'reading', id:context.material, heads:context.heads, reading:{clip} },
      captions:{ track, language, cues:chosen } }
    const opts = { method:'POST', headers:{'X-Practice-Scope':context.scope}, signal:controller.signal }
    try {
      if (action==='preview') {
        const result=await api<Preview>(path,{...opts,timeoutMs:12000,body:JSON.stringify({action,input})})
        if (controller.signal.aborted) { release(result.id); return }
        ticket.current=result.id
        show(result)
      } else {
        const result=await api<{lines:Pair[]}>(path,{...opts,timeoutMs:100000,body:JSON.stringify({action,input,id:preview?.id,confirm:true})})
        if (controller.signal.aborted) return
        // 模型响应仅带临时顺序，所有实际时间与段号都从本人核对的本地轨道取回。
        if (!Array.isArray(result.lines) || result.lines.length!==chosen.length ||
          !result.lines.every((line,i) => line.index===i+1 && typeof line.text==='string' && validLine(line.text))) {
          throw new Error('译文与原句无法逐一对应，请核对调用记录。')
        }
        const draft:Edits={}
        chosen.forEach((c,i) => { draft[c.number]=result.lines[i].text })
        cancel()
        write(draft)
      }
    } catch (e) {
      if (controller.signal.aborted) return
      cancel()
      const status=(e as {status?:number}).status
      if (status===401 || status===403) { window.dispatchEvent(new Event(lockEvent)); return }
      warn(errText(e,'暂时无法翻译，可手动填写。已发送时请先核对费用。'))
    } finally {
      if (request.current===controller) { request.current=null; wait(false) }
    }
  }

  return <Dialog open wide="xl" mobileFullscreen title="翻译与校对字幕" onClose={close}>
    <div className="min-w-0 space-y-3 break-words text-sm">
      {error && <Notice tone="warn">{error}</Notice>}
      {translations ? <>
        <p>逐句核对后应用到本次播放。同一段已有译文会被替换，原文与导入的对照轨保持不变。</p>
        <div className="max-h-[52vh] space-y-3 overflow-auto">
          {chosen.map(c => <label key={c.number} className="block space-y-1">
            <span className="block text-xs text-muted">#{c.number} · {intervalText(c)}</span>
            <span className="block whitespace-pre-wrap">{c.text}</span>
            <textarea className="ui-input h-auto w-full" rows={2} aria-label={'译文 '+c.number} value={translations[c.number]??''}
              onChange={e => write({...translations,[c.number]:e.target.value})} />
          </label>)}
        </div>
        {!canApply && <p>每条译文需填写 1 至 2000 字，请移除空行与时间轴标记。</p>}
        <div className="flex flex-wrap justify-end gap-2">
          <button className="ui-btn" onClick={() => write(undefined)}>放弃本批译文</button>
          <button className="ui-btn" disabled={!canApply} onClick={() => acceptBatch(true)}>应用并查找未校对段</button>
          <button className="ui-btn ui-btn-primary" disabled={!canApply} onClick={() => acceptBatch(false)}>应用到本次播放</button>
        </div>
      </> : preview ? <>
        <p>本次翻译 {chosen.length} 段 · {preview.route.provider} / {preview.route.model} · {preview.route.site}{preview.route.proxy && ' · 经代理'}</p>
        <QuoteLine quote={preview.quote} limit={preview.prompt.limit} />
        <div className="max-h-[42vh] space-y-2 overflow-auto rounded-lg bg-surface-sunken p-3">
          <p className="whitespace-pre-wrap text-xs text-muted">{preview.prompt.system}</p>
          <p className="whitespace-pre-wrap">{preview.prompt.user}</p>
        </div>
        <label className="flex items-start gap-2"><input type="checkbox" aria-label="授权本次字幕翻译" checked={consent} disabled={busy} onChange={e => agree(e.target.checked)} />
          我有权使用这些原句，允许发送到上述模型，仅用于本次翻译</label>
        <div className="flex flex-wrap justify-end gap-2">
          <button className="ui-btn" onClick={cancel}>{busy?'停止翻译':'撤销预览'}</button>
          <button className="ui-btn ui-btn-primary" disabled={busy || !consent} onClick={() => submit('run')}>{busy?'翻译中…':'确认发送并翻译'}</button>
        </div>
      </> : <>
        <p>可手动填写，或删改后预览。预览会把勾选的文字和定位发送到当前工作台，确认后才把文字和临时序号发给模型。音视频、其他字幕、笔记与试答不会发送。</p>
        <fieldset disabled={busy} className="min-w-0 space-y-2">
          <button className="ui-btn ui-btn-sm" onClick={() => nextBatch(reviewed)}>自动选取未校对批次</button>
          <p className="text-xs text-muted">按播放顺序从选区或整轨开头查找，跳过已校对和本次排除的段落。只选择文字，每批需单独授权。</p>
          <div className="flex flex-wrap items-end gap-2">
            <label>起始段号<input type="number" min={1} max={50000} className="ui-input block w-24" aria-label="翻译起始段号" value={from} onChange={e => start(e.target.value)} /></label>
            <label>结束段号<input type="number" min={1} max={50000} className="ui-input block w-24" aria-label="翻译结束段号" value={to} onChange={e => end(e.target.value)} /></label>
            <label>目标语言<select className="ui-select block" aria-label="翻译目标语言" value={language} onChange={e => target(e.target.value)}>
              {Object.entries(languages).map(([key,name]) => <option key={key} value={key}>{name}</option>)}
            </select></label>
          </div>
          {selected && !selected.cue && <p>已限定在当前选区，共 {initial.length} 段完整字幕。可回到播放器清除选区。</p>}
          {inBounds && <div className="flex flex-wrap gap-2">
            <button className="ui-btn ui-btn-sm" disabled={first===0} onClick={() => {
              start(String(available[Math.max(0,first-30)].number)); end(String(available[first-1].number))
            }}>上一批</button>
            <button className="ui-btn ui-btn-sm" disabled={last===available.length-1} onClick={() => {
              start(String(available[last+1].number)); end(String(available[Math.min(last+30,available.length-1)].number))
            }}>下一批</button>
          </div>}
          {!inBounds && <Notice tone="warn">请按播放顺序填写可见字幕的起止段号，每次最多 30 段。</Notice>}
          <div className="max-h-[42vh] space-y-3 overflow-auto">
            {rows.map(c => <div key={c.number}>
              <label className="flex items-center gap-2 text-xs text-muted">
                <input type="checkbox" aria-label={'翻译第 '+c.number+' 段'} checked={!omitted.has(c.number)} onChange={e => {
                  const next=new Set(omitted)
                  if (e.target.checked) next.delete(c.number)
                  else next.add(c.number)
                  skip(next)
                }} />#{c.number} · {intervalText(c)}
              </label>
              <textarea className="ui-input mt-1 h-auto w-full" rows={2} aria-label={'翻译选文 '+c.number} disabled={omitted.has(c.number)}
                value={changes[c.number]??c.text} onChange={e => edit({...changes,[c.number]:e.target.value})} />
            </div>)}
          </div>
        </fieldset>
        <p className="text-xs text-muted">已选 {chosen.length} 段 · {total} / 4000 字。每段最多 2000 字。修改仅用于这次翻译。</p>
        {!ready && !!chosen.length && <Notice tone="warn">请缩短选文，移除空白段、空行与时间轴标记。</Notice>}
        <div className="flex flex-wrap justify-end gap-2">
          <button className="ui-btn" onClick={close}>{busy?'停止并关闭':'取消翻译'}</button>
          <button className="ui-btn" disabled={busy || !chosen.length} onClick={() => write({...reviewed})}>手动填写译文</button>
          <button className="ui-btn ui-btn-primary" disabled={busy || !ready} onClick={() => submit('preview')}>{busy?'核对中…':'预览翻译请求'}</button>
        </div>
      </>}
    </div>
  </Dialog>
}
