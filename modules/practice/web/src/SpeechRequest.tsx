// 课程、口语和面试共用的一次性语音授权。只在用户确认后封装采样，各项用途分别构造请求，避免录音带入题目、材料或回答。
import { useEffect, useRef, useState } from 'react'
import { api, Notice } from './runtime'
import { errText } from './shared'
import { lockEvent } from './studyWorkspace'
import { encodeSpeech, reviewedTrack, type SpeechAudio, type SpeechLine } from './speechAudio'
import type { Interval } from './mediaTimeline'

type Request = {
  audio: SpeechAudio; scope: string; review: (rows: SpeechLine[]) => void
} & (
  { job: { session: string; turn: number; english?: boolean }; allowed: () => boolean } |
  { job?: undefined; material: string; heads: string[]; version: string; clip: Interval; reset: () => void }
)
type Grant = { id: string; expires: number; prompt: { user: string }; route: { model: string; site: string; proxy: boolean } }
const path = '/api/practice/tutor'
const languages = { '': '自动检测', zh: '中文', en: '英语', ja: '日语', ko: '韩语', de: '德语', es: '西班牙语', fr: '法语', pt: '葡萄牙语', ru: '俄语' }

/** revoke 接收本次许可号或空值，异步停止当前操作，无业务返回。断网由服务端短时许可兜底，不缓存待发请求。 */
function revoke(id?: string) {
  if (id) void api(path, { method: 'POST', timeoutMs: 8000, body: JSON.stringify({ action: 'stop', id }) }).catch(() => undefined)
}

/** useLocalURL 接收本机试听或下载对象，返回仅在挂载期间有效的地址。输入为空时不创建地址，切换时撤销旧文件。 */
export function useLocalURL(file?: Blob) {
  const [binding, bind] = useState<{ file: Blob; url: string }>()
  useEffect(() => {
    if (!file) return
    const url = URL.createObjectURL(file)
    bind({ file, url })
    return () => URL.revokeObjectURL(url)
  }, [file])
  return binding && binding.file === file ? binding.url : undefined
}


/** SpeechRequest 接收当前工作区、试听内容、用途与校对回调，返回目的地确认和发送界面。组件随轮次或文件卸载，未交付的请求立即失效。 */
export function SpeechRequest(props: Request) {
  const { audio, scope, review } = props
  const clip = props.job ? { start_ms: 0, end_ms: audio.samples.byteLength / 32 } : props.clip
  const [language, changeLanguage] = useState<keyof typeof languages>(props.job?.english ? 'en' : '')
  const [grant, preview] = useState<Grant>()
  const [consent, agree] = useState(false)
  const [status, mark] = useState('')
  const [error, warn] = useState('')
  const active = useRef<AbortController | null>(null)
  const ticket = useRef<string | undefined>(undefined)
  /** cancel 无参数，撤销本次操作，清空授权且保留试听和已经交付的校对稿。无返回值，外部已收到的音频不能追回。 */
  function cancel() {
    active.current?.abort()
    active.current = null
    revoke(ticket.current)
    ticket.current = undefined
    preview(undefined); agree(false); mark(''); warn('')
  }

  useEffect(() => {
    /** offline 无参数，仅终止网络操作，断网时仍允许校对或下载，无返回值。 */
    function offline() {
      if (!ticket.current && status !== '正在核对服务') return
      cancel(); warn('已断网，转写请求已停止。重新联网后请先核对账单。')
    }
    window.addEventListener('offline', offline)
    return () => window.removeEventListener('offline', offline)
  }, [status])
  const personal = !!props.job
  useEffect(() => {
    if (!personal) return
    /** suspend 无参数，离开录音页时撤销未用的许可并停止等待，无返回值。请求已发出时无法保证服务商未扣费。 */
    function suspend() {
      if (!active.current && !ticket.current) return
      cancel()
      warn('已停止本轮转写操作。请重新预览，若已经发送请先核对用量。')
    }
    /** hidden 无参数，仅页面隐藏时撤销，回到前台不自动重发音频。无返回值或外部错误。 */
    function hidden() { if (document.hidden) suspend() }
    document.addEventListener('visibilitychange', hidden)
    window.addEventListener('pagehide', suspend)
    return () => {
      document.removeEventListener('visibilitychange', hidden)
      window.removeEventListener('pagehide', suspend)
    }
  }, [personal])
  useEffect(() => () => {
    active.current?.abort()
    revoke(ticket.current)
  }, [])
  useEffect(() => {
    if (!grant) return
    const timer = window.setTimeout(() => {
      if (ticket.current === grant.id) { cancel(); warn('授权已到期，请重新预览。') }
    }, Math.max(0, grant.expires * 1000 - Date.now()))
    return () => clearTimeout(timer)
  }, [grant])

  /** perform 接收用户操作，异步完成单个步骤，无业务返回。仅确认分支序列化音频，预览失败不会重试，鉴权失效立即退出工作区。 */
  async function perform(action: 'preview' | 'run') {
    if (active.current || (props.job && (document.hidden || !props.allowed()))) return
    const request = new AbortController()
    active.current = request
    const signal = request.signal
    warn('')
    try {
      if (!navigator.onLine || !scope) throw new Error('请联网后在原工作区重新预览')
      const speech = { digest: audio.digest, language }
      const input = props.job
        ? { purpose: props.job.english ? 'english_speech' : 'job_speech', speech: { ...speech, [props.job.english ? 'oral' : 'job']: { session: props.job.session, turn: props.job.turn, duration_ms: clip.end_ms } } }
        : { purpose: 'speech', speech, source: { kind: 'reading', id: props.material, heads: props.heads,
          reading: { clip: { ...clip, version: props.version } } } }
      const options = { method: 'POST', signal, headers: { 'X-Practice-Scope': scope } }
      if (action === 'preview') {
        mark('正在核对服务')
        const result = await api<Grant>(path, { ...options, timeoutMs: 12000, body: JSON.stringify({ action, input }) })
        if (signal.aborted || (props.job && !props.allowed())) { revoke(result.id); return }
        ticket.current = result.id
        preview(result)
      } else if (grant && consent && ticket.current === grant.id && Date.now() < grant.expires * 1000) {
        mark('正在转写')
        const result = await api<{ segments: SpeechLine[] }>(path + '?speech=1', { ...options, timeoutMs: 100000,
          body: JSON.stringify({ action, input, confirm: true, id: grant.id, audio: encodeSpeech(audio.samples) }) })
        if (signal.aborted) return
        ticket.current = undefined
        preview(undefined); agree(false)
        if (!Array.isArray(result.segments) || !reviewedTrack(result.segments, clip)) throw new Error('转写时间或内容无效，请先核对用量。')
        if (!props.job || props.allowed()) review(result.segments)
      }
    } catch (e) {
      if (signal.aborted) return
      cancel()
      const code = (e as { status?: number }).status
      if (code === 401 || code === 403) { window.dispatchEvent(new Event(lockEvent)); return }
      warn(errText(e, '操作未完成，请先核对本次调用。'))
    } finally {
      if (active.current === request) { active.current = null; mark('') }
    }
  }


  return <div className="min-w-0 space-y-2 break-words">
    {error && <Notice tone="warn">{error}</Notice>}
    {grant ? <>
          <p>{grant.prompt.user} 语种为{languages[language]}。</p>
          <p>{grant.route.site} · {grant.route.model}{grant.route.proxy && ' · 经代理'}。占用 1 次导师额度，语音费用未知，请按服务商账单核对。</p>
          <label className="flex items-start gap-2"><input type="checkbox" aria-label="授权本次语音转写" disabled={!!status} checked={consent} onChange={e => agree(e.target.checked)} />
            我已核对试听片段并有权将其经工作台发送给上述服务，仅用于本次转写。</label>
          <div className="flex flex-wrap gap-2">
            <button className="ui-btn" onClick={cancel}>{status ? '停止转写' : '撤销转写预览'}</button>
            <button className="ui-btn ui-btn-primary" disabled={!consent || !!status} onClick={() => perform('run')}>确认发送并转写</button>
          </div>
        </> : <>
          {props.job?.english ? <p>只发送本轮英语录音与识别参数，不附加词条、原句或文字作答。</p> : props.job ? <p>预览只核对场次、轮次、时长、摘要和语言。确认后发送本轮试听录音，不附加面试题、简历或文字回答。</p> : <p>预览只向工作台提交资料定位、选段摘要和语言。确认后发送试听音频，不发送视频画面、原文件名或其他字幕。</p>}
          <label>语音语言 <select aria-label="转写语言" className="ui-select" disabled={!!status || props.job?.english} value={language} onChange={e => changeLanguage(e.target.value as keyof typeof languages)}>
            {Object.entries(languages).map(([key, name]) => <option key={key} value={key}>{name}</option>)}
          </select></label>
          <div className="flex flex-wrap gap-2">
            {!props.job && <button className="ui-btn" disabled={!!status} onClick={props.reset}>重新选段</button>}
            <button className="ui-btn ui-btn-primary" disabled={!!status} onClick={() => perform('preview')}>预览转写请求</button>
          </div>
        </>}
    {status && <p role="status">{status}…</p>}
  </div>
}
