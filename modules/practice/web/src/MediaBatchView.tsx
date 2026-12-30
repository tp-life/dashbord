// 整轨处理与逐片处理分开授权。只展示当前工作区、资料、范围、版本、语言和用途对应的进度，不自动覆盖原轨或人工校对。
import { useMemo, useState, useSyncExternalStore } from 'react'
import { batchParts, batchRevision, batchState, controlBatch, localRoute, observeBatch, startBatch, visibleBatches, type BatchRoute, type BatchSpec } from './mediaBatch'
import { reviewedTrack } from './speechAudio'
import { intervalText, loadTrack, type Cue, type Interval, type SubtitleTrack } from './mediaTimeline'
import type { CaptionContext } from './CaptionTranslation'
import { errText } from './shared'
import { Notice } from './runtime'

type Props = { source: CaptionContext; bounds: Interval; track?: SubtitleTrack; cues: Cue[]; replace: (v: SubtitleTrack) => void; translate: (v: SubtitleTrack) => void }
const labels = { running: '处理中', paused: '已暂停', review: '待核对', ready: '已生成草稿' }

/** MediaBatchList 接收本机工作区标识，返回只读进度与停止入口。采用结果时必须回到同一资料和版本。 */
export function MediaBatchList({ scope }: { scope: string }) {
  useSyncExternalStore(observeBatch, batchRevision)
  return <>{visibleBatches(scope).map(j => <div key={j.name} className="space-y-2 text-sm">
    <p>{j.purpose === 'speech' ? '整轨转写' : '自动翻译'} · {j.material.slice(0, 8)} · {labels[j.status]} · {j.done}/{j.total} · 回到原资料核对草稿</p>
    {j.status === 'running' && <button className="ui-btn ui-btn-sm" onClick={() => controlBatch(j.name, true)}>暂停</button>}
    <button className="ui-btn ui-btn-sm" onClick={() => controlBatch(j.name, false)}>取消并清除</button>
  </div>)}</>
}

/** MediaBatchView 接收完整播放器范围与轨道回调，返回按用途、语言和时间范围划分的任务控件。浏览器不支持互斥锁时只保留手动入口。 */
export function MediaBatchView(props: Props) {
  const [language, change] = useState('')
  const { source, bounds, track, cues } = props
  const purpose = language ? 'caption_translation' : 'speech'
  const version = language ? track?.version ?? '' : ''
  const name = JSON.stringify([source.scope, source.material, source.heads, source.version, bounds.start_ms, bounds.end_ms, version, language])
  if (!navigator.locks) return null
  return <details className="space-y-2">
    <summary>本机整轨转写与自动翻译</summary>
    <select className="ui-select" aria-label="整轨任务" value={language} onChange={e => change(e.target.value)}>
      <option value="">转写音轨 · 自动识别语言</option>
      {track && <><option value="zh-Hans">翻译字幕为简体中文</option><option value="en">翻译字幕为英语</option><option value="ja">翻译字幕为日语</option></>}
    </select>
    <BatchControl key={name} spec={{ name, source, bounds, track: version, cues, language, purpose }} replace={props.replace} translate={props.translate} />
  </details>
}

/** BatchControl 接收固定批次 spec 和两个字幕采用回调，返回明确授权与核对控件。切换来源后旧请求不能覆盖新轨道。 */
function BatchControl({ spec, replace, translate }: Pick<Props, 'replace' | 'translate'> & { spec: BatchSpec }) {
  const [route, show] = useState<BatchRoute>()
  const [error, warn] = useState('')
  const [agree, confirm] = useState(false)
  const [retry, permit] = useState(false)
  const state = useSyncExternalStore(observeBatch, () => batchState(spec.name))
  const total = useMemo(() => batchParts(spec).length, [spec.name])
  const audio = spec.purpose === 'speech'
  /** inspect 无参数，只查询本机配置，无媒体上传。配置缺失时保留手动路径，异步失败显示原因。 */
  async function inspect() {
    warn(''); confirm(false); permit(false)
    try { show(await localRoute(spec)) } catch (e) { warn(errText(e, '请改用按段处理。')) }
  }
  /** adopt 无参数，异步校验累积字幕再替换目标轨。期间发生取消或版本切换时丢弃迟到结果。 */
  async function adopt() {
    if (!state) return
    const file = reviewedTrack(state.lines, spec.bounds)
    if (!file) { warn('总轨超出字幕限制，请缩小范围后处理。'); return }
    try {
      const track = await loadTrack(file, new AbortController().signal)
      if (state !== batchState(spec.name)) return
      if (audio) replace(track)
      else translate(track)
      controlBatch(spec.name, false)
    } catch (e) { warn(errText(e, '未能载入字幕，请核对草稿。')) }
  }
  return <div className="space-y-2 text-xs">
    <p>{intervalText(spec.bounds)} · {audio ? '只发送本段范围内的音频' : '只发送范围内的原文字幕'} · 共 {total} 片 · 不上传视频、路径或整份容器。</p>
    <p>单次授权最多一小时，关闭播放器后在本标签继续。重开同一文件和字幕核对，刷新页面将清除草稿。可在报告任务中心停止。</p>
    {error && <Notice tone="warn">{error}</Notice>}
    {state && <>
      <p>{labels[state.status]} · {state.done}/{state.total} {state.error} {state.ticket && ' · 操作 ' + state.ticket.slice(0, 8)}</p>
      <progress max={state.total} value={state.done} />
      {state.status === 'running' && <button type="button" className="ui-btn ui-btn-sm" onClick={() => controlBatch(spec.name, true)}>当前片后暂停</button>}
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => { controlBatch(spec.name, false); show(undefined) }}>取消并清除</button>
      {!!state.lines.length && state.status !== 'running' && <>
        <textarea className="ui-textarea w-full" aria-label="整轨校对草稿" readOnly rows={4} value={state.lines.map(v => intervalText(v) + ' ' + v.text).join('\n')} />
        <button type="button" className="ui-btn ui-btn-sm" onClick={adopt}>{audio ? '采用已完成片段并替换原轨，清除旧译文' : '采用已完成片段并替换对照轨'}</button>
      </>}
    </>}
    {state?.status !== 'running' && state?.status !== 'ready' && (route ? <>
      <p>{route.route.provider} · {route.route.model} · {route.route.site} · 直连</p>
      <label className="block"><input type="checkbox" checked={agree} onChange={e => confirm(e.target.checked)} /> 我确认此服务不计费、不转发，授权处理上述剩余范围，逐片占用预算。</label>
      {state?.status === 'review' && <label className="block"><input type="checkbox" checked={retry} onChange={e => permit(e.target.checked)} /> 已核对本机记录，允许重做中断片。</label>}
      <button type="button" className="ui-btn ui-btn-sm" disabled={!agree || state?.status === 'review' && !retry} onClick={() => {
        void startBatch(spec, route, retry); show(undefined); confirm(false); permit(false)
      }}>开始或从检查点继续</button>
    </> : <button type="button" disabled={!total} className="ui-btn ui-btn-sm" onClick={inspect}>核对本机服务与范围</button>)}
  </div>
}
