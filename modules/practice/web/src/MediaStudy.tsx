// 本机媒体学习与引用回放。输入是本次显式选择的文件，关闭、换源或工作区撤权会停止播放并撤销对象地址。
// 仅明确提交的停点、目录、手写笔记及片段定位进入已有资料修订。整轨续作仅按次选择本机加密保存，其余播放、听写与字幕草稿不写入历史。
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText, newID } from './shared'
import { MediaCache } from './MediaCache'
import { lockEvent, type StudyIdentity } from './studyWorkspace'
import { MaterialCard } from './MaterialCard'
import type { Item } from './materials'
import { MediaFrame } from './MediaFrame'
import { MediaChapterNav } from './MediaChapterNav'
import { MediaOutlineEditor } from './MediaOutlineEditor'
import { chapterClip, withChapter } from './mediaChapters'
import { MediaQuiz } from './MediaQuiz'
import { MediaCaptions } from './MediaCaptions'
import { useMediaPlayback } from './mediaPlayback'
import { clockText, fileVersion, intervalText, type Cue, type MediaClip, type PlaybackPoint } from './mediaTimeline'

type Access = { input: File; url: string; version: string; audio: boolean }
type Props = { owner?: StudyIdentity; item: Item; scope: string; fixed?: MediaClip; reload?: () => void }

/** MediaStudy 接收已核对的资料、工作区、可选只读片段和刷新回调，返回按次启动入口。出处更换时旧播放器卸载，不在另一份资料重用许可。 */
export function MediaStudy(props: Props) {
  const [open, show] = useState(false)
  const { item, scope, fixed } = props
  const key = JSON.stringify([scope, item.material, item.value.source, fixed])
  return <>
    <button type="button" className="ui-btn ui-btn-sm" disabled={!scope} onClick={() => show(true)}>
      {fixed ? '回放引用片段' : item.value.progress.point ? '继续音视频学习' : '音视频学习'}
    </button>
    {open && scope && <MediaRoom {...props} key={key} close={() => show(false)} />}
  </>
}

/** 专注面板只允许手动追加时间定位。当前可见性和禁用标记仅控制本次交互，不写入媒体或学习偏好。 */
type InlineStudy = { resume?: { version: string; at: number }; pin: (version: string, at: number) => void; visible: boolean; disabled: boolean; append: (text: string) => boolean }

/** MediaRoom 接收资料、授权范围、引用、关闭回调及可选专注面板配置，返回一次性媒体学习弹窗或内嵌播放器。文件不兼容或原件变化时只显示错误，不退回在线链接。 */
export function MediaRoom({ owner, item, scope, fixed, reload, close, inline }: Props & { close: () => void; inline?: InlineStudy }) {
  const { source, progress, outline } = item.value
  const [frame, setFrame] = useState<{ video: HTMLVideoElement; at: number }>()
  const [panel, openPanel] = useState<'speech' | 'translation'>()
  const [editing, showEditor] = useState(false)
  const [cues, setCues] = useState<Cue[]>([])
  const [file, allow] = useState<Access>()
  const [loading, percent] = useState<number>()
  const [error, warn] = useState('')
  const [message, tell] = useState('')
  const [saving, wait] = useState(false)
  // 仅对本次授权的原件有效。关闭或换源即清除授权，偏好不持久化，也不传播到其他设备。
  const [remember, setRemember] = useState(false)
  const consumed = useRef<{ at: number } | undefined>(undefined)
  const [point, setPoint] = useState(progress.point)
  const [note, edit] = useState(point?.note ?? '')
  const [chosen, select] = useState<MediaClip>()
  const [quiz, test] = useState<MediaClip>()
  const [draft, compose] = useState<{ item: Item; clip: MediaClip }>()
  const control = useMediaPlayback(warn, fixed ? undefined : outline?.chapters)
  const { player, limit, ms } = control
  // 收起专注资料时暂停原件，保留本次已选文件和草稿。用户再次展开后自行决定是否播放。
  useEffect(() => {
    if (inline && !inline.visible) player.current?.pause()
  }, [inline?.visible, player])
  const pending = useRef<AbortController | null>(null)
  const receipt = useRef({ body: '', id: '' })
  const writing = useRef(false)
  const blob = useRef('')
  const stale = !fixed && (point?.version !== progress.point?.version || point?.at_ms !== progress.point?.at_ms || point?.note !== progress.point?.note)
  // 引用、改标签等修订会重复前一次进度，仅对同一原件、同一毫秒与相同笔记去重。旧版只保留在资料历史。
  const history = useMemo(() => {
    const notes = new Map<string, PlaybackPoint>()
    if (file && limit && !fixed) {
      for (const r of item.history) {
        const p = r.value.progress.point
        if (p?.note && p.version === file.version && p.at_ms >= limit.start_ms && p.at_ms <= limit.end_ms) {
          notes.set(JSON.stringify([p.at_ms, p.note]), p)
        }
      }
    }
    return [...notes.values()].sort((a,b) => a.at_ms - b.at_ms)
  }, [item.history, file, limit, fixed])
  const range = fixed ?? source
  const expected = fixed?.version ?? progress.point?.version ?? outline?.version ?? inline?.resume?.version

  /** bindPlayer 接收媒体节点或卸载信号，返回空。路由切换时引用会先于清理函数置空，必须在解绑时主动停止旧节点的音轨。 */
  const bindPlayer = useCallback((node: HTMLMediaElement | null) => {
    if (player.current && player.current !== node) player.current.pause()
    player.current = node
  }, [player])

  /** release 无参数，中断在途读取、停止解码并撤销地址，无返回值。可重复调用，先移除资源再释放，避免浏览器继续读取未授权内容。 */
  function release() {
    pending.current?.abort()
    if (player.current) {
      player.current.pause()
      player.current.removeAttribute('src')
      player.current.load()
    }
    if (blob.current) URL.revokeObjectURL(blob.current)
    blob.current = ''
  }
  /** clear 无参数，清除当前授权和依附的片段，不删除已保存笔记。可在文件读取中调用，无外部错误。 */
  function clear() {
    release(); control.reset(); setRemember(false); setFrame(undefined); openPanel(undefined); showEditor(false); setCues([]); percent(undefined); allow(undefined); select(undefined); compose(undefined); test(undefined); tell('')
  }
  useEffect(() => {
    /** revoke 无参数，工作区失效时关闭整个会话，无返回值。迟到的本地文件读取不能重新挂载播放器。 */
    function revoke() { release(); close() }
    window.addEventListener(lockEvent, revoke)
    window.addEventListener('dashbord:logout', revoke)
    window.addEventListener('pagehide', revoke)
    window.addEventListener('hashchange', revoke)
    return () => {
      release()
      window.removeEventListener(lockEvent, revoke)
      window.removeEventListener('dashbord:logout', revoke)
      window.removeEventListener('pagehide', revoke)
      window.removeEventListener('hashchange', revoke)
    }
  }, [])

  useEffect(() => {
    // 同步可能在播放或摘要计算期间改变个人位置。版本不同立即收回对象地址，不能用旧文件提交新版位置。
    if (file && expected && expected !== file.version) {
      clear()
      warn('资料所用文件版本已变化，请重新核对原件')
    }
  }, [expected, file])

  /** authorize 接收用户刚选择的音视频文件，异步读取版本并创建临时地址。换源或退出后丢弃旧结果，错误不回显文件路径。 */
  async function authorize(input: File) {
    clear(); warn('')
    if (input.type && !/^(audio|video)\//.test(input.type)) { warn('请选择浏览器可播放的音频或视频文件'); return }
    const request = new AbortController()
    pending.current = request
    percent(0)
    try {
      const version = await fileVersion(input, request.signal, percent)
      if (request.signal.aborted) return
      if (expected && version !== expected) {
        warn('文件版本不一致，已停止加载。请选择保存时的原件。')
        return
      }
      blob.current = URL.createObjectURL(input)
      allow({ input, version, url: blob.current, audio: input.type.startsWith('audio/') || (!input.type && ['audio','podcast'].includes(source.format)) })
    } catch {
      if (!request.signal.aborted) warn('本机无法读取文件，请在本机或 HTTPS 页面重新选择可用文件')
    } finally { if (!request.signal.aborted) percent(undefined) }
  }

  /** ready 无参数，按资料范围初始化，回看卡片时只恢复卡片原片段。时间越界拒绝播放，不把目标悄悄转到结尾。 */
  function ready() {
    // 已保存章节必须完整落在实际时长内。卡片回放只验证其原有片段，不受后来其他章节修订影响。
    if (!fixed && outline && outline.chapters.some(r => r.end_ms > Math.round((player.current?.duration ?? 0)*1000))) {
      clear(); warn('已保存的章节超出文件时长，请核对原件或在资料编辑器清除目录')
      return
    }
    // 仅在用户按会话停点进入、且重新选取的原件指纹一致时跳转。换版后不得把旧毫秒套用到新文件。
    if (inline?.resume && inline.resume.version !== file?.version) {
      clear(); warn('文件与本次专注停点不符，请重新选择原件')
      return
    }
    if (!control.setup(range, fixed?.start_ms ?? inline?.resume?.at ?? progress.point?.at_ms)) {
      clear(); warn('原件时长不足或无法定位，请核对登记的起止毫秒和文件版本')
    }
  }

  /** position 无参数，返回本机播放器的实际毫秒位置。只用显示值兜底，避免界面节流造成片段边界或暂停时间偏差。 */
  function position() {
    const current = player.current?.currentTime
    return current === undefined ? ms : Math.round(current * 1000)
  }

  /** mark 接收起点或终点，设置手动片段，无返回值。手动改动任一边界都会解除单句身份，避免把多句误标为一条字幕。 */
  function mark(start: boolean) {
    if (!file || !limit) return
    const at = position()
    const from = start ? at : chosen?.start_ms ?? limit.start_ms
    const to = start ? (chosen && chosen.end_ms > at ? chosen.end_ms : limit.end_ms) : at
    if (to <= from || from < limit.start_ms || to > limit.end_ms) { warn('结束位置须晚于起点，并落在资料范围内'); return }
    warn(''); control.cancelSegment()
    select({ version: file.version, start_ms: from, end_ms: to })
  }

  /** savePoint 接收可选的自然播放终点毫秒，异步提交停点，只有手动保存才包含输入框的笔记。保留原有续学说明和已学完状态。
   * 只有手动确认或用户授权的本次连续播放到达边界时才提交，拖动不写库。丢失响应且输入不变时复用操作号，并发变化由资料事务拒绝。
   */
  async function savePoint(boundary?: number) {
    if (!file || !limit || stale || writing.current || !reload) return
    // 回放已保存的章节无需再写同一停点，更不能清空原位置的笔记。手动提交才冻结当前位置。
    if (boundary !== undefined && point?.version === file.version && point.at_ms === boundary) return
    if (boundary === undefined) player.current?.pause()
    writing.current = true
    wait(true); warn(''); tell('')
    const saved = { version: file.version, at_ms: boundary ?? position(), note: boundary === undefined ? note.trim() || undefined : undefined }
    const value = { ...item.value, progress: { ...progress, state: progress.state === 'new' ? 'reading' : progress.state, point: saved } }
    const data = { material: item.material, parents: item.heads, value }
    const body = JSON.stringify(data)
    try {
      if (receipt.current.body !== body) receipt.current = { body, id: newID() }
      await api('/api/practice/materials', { method: 'POST', timeoutMs: 12000, headers: { 'X-Practice-Scope': scope },
        body: JSON.stringify({ ...data, id: receipt.current.id }) })
      // 原笔记仍在原来的历史时间上。已改过的输入留在本地草稿，未经用户手动确认绝不附到新的时间。
      if (boundary !== undefined && point?.note && point.note === note) edit('')
      setPoint(saved)
      tell((boundary === undefined ? '已保存停点 ' : '已保存观看进度 ') + clockText(saved.at_ms))
    } catch (e) {
      if ((e as { status?: number })?.status === 403) { release(); close(); return }
      warn(errText(e, '保存失败，请核对最新位置后重试'))
    } finally { writing.current = false; wait(false); reload() }
  }

  useEffect(() => {
    const event = control.arrival
    if (!event || consumed.current === event) return
    // 先消费再核对许可，防止事后勾选、网络重试或另一台设备刷新时把已经过去的边界重新提交。
    consumed.current = event
    if (!fixed && remember && !editing && !panel && !draft && !quiz && !frame) void savePoint(event.at)
  }, [control.arrival])

  // 选区与目录分开维护。同步校时后不能用旧选区冒充新版整章，仍可保留用户选定的绝对时间。
  const selected = fixed ?? (chosen && withChapter(chosen, outline))
  const wholeChapter = !!selected?.chapter && !!outline?.chapters.some(c => c.id === selected.chapter &&
    c.start_ms === selected.start_ms && c.end_ms === selected.end_ms && !selected.track)
  const Tag = file?.audio ? 'audio' : 'video'
  // 在沉浸层内部直接渲染，避免新弹窗被顶层面板遮挡。两处共用同一授权、版本校验、范围检查和停点提交逻辑。
  const body = (
    <div className="min-w-0 space-y-3 break-words text-sm">
      <p className="font-medium">{item.value.title} {source.edition}</p>
      <p className="text-xs text-muted">文件只在本机播放，关闭后需重新选择或核验已保存的本机附件。保存章节、停点或制卡会同步时间与版本指纹。{inline ? '专注中只使用本机字幕，转写、自测和制卡请在资料库打开。' : '转写和翻译分别授权。只有确认转写才会上传试听选段。'}</p>
      {fixed && <p>原片段 · {intervalText(fixed)}{fixed.cue && ' · 字幕第 ' + fixed.cue + ' 段'}</p>}
      {!fixed && progress.point && <p>上次停点 · {clockText(progress.point.at_ms)} {progress.point.note}</p>}
      <div className="flex flex-wrap items-center gap-2">
        <label className="ui-btn cursor-pointer focus-within:outline">
          {file ? '更换本机文件' : '选择本机音视频'}
          <input type="file" aria-label="本机音视频" accept="audio/*,video/*" className="sr-only" disabled={saving} onChange={e => {
            const input = e.target.files?.[0]
            e.target.value = ''
            if (input) void authorize(input)
          }} />
        </label>
        {loading !== undefined && <span role="status">正在核对版本 {loading}%</span>}
        {(file || loading !== undefined) && <button type="button" className="ui-btn" disabled={saving} onClick={clear}>停止并释放文件</button>}
      </div>
      {owner && owner.scope === scope && !inline && !fixed && <MediaCache key={scope + item.material} owner={owner} material={item.material} file={file} open={authorize} />}
      {error && <Notice tone="warn">{error}</Notice>}
      {file && <div className={inline ? "min-w-0 space-y-3" : "grid min-w-0 items-start gap-4 sm:grid-cols-2"}>
        <div className="min-w-0 space-y-3">
          <Tag key={file.url} ref={bindPlayer} className={file.audio ? 'w-full' : 'max-h-[36vh] w-full rounded-lg bg-black'} controls
            src={file.url} preload="metadata" playsInline {...control.events} onLoadedMetadata={ready} onError={e => {
              if (e.currentTarget.getAttribute('src') !== blob.current) return
              clear(); warn('文件无法解码或读取权限已失效，请重新选择浏览器支持的文件')
            }} />
          {limit && <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-mono text-xs">{clockText(ms)} / {clockText(limit.end_ms)}</span>
              <select className="ui-select" aria-label="播放倍速" value={control.speed} onChange={e => control.rate(Number(e.target.value))}>
                {[0.5,0.75,1,1.25,1.5,2].map(rate => <option key={rate} value={rate}>{rate} 倍速</option>)}
              </select>
            </div>
            {!fixed && <MediaChapterNav rows={outline?.chapters ?? []} at={ms} ended={control.finished} disabled={saving || stale}
              edit={inline ? undefined : () => { player.current?.pause(); showEditor(true) }}
              play={(row,repeat) => {
                const clip = chapterClip(row,file.version)
                if (control.seek(row.start_ms,clip,repeat,true)) select(clip)
              }}
              quiz={inline ? undefined : row => { player.current?.pause(); test(chapterClip(row,file.version)) }} />}
            {!fixed && <div className="flex flex-wrap gap-2">
              <button className="ui-btn ui-btn-sm" onClick={() => mark(true)}>设为起点</button>
              <button className="ui-btn ui-btn-sm" onClick={() => mark(false)}>设为终点</button>
              {inline ? <button className="ui-btn ui-btn-sm" disabled={inline.disabled || saving} onClick={() => {
                // 标疑只写题名和用户确认的时间，原始字幕、文件路径及播放地址不能进入专注笔记或导师上下文。
                player.current?.pause()
                inline.append('【待核对】' + item.value.title + ' · ' + clockText(position()) + ' · ')
              }}>标疑当前时间</button> : <button className="ui-btn ui-btn-sm" disabled={stale || saving} onClick={() => {
                player.current?.pause()
                test(selected ?? { version: file.version, start_ms: limit.start_ms, end_ms: limit.end_ms })
              }}>{chosen ? '片段自测' : '整段自测'}</button>}
              {!inline && !file.audio && <button className="ui-btn ui-btn-sm" onClick={() => {
                // 停在申请时刻，确认前不创建画布、不读取像素。片段回看窗口只允许原有的回放操作。
                const video = player.current
                if (!(video instanceof HTMLVideoElement)) return
                video.pause()
                setFrame({ video, at: position() })
              }}>截取画面</button>}
              {inline && <button className="ui-btn ui-btn-sm" disabled={inline.disabled || saving || !limit} onClick={() => inline.pin(file.version, position())}>记住本次专注时间</button>}
              {progress.point && <button className="ui-btn ui-btn-sm" onClick={() => control.seek(progress.point!.at_ms)}>回到停点</button>}
            </div>}
            {selected && <div className="space-y-2 rounded-lg border border-hairline p-2">
              <p className="text-xs tabular-nums">{intervalText(selected)}{selected.cue && ' · 字幕第 ' + selected.cue + ' 段'}</p>
              <div className="flex flex-wrap gap-2">
                <button className="ui-btn ui-btn-sm" onClick={() => control.seek(selected.start_ms, selected, false, wholeChapter)}>播放片段</button>
                <button className="ui-btn ui-btn-sm" aria-pressed={control.loop} onClick={() => control.loop ? control.cancelSegment() : control.seek(selected.start_ms, selected, true)}>{control.loop ? '取消循环' : '循环片段'}</button>
                {!fixed && !inline && <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={saving || stale} onClick={() => {
                  player.current?.pause(); compose({ item, clip: selected })
                }}>从片段制卡</button>}
              </div>
            </div>}
            {!fixed && <>
              {!!history.length && <details className="rounded-lg border border-hairline p-2">
                <summary className="cursor-pointer text-xs">按时间回看笔记 · {history.length}</summary>
                <div className="max-h-40 overflow-y-auto">
                  {history.map(p => <button key={JSON.stringify([p.at_ms, p.note])} className="block min-h-11 w-full break-words border-b border-hairline py-2 text-left text-xs" onClick={() => {
                    player.current?.pause(); control.seek(p.at_ms)
                  }}><span className="font-mono text-primary">{clockText(p.at_ms)}</span> {p.note}</button>)}
                </div>
              </details>}
              <label className="block space-y-1">{inline ? '课程停点笔记' : '停点笔记'}
                <textarea className="ui-input h-auto w-full" aria-label={inline ? '课程停点笔记' : '停点笔记'} maxLength={500} rows={2} disabled={saving} value={note}
                  onChange={e => { edit(e.target.value); tell('') }} placeholder="选填，保留上次笔记或写下这次的想法" />
              </label>
              {stale && !saving && <Notice tone="warn">个人停点已变化，请先核对。
                <button className="ui-btn ui-btn-sm" onClick={() => { setPoint(progress.point); edit(progress.point?.note ?? ''); tell(''); control.seek(progress.point?.at_ms ?? limit.start_ms) }}>采用最新停点和笔记</button>
              </Notice>}
              <label className="flex items-start gap-2 text-xs text-muted">
                <input type="checkbox" disabled={stale || saving} checked={remember} onChange={e => setRemember(e.target.checked)} />
                本次播到章末或课程末尾时保存观看进度，笔记仍需手动保存
              </label>
              <button className="ui-btn" disabled={saving || stale} onClick={() => savePoint()}>{saving ? '正在保存…' : '保存当前停点'}</button>
              {message && <p role="status" className="text-primary">{message}</p>}
            </>}
          </>}
        </div>
        {limit && <MediaCaptions at={ms} bounds={limit} fixed={fixed} chosen={selected} original={fixed ? undefined : setCues}
          context={fixed || inline ? undefined : { material:item.material, heads:item.heads, scope, version:file.version, panel, file:file.input, checkpointKey:owner?.scope === scope ? owner.key : undefined,
            toggle:open => {
              if (open) player.current?.pause()
              openPanel(open)
            } }}
          clear={() => { control.cancelSegment(); select(undefined) }}
          choose={(cue, track, repeat) => {
            const clip = { version: file.version, track, cue: cue.number, start_ms: cue.start_ms, end_ms: cue.end_ms }
            if (control.seek(cue.start_ms, clip, repeat) && !fixed) select(clip)
          }} />}
      </div>}
    </div>
  )
  if (inline) return <section aria-label="专注音视频" className="min-w-0 space-y-2">
    <button type="button" className="ui-btn ui-btn-sm" disabled={saving} onClick={close}>关闭课程</button>
    {body}
  </section>
  return <>
    <Dialog open wide="xl" mobileFullscreen title={fixed ? '回放卡片片段' : '音视频学习'} onClose={() => { if (!saving && !draft && !quiz && !editing && !panel && !frame) close() }}>
      {body}
    </Dialog>
    {frame && file && limit && <MediaFrame {...frame} url={file.url} bounds={limit} close={() => setFrame(undefined)} />}
    {editing && file && limit && reload && <MediaOutlineEditor item={item} scope={scope} file={file.input} version={file.version}
      bounds={limit} cues={cues} selection={chosen} close={() => showEditor(false)} reload={reload} />}
    {quiz && <MediaQuiz item={item} clip={quiz} scope={scope} close={() => test(undefined)} />}
    {draft && reload && <MaterialCard initial={draft.item} live={item} scope={scope} seed={{ question: '怎样用自己的话解释这段内容？', clip: draft.clip }}
      close={() => compose(undefined)} reload={reload} />}
  </>
}
