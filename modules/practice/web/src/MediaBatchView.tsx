// 整轨处理与逐片处理分开授权。只展示当前工作区、资料、范围、版本、语言和用途对应的进度，不自动覆盖原轨或人工校对。
import { useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { localKey } from './localCopy'
import { lockEvent } from './studyWorkspace'
import { canCheckpoint, checkpointID, listCheckpoints, discardCheckpoint, readCheckpoint, type Checkpoint } from './mediaCheckpoint'
import {
  checkReceipt,
  mediaModel,
  restoreBatch,
  batchParts,
  batchRevision,
  batchState,
  controlBatch,
  localRoute,
  observeBatch,
  startBatch,
  visibleBatches,
  type BatchRoute,
  type BatchSpec,
} from './mediaBatch'
import { reviewedTrack } from './speechAudio'
import { intervalText, loadTrack, type Cue, type Interval, type SubtitleTrack } from './mediaTimeline'
import type { CaptionContext } from './CaptionTranslation'
import { errText } from './shared'
import { api, Notice } from './runtime'

type Props = {
  source: CaptionContext
  bounds: Interval
  track?: SubtitleTrack
  cues: Cue[]
  replace: (v: SubtitleTrack) => void
  translate: (v: SubtitleTrack) => void
}
const labels = { running: '处理中', paused: '已暂停', review: '待核对', ready: '已生成草稿' }

/** MediaBatchList 接收本机工作区标识，返回只读进度与停止入口。采用结果时必须回到同一资料和版本。 */
export function MediaBatchList({ scope }: { scope: string }) {
  useSyncExternalStore(observeBatch, batchRevision)
  const [error, warn] = useState('')
  const current = visibleBatches(scope)
  return (
    <>
      {error && <Notice tone="warn">{error}</Notice>}
      <SavedTasks key={scope} scope={scope} active={current.map((j) => j.slot)} />
      {current.map((j) => (
        <div key={j.name} className="space-y-2 text-sm">
          <p>
            {j.purpose === 'speech' ? '整轨转写' : '自动翻译'} · {j.material.slice(0, 8)} · {labels[j.status]} · {j.done}/{j.total}{' '}
            · 按本人确认不计费 · 剩余 {j.total - j.done} 片 · 回到原资料核对草稿
          </p>
          {j.reason && <p>{j.reason}</p>}
          {j.status === 'running' && (
            <button className="ui-btn ui-btn-sm" onClick={() => controlBatch(j.name, true)}>
              暂停
            </button>
          )}
          <button
            className="ui-btn ui-btn-sm"
            onClick={() => {
              warn('')
              void controlBatch(j.name, false).catch(() => warn('任务已停止，未能删除本机进度，请回到原资料核对。'))
            }}
          >
            取消并清除
          </button>
        </div>
      ))}
    </>
  )
}

/** SavedTasks 接收工作区 scope 和当前标签已挂载的任务编号 active，返回本机续作清单。主动打开时才取设备保护密钥，失败不展示旧列表。 */
function SavedTasks({ scope, active }: { scope: string; active: (string | undefined)[] }) {
  const [list, update] = useState<Awaited<ReturnType<typeof listCheckpoints>>>()
  const [error, warn] = useState('')
  const [busy, wait] = useState(false)
  const [rev, refresh] = useState(0)
  useEffect(() => {
    if (!rev) return
    const ctl = new AbortController()
    /** lock 无参数，注销、设备锁定与离开页面时淘汰在途目录，无返回值或存储写入。 */
    function lock() {
      ctl.abort()
      update(undefined)
      wait(false)
    }
    /** read 无参数，返回目录读取任务。先核对当前账号，再仅解锁本机索引，禁止跨设备恢复授权。 */
    async function read() {
      update(undefined)
      warn('')
      wait(true)
      try {
        const identity = await api<{ scope: string; key: string }>('/api/practice/offline-access?prepare=1', {
          cache: 'no-store',
          signal: ctl.signal,
          headers: { 'X-Practice-Scope': scope },
        })
        if (identity.scope !== scope) throw new Error('请回到原工作区。')
        const rows = await listCheckpoints(await localKey(identity.key))
        if (!ctl.signal.aborted) update(rows)
      } catch {
        if (!ctl.signal.aborted) warn('暂时无法核对本机进度。')
      } finally {
        if (!ctl.signal.aborted) wait(false)
      }
    }
    window.addEventListener(lockEvent, lock)
    window.addEventListener('dashbord:logout', lock)
    void read()
    return () => {
      ctl.abort()
      window.removeEventListener(lockEvent, lock)
      window.removeEventListener('dashbord:logout', lock)
    }
  }, [scope, rev])
  /** clear 接收目录中的版本槽位 slot，返回清理任务。另一个标签运行时拒绝删除，过期选择不得删除更新后的密文。 */
  async function clear(slot: Checkpoint) {
    wait(true)
    warn('')
    try {
      await navigator.locks.request('practice-track-' + scope, { ifAvailable: true }, async (lock) => {
        if (!lock) throw new Error('本工作区正在处理媒体，请先暂停。')
        await discardCheckpoint(slot)
      })
      refresh((n) => n + 1)
    } catch (e) {
      warn(errText(e, '清理失败，请刷新核对。'))
    } finally {
      wait(false)
    }
  }
  const saved = list?.filter((j) => !active.includes(j.slot.id) && j.expires > Date.now())
  if (!navigator.locks || !canCheckpoint()) return null
  return (
    <div className="space-y-2 text-sm">
      <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => refresh((n) => n + 1)}>
        查看本机媒体续作
      </button>
      {error && <Notice tone="warn">{error}</Notice>}
      {saved && !saved.length && <p>没有其他可恢复的本机进度。</p>}
      {saved?.map((j) => (
        <div key={j.slot.id} className="rounded-lg border border-hairline p-2">
          <p>
            {j.purpose === 'speech' ? '整轨转写' : '自动翻译 · ' + j.language} · {j.material.slice(0, 8)} · {j.done}/{j.total} ·{' '}
            {j.pending ? '待核账' : j.done === j.total ? '待校对' : '已暂停'} · {new Date(j.expires).toLocaleTimeString()} 到期
          </p>
          <a href="#practice/materials" className="mr-3 text-primary">
            回到资料，重选原文件和字幕
          </a>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => clear(j.slot)}>
            清除此进度和草稿
          </button>
        </div>
      ))}
    </div>
  )
}

/** MediaBatchView 接收完整播放器范围与轨道回调，返回按用途、语言和时间范围划分的任务控件。浏览器不支持互斥锁时只保留手动入口。 */
export function MediaBatchView(props: Props) {
  const [language, change] = useState('')
  const { source, bounds, track, cues } = props
  const purpose = language ? 'caption_translation' : 'speech'
  const version = language ? (track?.version ?? '') : ''
  const name = JSON.stringify([
    source.scope,
    source.material,
    source.heads,
    source.version,
    bounds.start_ms,
    bounds.end_ms,
    version,
    language,
  ])
  if (!navigator.locks) return null
  return (
    <details className="space-y-2">
      <summary>本机整轨转写与自动翻译</summary>
      <select className="ui-select" aria-label="整轨任务" value={language} onChange={(e) => change(e.target.value)}>
        <option value="">转写音轨 · 自动识别语言</option>
        {track && (
          <>
            <option value="zh-Hans">翻译字幕为简体中文</option>
            <option value="en">翻译字幕为英语</option>
            <option value="ja">翻译字幕为日语</option>
          </>
        )}
      </select>
      <BatchControl
        key={name}
        spec={{ name, source, bounds, track: version, cues, language, purpose }}
        replace={props.replace}
        translate={props.translate}
      />
    </details>
  )
}

/** BatchControl 接收固定批次 spec 和两个字幕采用回调，返回明确授权与核对控件。切换来源后旧请求不能覆盖新轨道。 */
function BatchControl({ spec, replace, translate }: Pick<Props, 'replace' | 'translate'> & { spec: BatchSpec }) {
  const [route, show] = useState<BatchRoute>()
  const [error, warn] = useState('')
  const [agree, confirm] = useState(false)
  const [retry, permit] = useState(false)
  const state = useSyncExternalStore(observeBatch, () => batchState(spec.name))
  const parts = useMemo(() => batchParts(spec), [spec.name])
  const total = parts.length
  const audio = spec.purpose === 'speech'
  const key = spec.source.checkpointKey
  const [slot, setSlot] = useState<Checkpoint>()
  const [keep, setKeep] = useState(false)
  const [checking, wait] = useState(true)
  const [damaged, flag] = useState(false)
  const [receipt, note] = useState('')
  // 目录失效或其他视图取消后，旧确认不能授权从头再跑。把本次服务核对绑定到当时可见的进度。
  useEffect(() => {
    show(undefined)
    confirm(false)
    permit(false)
    note('')
  }, [state])
  // 同一资料必须重新选中相同的原件、范围、字幕和语言。换源或退出后即使解密完成，也不能把旧内容挂回新页面。
  useEffect(() => {
    if (!key || !canCheckpoint()) {
      wait(false)
      return
    }
    let active = true
    /** invalidate 无参数，终止旧页面的恢复回调。即使密钥解锁晚于撤销事件，也不能把字幕重新放回内存。 */
    function invalidate() {
      active = false
    }
    window.addEventListener(lockEvent, invalidate)
    window.addEventListener('pagehide', invalidate)
    /** recover 无参数，返回本机核验任务。只恢复已授权保留的草稿，不查询或调用模型，不接续上一次许可。 */
    async function recover() {
      if (!key) return
      let handle: Checkpoint | undefined
      try {
        handle = await checkpointID(spec.name)
        if (!active) return
        if (batchState(spec.name)) {
          setSlot(handle)
          return
        }
        const saved = await readCheckpoint(handle, key, parts, !audio)
        if (!active || batchState(spec.name)) return
        setSlot(handle)
        if (saved) restoreBatch(spec, handle, saved)
      } catch {
        if (active) {
          setSlot(handle?.rev ? handle : undefined)
          flag(!!handle?.rev)
          warn(handle?.rev ? '本机进度无法核验，未覆盖旧副本。' : '本机续作存储不可用，本次仅在当前标签处理。')
        }
      } finally {
        if (active) wait(false)
      }
    }
    void recover()
    return () => {
      invalidate()
      window.removeEventListener(lockEvent, invalidate)
      window.removeEventListener('pagehide', invalidate)
    }
  }, [spec.name, key])
  /** clear 无参数，异步停止并删除当前版本的密文。并发写入或清理失败时显示提示，不能误报删除成功。 */
  async function clear() {
    show(undefined)
    permit(false)
    confirm(false)
    setKeep(false)
    warn('')
    note('')
    wait(true)
    try {
      if (damaged && slot) await discardCheckpoint(slot)
      else await controlBatch(spec.name, false)
      flag(false)
      if (key && !slot) setSlot(await checkpointID(spec.name))
    } catch {
      warn('未能清除本机进度，请刷新后核对。')
    } finally {
      wait(false)
    }
  }
  /** inspect 无参数，只查询本机回执与配置，无媒体上传。配置缺失时保留手动路径，异步失败显示原因。 */
  async function inspect() {
    warn('')
    show(undefined)
    confirm(false)
    permit(false)
    note('')
    wait(true)
    try {
      const message = state?.ticket ? await checkReceipt(state.ticket, spec) : ''
      const current = await localRoute(spec)
      if (state !== batchState(spec.name)) return
      if (state && state.model !== mediaModel(current)) throw new Error('本机模型已变更，请先采用或清除原草稿。')
      note(message)
      show(current)
    } catch (e) {
      warn(errText(e, '请改用按段处理。'))
    } finally {
      wait(false)
    }
  }
  /** adopt 无参数，异步校验累积字幕再替换目标轨。期间发生取消或版本切换时丢弃迟到结果。 */
  async function adopt() {
    if (!state) return
    const file = reviewedTrack(state.lines, spec.bounds)
    if (!file) {
      warn('总轨超出字幕限制，请缩小范围后处理。')
      return
    }
    try {
      const track = await loadTrack(file, new AbortController().signal)
      if (state !== batchState(spec.name)) return
      if (audio) replace(track)
      else translate(track)
      await clear()
    } catch (e) {
      warn(errText(e, '未能载入字幕，请核对草稿。'))
    }
  }
  return (
    <div className="space-y-2 text-xs">
      <p>
        {intervalText(spec.bounds)} · {audio ? '只发送本段范围内的音频' : '只发送范围内的原文字幕'} · 共 {total} 片 ·
        不上传视频、路径或整份容器。
      </p>
      <p>单次授权最多一小时，关闭播放器后在本标签继续。可在报告任务中心停止。默认刷新即清除草稿。</p>
      {error && <Notice tone="warn">{error}</Notice>}
      {checking && <p role="status">正在核对本机任务…</p>}
      {damaged && (
        <button type="button" className="ui-btn ui-btn-sm" disabled={checking} onClick={clear}>
          清除损坏的本机进度
        </button>
      )}
      {state?.saved && <p>已选择本机加密续作。进度最后更新一小时后失效，继续前须重新授权。</p>}
      {state && (
        <>
          <p>
            {labels[state.status]} · {state.done}/{state.total} {state.error}{' '}
            {state.ticket && ' · 操作 ' + state.ticket.slice(0, 8)}
          </p>
          <progress max={state.total} value={state.done} />
          {state.status === 'running' && (
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => controlBatch(spec.name, true)}>
              当前片后暂停
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-sm" onClick={clear}>
            取消并清除
          </button>
          {!!state.lines.length && state.status !== 'running' && (
            <>
              <textarea
                className="ui-textarea w-full"
                aria-label="整轨校对草稿"
                readOnly
                rows={4}
                value={state.lines.map((v) => intervalText(v) + ' ' + v.text).join('\n')}
              />
              <button type="button" className="ui-btn ui-btn-sm" onClick={adopt}>
                {audio ? '采用已完成片段并替换原轨，清除旧译文' : '采用已完成片段并替换对照轨'}
              </button>
            </>
          )}
        </>
      )}
      {!damaged &&
        !checking &&
        state?.status !== 'running' &&
        state?.status !== 'ready' &&
        (route ? (
          <>
            {receipt && <p>{receipt}</p>}
            {!state && slot && (
              <label className="block">
                <input type="checkbox" checked={keep} onChange={(e) => setKeep(e.target.checked)} />{' '}
                在本机加密保留进度和草稿一小时。重开同一文件、字幕与语言可续作，不保留发送许可。
              </label>
            )}
            <p>
              {route.route.provider} · {route.route.model} · {route.route.site} · 直连
            </p>
            <label className="block">
              <input type="checkbox" checked={agree} onChange={(e) => confirm(e.target.checked)} />{' '}
              我确认此服务不计费、不转发，授权处理上述剩余范围，逐片占用预算。
            </label>
            {state?.status === 'review' && (
              <label className="block">
                <input type="checkbox" checked={retry} onChange={(e) => permit(e.target.checked)} />{' '}
                已核对本机记录，允许重做中断片。
              </label>
            )}
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              disabled={!agree || (state?.status === 'review' && !retry)}
              onClick={() => {
                void startBatch(spec, route, retry, slot, keep).catch((e) => warn(errText(e, '请核对本机任务。')))
                show(undefined)
                confirm(false)
                permit(false)
              }}
            >
              开始或从检查点继续
            </button>
          </>
        ) : (
          <button type="button" disabled={!total} className="ui-btn ui-btn-sm" onClick={inspect}>
            核对本机服务与范围
          </button>
        ))}
    </div>
  )
}
