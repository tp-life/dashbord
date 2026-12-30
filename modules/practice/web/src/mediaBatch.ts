// 整轨处理是本机浏览器任务。用户按轨道授权后可切换页面，每片通过原有来源、预算与考试检查。工作区锁定时清除所有活跃许可。
import { authLostEvent } from '@workbench/shell'
import { api } from './runtime'
import { lockEvent } from './studyWorkspace'
import { encodeSpeech, reviewedTrack, speechAudio, type SpeechLine } from './speechAudio'
import type { Cue, Interval } from './mediaTimeline'
import type { CaptionContext } from './CaptionTranslation'
import { errText } from './shared'

const path = '/api/practice/tutor'
export type BatchRoute = { binding: string; route: { site: string; provider: string; model: string } }
export type BatchSpec = { name: string; source: CaptionContext; bounds: Interval; track: string; cues: Cue[]; language: string; purpose: 'speech' | 'caption_translation' }
type Part = Interval & { cues: Cue[] }
type State = { name: string; scope: string; purpose: string; material: string; done: number; total: number; lines: SpeechLine[]; status: 'running' | 'paused' | 'review' | 'ready'; error?: string; ticket?: string }
type Job = { state: State; ctl: AbortController; pause: boolean; until: number }
const jobs = new Map<string, Job>()
let revision = 0
/** batchRevision 无参数，返回可订阅的本机任务变更序号，无错误。 */
export function batchRevision() { return revision }
/** visibleBatches 接收当前工作区标识字符串，返回仅用于任务中心的本机进度，不包含字幕或输入。 */
export function visibleBatches(scope: string) {
  return Array.from(jobs.values()).filter(j => j.state.scope === scope).map(({ state: { name, purpose, material, done, total, status } }) =>
    ({ name, purpose, material, done, total, status }))
}
const listeners = new Set<() => void>()

/** batchParts 接收固定轨道及范围，返回时间连续的音频片或按时间排列的完整字幕批次。空范围交给界面禁用，不发请求。 */
export function batchParts(spec: BatchSpec): Part[] {
  const parts: Part[] = []
  if (spec.purpose === 'speech') {
    const end = spec.bounds.end_ms
    // 将余量平均分配，避免最后剩下不足 250 毫秒而导致整轨在末尾无法完成。
    const length = end - spec.bounds.start_ms
    const count = Math.ceil(length / 90000)
    if (length < 250 || count > 2000) return []
    for (let i = 0; i < count; i++) parts.push({ start_ms: spec.bounds.start_ms + Math.floor(i * length / count),
      end_ms: spec.bounds.start_ms + Math.floor((i + 1) * length / count), cues: [] })
  } else {
    let size = 0
    for (const cue of spec.cues) {
      const length = Array.from(cue.text).length
      if (length > 2000) return []
      let part = parts.at(-1)
      if (!part || part.cues.length >= 30 || size + length > 4000) {
        part = { start_ms: cue.start_ms, end_ms: cue.end_ms, cues: [] }
        parts.push(part); size = 0
      }
      part.cues.push(cue); part.end_ms = Math.max(part.end_ms, cue.end_ms); size += length
    }
  }
  return parts
}

/** observeBatch 接收页面刷新函数，返回取消订阅函数，不持有播放器或文件。 */
export function observeBatch(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

/** batchState 接收本次工作区及版本组合键，返回不可变进度，任务不存在时为空。 */
export function batchState(name: string) { return jobs.get(name)?.state }

/** publish 接收任务及状态增量，更新本次检查点并通知所有视图，无返回值。旧请求取消后即使响应到达也不再发布。 */
function publish(job: Job, patch: Partial<State>) {
  if (jobs.get(job.state.name) !== job) return
  job.state = { ...job.state, ...patch }
  revision++
  listeners.forEach(listener => listener())
}

/** controlBatch 接收任务名和是否暂停。暂停等待当前片完成，取消立即停止，清除未采用结果。停止接口失败仍由服务端回执保留账单。 */
export function controlBatch(name: string, pause: boolean) {
  const job = jobs.get(name)
  if (!job) return
  if (pause) { job.pause = true; publish(job, { error: '当前片结束后暂停' }); return }
  jobs.delete(name)
  job.ctl.abort()
  if (job.state.ticket) void api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id: job.state.ticket }) }).catch(() => undefined)
  revision++
  listeners.forEach(listener => listener())
}

/** clearBatches 无参数，离开工作区或会话过期时撤销全部任务。停止失败不允许重发，无返回值。 */
function clearBatches() { for (const name of jobs.keys()) controlBatch(name, false) }
if (typeof window !== 'undefined') {
window.addEventListener(lockEvent, clearBatches)
window.addEventListener(authLostEvent(), clearBatches)
window.addEventListener('pagehide', clearBatches)
window.addEventListener('dashbord:logout', clearBatches)
}

/** localRoute 接收固定范围，仅读取直连的非计费配置。服务不可用时抛错，禁止回退其他模型。 */
export function localRoute(spec: BatchSpec) {
  return api<BatchRoute>(path + '?media=' + spec.purpose, { cache: 'no-store', headers: { 'X-Practice-Scope': spec.source.scope } })
}

/** processPart 接收固定任务、分片、绑定标识和执行实例。异步返回完整可校对的临时字幕，内容、身份和模型不匹配时停止。 */
async function processPart(spec: BatchSpec, part: Part, binding: string, job: Job) {
  const { source, language, purpose } = spec
  const signal = job.ctl.signal
  const clip = { start_ms: part.start_ms, end_ms: part.end_ms, version: source.version }
  const audio = purpose === 'speech' ? await speechAudio(source.file, clip, signal) : undefined
  const input = { purpose, local_batch: binding, source: { kind: 'reading', id: source.material, heads: source.heads, reading: { clip } },
    speech: audio ? { digest: audio.digest, language } : undefined,
    captions: audio ? undefined : { language, track: spec.track, cues: part.cues } }
  const options = { method: 'POST', headers: { 'X-Practice-Scope': source.scope }, signal }
  signal.throwIfAborted()
  const preview = await api<{ id: string }>(path, { ...options, body: JSON.stringify({ action: 'preview', input }) })
  signal.throwIfAborted()
  // 确认前登记操作号。任何不完整响应都保留该编号，必须先核账，不能把未知结果当作未发送。
  publish(job, { ticket: preview.id })
  const result = await api<{ segments?: SpeechLine[]; lines?: { index: number; text: string }[] }>(path + (audio ? '?speech=1' : ''), {
    ...options, timeoutMs: 100000, body: JSON.stringify({ action: 'run', input, id: preview.id, confirm: true, audio: audio ? encodeSpeech(audio.samples) : undefined }),
  })
  signal.throwIfAborted()
  let lines = result.segments ?? []
  if (!audio) {
    const translated = result.lines
    if (translated?.length !== part.cues.length || !translated.every((v, i) => v.index === i + 1)) throw new Error('译文未与原轨对齐')
    lines = part.cues.map(({ start_ms, end_ms }, i) => ({ start_ms, end_ms, text: translated[i].text }))
  }
  if (!reviewedTrack(lines, clip)) throw new Error('分片未通过时间与正文核对')
  return lines
}

/** startBatch 接收已确认的整轨范围、服务及是否明确重做失败片，返回异步任务。单工作区串行执行，避免两个浏览器标签同时申请本机模型。 */
export async function startBatch(spec: BatchSpec, route: BatchRoute, retry: boolean) {
  const prior = batchState(spec.name)
  if (prior?.status === 'running' || prior?.status === 'ready' || (prior?.status === 'review' && !retry)) return
  const parts = batchParts(spec)
  const job: Job = { state: { name: spec.name, scope: spec.source.scope, purpose: spec.purpose, material: spec.source.material, done: prior?.done ?? 0, total: parts.length, lines: prior?.lines ?? [], status: 'running' },
    ctl: new AbortController(), pause: false, until: Date.now() + 3600000 }
  jobs.set(spec.name, job); publish(job, {})
  try {
    await navigator.locks.request('practice-track-' + spec.source.scope, { ifAvailable: true }, async lock => {
      if (!lock) throw new Error('本工作区已有媒体任务，请稍后继续。')
      while (job.state.done < parts.length) {
        if (job.pause || Date.now() >= job.until || !navigator.onLine) {
          publish(job, { status: 'paused', error: '已暂停，请重新核对许可后继续。' }); return
        }
        // 执行前三次握手均由服务端核对同一份路由与预算，不依据旧标签的联网状态自动切换其他服务。
        const lines = await processPart(spec, parts[job.state.done], route.binding, job)
        job.ctl.signal.throwIfAborted()
        publish(job, { done: job.state.done + 1, lines: job.state.lines.concat(lines), ticket: undefined })
      }
      publish(job, { status: 'ready' })
    })
  } catch (e) {
    publish(job, { status: job.state.ticket ? 'review' : 'paused', error: errText(e, '请求中断，请核对回执。') })
  } finally {
    // 只保留短期校对草稿，超时回收时不影响后续已重新授权的任务。重启不自动重发。
    window.setTimeout(() => { if (jobs.get(spec.name) === job) controlBatch(spec.name, false) }, 3600000)
  }
}
