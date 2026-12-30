// 整轨处理是本机浏览器任务。用户按轨道授权后可切换页面，每片通过原有来源、预算与考试检查。工作区锁定时清除所有活跃许可。
import { authLostEvent } from '@workbench/shell'
import { api } from './runtime'
import { verifyCheckpoint, discardCheckpoint, saveCheckpoint, type Checkpoint } from './mediaCheckpoint'
import { lockEvent } from './studyWorkspace'
import { encodeSpeech, reviewedTrack, speechAudio, type SpeechLine } from './speechAudio'
import type { Cue, Interval } from './mediaTimeline'
import type { CaptionContext } from './CaptionTranslation'
import { errText } from './shared'

const path = '/api/practice/tutor'
export type BatchRoute = { binding: string; route: { site: string; provider: string; model: string } }
export type BatchSpec = {
  name: string
  source: CaptionContext
  bounds: Interval
  track: string
  cues: Cue[]
  language: string
  purpose: 'speech' | 'caption_translation'
}
type Part = Interval & { cues: Cue[] }
type State = {
  language: string
  model: string
  saved: boolean
  name: string
  scope: string
  purpose: string
  material: string
  done: number
  total: number
  lines: SpeechLine[]
  status: 'running' | 'paused' | 'review' | 'ready'
  error?: string
  ticket?: string
}
type Job = { slot?: Checkpoint; saving?: Promise<void>; state: State; ctl: AbortController; pause: boolean; until: number }
const jobs = new Map<string, Job>()
let revision = 0
/** batchRevision 无参数，返回可订阅的本机任务变更序号，无错误。 */
export function batchRevision() {
  return revision
}
/** visibleBatches 接收当前工作区标识字符串，返回仅用于任务中心的本机进度，不包含字幕或输入。 */
export function visibleBatches(scope: string) {
  return Array.from(jobs.values())
    .filter((j) => j.state.scope === scope)
    .map(({ slot, state: { name, purpose, material, done, total, status, error: reason } }) => ({
      slot: slot?.id,
      name,
      purpose,
      material,
      done,
      total,
      status,
      reason,
    }))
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
    for (let i = 0; i < count; i++)
      parts.push({
        start_ms: spec.bounds.start_ms + Math.floor((i * length) / count),
        end_ms: spec.bounds.start_ms + Math.floor(((i + 1) * length) / count),
        cues: [],
      })
  } else {
    let size = 0
    for (const cue of spec.cues) {
      const length = Array.from(cue.text).length
      if (length > 2000) return []
      let part = parts.at(-1)
      if (!part || part.cues.length >= 30 || size + length > 4000) {
        part = { start_ms: cue.start_ms, end_ms: cue.end_ms, cues: [] }
        parts.push(part)
        size = 0
      }
      part.cues.push(cue)
      part.end_ms = Math.max(part.end_ms, cue.end_ms)
      size += length
    }
  }
  return parts.length <= 2000 ? parts : []
}

/** observeBatch 接收页面刷新函数，返回取消订阅函数，不持有播放器或文件。 */
export function observeBatch(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** batchState 接收本次工作区及版本组合键，返回不可变进度，任务不存在时为空。 */
export function batchState(name: string) {
  return jobs.get(name)?.state
}

/** publish 接收任务及状态增量，更新本次检查点并通知所有视图，无返回值。旧请求取消后即使响应到达也不再发布。 */
function publish(job: Job, patch: Partial<State>) {
  if (jobs.get(job.state.name) !== job) return
  job.state = { ...job.state, ...patch }
  revision++
  listeners.forEach((listener) => listener())
}

/** expire 接收本次执行实例 job 与保留毫秒数 ms。到期只释放同一实例，不影响后来重新授权的任务，无返回值。 */
function expire(job: Job, ms: number) {
  window.setTimeout(() => {
    if (jobs.get(job.state.name) === job) release(job)
  }, ms)
}

/** restoreBatch 接收核对后的输入 spec、本机槽位 slot 及已解密进度 data，注册供页面订阅的恢复状态，无返回值或持久化写入。
 * 只恢复草稿与核账线索，绝不恢复发送权限。丢失应答的分片即使已停止也必须先人工核对。
 */
export function restoreBatch(
  spec: BatchSpec,
  slot: Checkpoint,
  data: {
    done: number
    total: number
    lines: SpeechLine[]
    model: string
    ticket?: string
    expires: number
  },
) {
  if (jobs.has(spec.name) || data.expires <= Date.now()) return
  const { done, total, lines, model, ticket } = data
  const state: State = {
    language: spec.language,
    name: spec.name,
    scope: spec.source.scope,
    purpose: spec.purpose,
    material: spec.source.material,
    done,
    total,
    lines,
    model,
    ticket,
    saved: true,
    status: ticket ? 'review' : done === total ? 'ready' : 'paused',
  }
  const job: Job = { state, slot, ctl: new AbortController(), pause: true, until: 0 }
  jobs.set(spec.name, job)
  publish(job, {})
  expire(job, data.expires - Date.now())
}

/** release 接收本机任务 job，停止正在处理的分片并撤销引用，无返回值。退出或刷新时保留用户主动选择的加密检查点。 */
function release(job: Job) {
  jobs.delete(job.state.name)
  job.ctl.abort()
  if (job.state.status === 'running' && job.state.ticket) {
    void api(path, { method: 'POST', body: JSON.stringify({ action: 'stop', id: job.state.ticket }) }).catch(() => undefined)
  }
  revision++
  listeners.forEach((listener) => listener())
}

/** controlBatch 接收任务名字符串和暂停标志，返回异步控制结果，删除失败由调用方提示。暂停等待当前片完成，取消立即停止，清除未采用结果。停止接口失败仍由服务端回执保留账单。 */
export async function controlBatch(name: string, pause: boolean) {
  const job = jobs.get(name)
  if (!job) return
  if (pause) {
    job.pause = true
    publish(job, { error: '当前片结束后暂停' })
    return
  }
  release(job)
  // 显式清除必须排在已开始的本机提交之后。先释放可阻止在途响应再次保存，版本检查保护其他标签的新进度。
  if (job.slot) {
    await job.saving?.catch(() => undefined)
    await discardCheckpoint(job.slot)
  }
}

/** clearBatches 无参数，离开工作区时停止处理并丢弃内存结果。显式保留的检查点只能在原工作区解锁，无返回值。 */
function clearBatches() {
  for (const job of jobs.values()) release(job)
}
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

/** mediaModel 接收路由预览 route，返回可公开的模型版本组合。排除凭据及进程授权值，无外部错误。 */
export function mediaModel({ route }: BatchRoute) {
  return JSON.stringify([route.provider, route.site, route.model])
}

/** checkReceipt 接收原操作号 ticket、当前任务 spec，返回核账说明。仍在运行、待核对或无法读取时拒绝重做。 */
export async function checkReceipt(ticket: string, spec: BatchSpec) {
  const result = await api<{ state: string }>(path + '?media_receipt=' + encodeURIComponent(ticket) + '&purpose=' + spec.purpose, {
    cache: 'no-store',
    headers: { 'X-Practice-Scope': spec.source.scope },
  })
  if (result.state === 'settled') return '本机已有结算记录，未保存本片结果。重新处理会再次占用预算。'
  if (result.state === 'missing') return '未找到本机回执，请确认上一次请求是否已受理。'
  if (result.state === 'running') throw new Error('上次请求仍在运行，请稍后重新核对。')
  throw new Error('请先在后台任务中心核对这次调用的计费状态，再回来继续。')
}

/** saveProgress 接收本次任务 job、原工作区密钥 key、最新操作号 ticket 或成功片段 lines，返回本机提交信号。
 * 先保证检查点可回读再推进内存进度。空间不足时停在旧检查点，不能向下一个分片发出请求。
 */
async function saveProgress(job: Job, key: CryptoKey | undefined, ticket?: string, lines?: SpeechLine[]) {
  job.ctl.signal.throwIfAborted()
  if (!job.slot) return
  if (!key) throw new Error('本机设备已锁定，请回到原工作区。')
  const { done, total, model, material, purpose, language } = job.state
  job.saving = saveCheckpoint(
    job.slot,
    key,
    { done: done + (lines ? 1 : 0), total, model, ticket, material, purpose, language },
    lines,
  )
  try {
    await job.saving
  } catch {
    throw new Error('未能保存本机进度，请检查可用空间或其他标签中的任务，再刷新核对。')
  }
  job.ctl.signal.throwIfAborted()
}

/** processPart 接收固定任务、分片、绑定标识和执行实例。异步返回完整可校对的临时字幕，内容、身份和模型不匹配时停止。 */
async function processPart(spec: BatchSpec, part: Part, binding: string, job: Job) {
  const { source, language, purpose } = spec
  const signal = job.ctl.signal
  const clip = { start_ms: part.start_ms, end_ms: part.end_ms, version: source.version }
  const audio = purpose === 'speech' ? await speechAudio(source.file, clip, signal) : undefined
  const input = {
    purpose,
    local_batch: binding,
    source: { kind: 'reading', id: source.material, heads: source.heads, reading: { clip } },
    speech: audio ? { digest: audio.digest, language } : undefined,
    captions: audio ? undefined : { language, track: spec.track, cues: part.cues },
  }
  const options = { method: 'POST', headers: { 'X-Practice-Scope': source.scope }, signal }
  signal.throwIfAborted()
  const preview = await api<{ id: string }>(path, { ...options, body: JSON.stringify({ action: 'preview', input }) })
  signal.throwIfAborted()
  // 解码和预览可能耗时很久。授权到期、断网或用户已暂停时，预览本身不能成为继续发送的许可。
  if (job.pause || Date.now() >= job.until || !navigator.onLine) throw new Error('已暂停，请重新核对许可后继续。')
  // 确认前登记操作号。任何不完整响应都保留该编号，必须先核账，不能把未知结果当作未发送。
  await saveProgress(job, source.checkpointKey, preview.id)
  signal.throwIfAborted()
  publish(job, { ticket: preview.id })
  if (job.pause || Date.now() >= job.until || !navigator.onLine) {
    // 此时还没有发送，先清掉已持久化的预览号。清理失败则保留核对提示，防止误把记录视为已完成。
    await saveProgress(job, source.checkpointKey)
    publish(job, { ticket: undefined })
    throw new Error('已暂停，请重新核对许可后继续。')
  }
  const result = await api<{ segments?: SpeechLine[]; lines?: { index: number; text: string }[] }>(
    path + (audio ? '?speech=1' : ''),
    {
      ...options,
      timeoutMs: 100000,
      body: JSON.stringify({
        action: 'run',
        input,
        id: preview.id,
        confirm: true,
        audio: audio ? encodeSpeech(audio.samples) : undefined,
      }),
    },
  )
  signal.throwIfAborted()
  let lines = result.segments ?? []
  if (!audio) {
    const translated = result.lines
    if (translated?.length !== part.cues.length || !translated.every((v, i) => v.index === i + 1))
      throw new Error('译文未与原轨对齐')
    lines = part.cues.map(({ start_ms, end_ms }, i) => ({ start_ms, end_ms, text: translated[i].text }))
  }
  if (!reviewedTrack(lines, clip)) throw new Error('分片未通过时间与正文核对')
  return lines
}

/** startBatch 接收已确认的整轨范围、服务、是否明确重做失败片、已读槽位及是否保留进度，返回异步任务。单工作区串行执行，避免两个浏览器标签同时申请本机模型。 */
export async function startBatch(spec: BatchSpec, route: BatchRoute, retry: boolean, slot?: Checkpoint, keep = false) {
  const previous = jobs.get(spec.name)
  const prior = previous?.state
  if (prior?.status === 'running' || prior?.status === 'ready' || (prior?.status === 'review' && !retry)) return
  const parts = batchParts(spec)
  const model = mediaModel(route)
  if (prior && prior.model !== model) throw new Error('模型已更换，请先采用或清除原草稿，避免混用不同服务的输出。')
  // 新一轮不得沿用过期目录的版本。即使这次选择仅在内存运行，也要防止错过别的标签刚保存的进度。
  const expected = previous?.slot ?? (slot && { id: slot.id })
  const storage = previous ? previous.slot : keep ? expected : undefined
  const job: Job = {
    slot: storage,
    state: {
      language: spec.language,
      model,
      saved: !!storage,
      ticket: prior?.ticket,
      name: spec.name,
      scope: spec.source.scope,
      purpose: spec.purpose,
      material: spec.source.material,
      done: prior?.done ?? 0,
      total: parts.length,
      lines: prior?.lines ?? [],
      status: 'running',
    },
    ctl: new AbortController(),
    pause: false,
    until: Date.now() + 3600000,
  }
  let admitted = false
  jobs.set(spec.name, job)
  publish(job, {})
  try {
    await navigator.locks.request('practice-track-' + spec.source.scope, { ifAvailable: true }, async (lock) => {
      if (!lock) throw new Error('本工作区已有媒体任务，请稍后继续。')
      job.ctl.signal.throwIfAborted()
      if (expected) await verifyCheckpoint(expected)
      job.ctl.signal.throwIfAborted()
      // 即使页面已经核过账，正式重做前也要再查一次，以防另一个标签仍持有未完成的调用。
      if (prior?.ticket) await checkReceipt(prior.ticket, spec)
      if (!prior) await saveProgress(job, spec.source.checkpointKey)
      admitted = true
      while (job.state.done < parts.length) {
        job.ctl.signal.throwIfAborted()
        if (job.pause || Date.now() >= job.until || !navigator.onLine) {
          publish(job, { status: 'paused', error: '已暂停，请重新核对许可后继续。' })
          return
        }
        // 执行前三次握手均由服务端核对同一份路由与预算，不依据旧标签的联网状态自动切换其他服务。
        const lines = await processPart(spec, parts[job.state.done], route.binding, job)
        job.ctl.signal.throwIfAborted()
        await saveProgress(job, spec.source.checkpointKey, undefined, lines)
        job.ctl.signal.throwIfAborted()
        publish(job, { done: job.state.done + 1, lines: job.state.lines.concat(lines), ticket: undefined })
      }
      publish(job, { status: 'ready' })
    })
  } catch (e) {
    // 尚未获得执行权时，不创建一份虚假的暂停任务遮住其他标签已保存的结果。
    if (!admitted && !prior && jobs.get(spec.name) === job) {
      release(job)
      throw e
    }
    publish(job, { status: job.state.ticket ? 'review' : 'paused', error: errText(e, '请求中断，请核对回执。') })
  } finally {
    // 只保留短期校对草稿，超时回收时不影响后续已重新授权的任务。重启不自动重发。
    // 重复尝试获取锁或核账失败不会延长已保存草稿的有效期。
    expire(job, job.slot?.expires === undefined ? 3600000 : Math.max(0, job.slot.expires - Date.now()))
  }
}
