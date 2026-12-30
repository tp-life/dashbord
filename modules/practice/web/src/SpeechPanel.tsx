// 本次转写授权与校对。选段和试听留在浏览器，预览不上传音频。关闭后释放音频与授权，校对字幕只能由用户明确下载或载入。
import { useEffect, useMemo, useRef, useState } from 'react'
import { Dialog, Notice } from './runtime'
import { errText } from './shared'
import { SpeechRequest, useLocalURL } from './SpeechRequest'
import { intervalText, loadTrack, type Interval, type SubtitleTrack } from './mediaTimeline'
import { reviewedTrack, speechAudio, type SpeechAudio, type SpeechLine } from './speechAudio'
import { createCheckpoint, resumeCheckpoint } from './speechCheckpoint'
import type { CaptionContext } from './CaptionTranslation'

type Props = {
  context: CaptionContext; file: File; at: number; bounds: Interval; chosen?: Interval
  replacing: boolean; close: () => void; apply: (track: SubtitleTrack) => void
}
/** SpeechPanel 接收本次文件、播放位置、许可范围、资料上下文及字幕替换回调，返回选段、授权及人工校对界面。
 * 本机步骤与语音请求分别持有取消信号。解码失败仍保留本地字幕入口。
 */
export function SpeechPanel({ context, file, at, bounds, chosen, replacing, close, apply }: Props) {
  const allowed = chosen ?? bounds
  const first = chosen?.start_ms ?? Math.max(bounds.start_ms, Math.min(Math.round(at), bounds.end_ms - 250))
  const [from, start] = useState(String(first))
  const [to, end] = useState(String(Math.min(allowed.end_ms, first + (chosen ? 120000 : 30000))))
  const [audio, prepare] = useState<SpeechAudio>()
  const [status, mark] = useState('')
  const [error, warn] = useState('')
  // 已接受的批次只保留文字和时间。下一段即使断网或服务拒绝，也可以单独下载先前校对好的部分。
  const [completed, setCompleted] = useState(allowed.start_ms)
  const [accepted, keep] = useState<SpeechLine[]>([])
  const [rows, review] = useState<SpeechLine[]>()
  const active = useRef<AbortController | null>(null)
  const clip = useMemo(() => ({ start_ms: Number(from), end_ms: Number(to) }), [from, to])
  const length = clip.end_ms - clip.start_ms
  const earliest = accepted.reduce((time, row) => Math.max(time, row.end_ms), allowed.start_ms)
  const valid = !!from && !!to && Number.isSafeInteger(clip.start_ms) && Number.isSafeInteger(clip.end_ms) &&
    clip.start_ms >= earliest && clip.end_ms <= allowed.end_ms && length >= 250 && length <= 120000
  const previous = useMemo(() => accepted.length ? reviewedTrack(accepted, allowed) : undefined, [accepted, allowed])
  const previousURL = useLocalURL(previous)
  const checkpoint = useMemo(() => createCheckpoint(context.version, completed, accepted), [context.version, completed, accepted])
  const resumeURL = useLocalURL(checkpoint)
  const subtitle = useMemo(() => {
    if (!rows || !reviewedTrack(rows, clip)) return
    return reviewedTrack([...accepted, ...rows], { start_ms: accepted[0]?.start_ms ?? clip.start_ms, end_ms: clip.end_ms })
  }, [accepted, rows, clip])
  const listen = useLocalURL(audio?.wave)
  const download = useLocalURL(subtitle)

  useEffect(() => () => active.current?.abort(), [])

  /** resume 接收续作文件 File，返回 Promise<void>。只恢复已校对字幕与选段，不恢复服务授权，取消和文件错误均保留原选择。 */
  async function resume(input: File) {
    if (active.current || accepted.length || audio) return
    const request = new AbortController()
    active.current = request
    mark('正在核对续作文件'); warn('')
    try {
      const { rows, until } = await resumeCheckpoint(input, context.version, allowed, request.signal)
      if (request.signal.aborted) return
      keep(rows); setCompleted(until)
      start(String(until)); end(String(Math.min(until + 120000, allowed.end_ms)))
    } catch (e) {
      if (!request.signal.aborted) warn(errText(e, '无法恢复转写进度'))
    } finally {
      if (active.current === request) { active.current = null; mark('') }
    }
  }

  /** perform 接收本机提取或载入操作，异步处理文件，无业务返回值。解码及格式错误留在原页，关闭时不交付迟到结果。 */
  async function perform(action: 'extract' | 'use') {
    if (!valid || active.current) return
    const request = new AbortController()
    active.current = request
    const signal = request.signal
    warn('')
    try {
      if (action === 'extract') {
        mark('正在本机提取音频')
        const part = await speechAudio(file, clip, signal)
        if (!signal.aborted) prepare(part)
        return
      }
      if (action === 'use') {
        if (!subtitle) return
        mark('正在核对字幕')
        // 通过与用户重新选取下载文件完全一致的解析和摘要流程，让制卡时保存的字幕定位能够在另一台设备验证。
        const track = await loadTrack(subtitle, signal)
        if (!signal.aborted) { apply(track); close() }
        return
      }
    } catch (e) {
      if (signal.aborted) return
      warn(action === 'extract' ? '当前浏览器无法解码这段音频，请更换选区或直接载入本机字幕。' : errText(e, '请核对字幕内容。'))
    } finally {
      if (active.current === request) { active.current = null; mark('') }
    }
  }

  /** next 无参数，把用户确认的本批追加到内存轨道，丢弃原采样并建议下一段，无网络调用。过短的尾段不再启动新一轮。 */
  function next() {
    if (!rows || !subtitle || active.current || clip.end_ms + 250 > allowed.end_ms) return
    keep([...accepted, ...rows]); setCompleted(clip.end_ms)
    review(undefined); prepare(undefined); warn('')
    start(String(clip.end_ms))
    end(String(Math.min(allowed.end_ms, clip.end_ms + length)))
  }

  /** edit 接收行索引和要修改的时间或文字，更新当前草稿，无返回值。允许暂时不合法的输入，应用前统一核对边界。 */
  function edit(index: number, patch: Partial<SpeechLine>) {
    review(rows?.map((row, i) => i === index ? { ...row, ...patch } : row))
  }
  return <Dialog open wide="xl" mobileFullscreen title="选段转写" onClose={close}>
    <div className="min-w-0 space-y-3 break-words text-sm">
      {error && <Notice tone="warn">{error}</Notice>}
      {!!accepted.length && <div className="flex flex-wrap items-center gap-2">
        <span>本次已保留 {accepted.length} 条字幕。关闭窗口后清除。</span>
        {resumeURL && checkpoint && <a className="ui-btn ui-btn-sm" href={resumeURL} download={checkpoint.name}>下载续作文件</a>}
        <p className="text-xs text-muted">续作文件含已保留的字幕、时间和媒体指纹，请妥善保管。重新选择同一媒体后可接续。</p>
        {previousURL && previous && <a className="ui-btn ui-btn-sm" href={previousURL} download={previous.name}>下载已保留字幕</a>}
      </div>}
      {!audio ? <>
        {!accepted.length && <label className="block text-xs text-muted">从本机续作文件恢复，恢复后仍需逐段试听和授权
          <input type="file" className="mt-1 block w-full" accept=".json" aria-label="恢复转写进度" disabled={!!status}
            onChange={e => {
              const input = e.target.files?.[0]
              e.target.value = ''
              if (input) void resume(input)
            }} />
        </label>}
        <p>可选范围 {intervalText({ ...allowed, start_ms: earliest })}。每次 0.25 至 120 秒。先在本机截取并试听，暂不上传。</p>
        <fieldset disabled={!!status} className="flex flex-wrap gap-2">
          <label>开始毫秒<input className="ui-input block w-36" aria-label="转写开始毫秒" type="number" value={from} onChange={e => start(e.target.value)} /></label>
          <label>结束毫秒<input className="ui-input block w-36" aria-label="转写结束毫秒" type="number" value={to} onChange={e => end(e.target.value)} /></label>
        </fieldset>
        {valid ? <p>{intervalText(clip)} · {length / 1000} 秒</p> : <p>请核对起止毫秒和选区长度。</p>}
        <button className="ui-btn ui-btn-primary" disabled={!valid || !!status} onClick={() => perform('extract')}>提取试听片段</button>
      </> : <>
        <p>{intervalText(clip)} · {length / 1000} 秒 · {(audio.samples.length / 1024).toFixed(1)} KiB</p>
        <audio controls className="w-full" aria-label="试听转写选段" src={listen} />
        {rows ? <>
          <p>校对正文与原件上的绝对毫秒。需要以后回放字幕时，请先下载并保留这份 VTT。</p>
          <div className="max-h-[40vh] space-y-2 overflow-auto">
            {rows.map((row, i) => <div key={i} className="space-y-1 border-t border-hairline pt-2">
              <div className="flex flex-wrap gap-2">
                <span>#{i + 1}</span>
                {(['start_ms', 'end_ms'] as const).map(field => <label key={field}>{field === 'start_ms' ? '开始' : '结束'}
                  <input className="ui-input ml-1 w-28" aria-label={(field === 'start_ms' ? '字幕开始 ' : '字幕结束 ') + (i + 1)}
                    type="number" value={Number.isFinite(row[field]) ? row[field] : ''} onChange={e => edit(i, { [field]: e.target.valueAsNumber })} />
                </label>)}
              </div>
              <textarea rows={2} className="ui-input h-auto w-full" aria-label={'转写正文 ' + (i + 1)} value={row.text} onChange={e => edit(i, { text: e.target.value })} />
            </div>)}
          </div>
          {!subtitle && <Notice tone="warn">请按开始时间排序，避免越界、空行或时间轴标记。每条限 1 至 2000 字，合并后不超过 5 万条和 8 MiB。</Notice>}
          {replacing && <p>载入会替换当前原文，清除对照轨与本次校对译文。不会修改磁盘文件。</p>}
          <div className="flex flex-wrap gap-2">
            {clip.end_ms + 250 <= allowed.end_ms && <button className="ui-btn" disabled={!subtitle || !!status} onClick={next}>保留并选下一段</button>}
            {download && subtitle && <a className="ui-btn" href={download} download={subtitle.name}>{accepted.length ? '下载合并字幕' : '下载校对字幕'}</a>}
            <button className="ui-btn ui-btn-primary" disabled={!subtitle || !!status} onClick={() => perform('use')}>{replacing ? '确认替换原文字幕' : '载入为原文字幕'}</button>
          </div>
        </> : <SpeechRequest audio={audio} scope={context.scope} material={context.material} heads={context.heads}
          version={context.version} clip={clip} review={review} reset={() => { prepare(undefined); warn('') }} />}
      </>}
      {status && <p role="status">{status}…</p>}
      <button className="ui-btn" onClick={close}>{rows || accepted.length ? '关闭并放弃草稿' : '取消转写'}</button>
    </div>
  </Dialog>
}
