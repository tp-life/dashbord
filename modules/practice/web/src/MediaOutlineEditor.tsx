// 本机章节核对窗口。临时编辑、文件读取和候选只属于当前窗口，用户点击保存才走学习资料修订与同步。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText, newID } from './shared'
import { lockEvent } from './studyWorkspace'
import { cueChapters, embeddedChapters, outlineError, type MediaChapter } from './mediaChapters'
import { intervalText, loadTrack, type Cue, type Interval } from './mediaTimeline'
import type { Item } from './materials'

type Props = {
  item: Item; scope: string; file: File; version: string; bounds: Interval; cues: Cue[]
  selection?: Interval; close: () => void; reload: () => void
}

/** MediaOutlineEditor 接收资料、工作区、文件与版本、范围、原轨字幕、可选选区和关闭刷新回调，返回目录核对窗口。
 * 只在版本未变化时提交，读取失败或冲突保留编辑内容。放弃本次修改可回到原目录，历史卡片、题目和进度独立保留。
 */
export function MediaOutlineEditor({ item, scope, file, version, bounds, cues, selection, close, reload }: Props) {
  const [base] = useState(item)
  const [rows, setRows] = useState<MediaChapter[]>(base.value.outline?.chapters ?? [])
  const [preview, propose] = useState<MediaChapter[]>()
  const [error, warn] = useState('')
  const [reading, scan] = useState(false)
  const [saving, wait] = useState(false)
  const pending = useRef<AbortController | null>(null)
  const receipt = useRef({ body: '', id: '' })
  const writing = useRef(false)
  const stale = item.heads.join() !== base.heads.join()
  const sorted = rows.map(r => ({ ...r, title: r.title.trim() })).sort((a,b) => a.start_ms - b.start_ms)
  const problem = outlineError(sorted, bounds)
  const unchanged = JSON.stringify(sorted) === JSON.stringify(base.value.outline?.chapters ?? [])
  const blocked = stale || !!problem || !!preview || reading || saving || unchanged
  useEffect(() => () => pending.current?.abort(), [])

  /** recognize 接收识别途径与可选的本机章节轨，异步生成预览。只解析本人选择的输入，换源时旧请求不得覆盖新候选。 */
  async function recognize(mode: 'file' | 'cues' | 'track', track?: File) {
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    scan(true); warn(''); propose(undefined)
    try {
      const chapters = mode === 'file' ? await embeddedChapters(file, bounds, controller.signal)
        : cueChapters(track ? (await loadTrack(track, controller.signal)).cues : cues, bounds, mode === 'track')
      if (!controller.signal.aborted) propose(chapters)
    } catch (e) {
      if (!controller.signal.aborted) warn(e instanceof Error && !(e instanceof DOMException || e instanceof TypeError) ? e.message : '读取失败，请重新选择有权限的文件及 UTF-8 章节轨。')
    } finally { if (!controller.signal.aborted) scan(false) }
  }

  /** add 接收用户所选时间范围或空值，添加可编辑的一章，无返回值。未选区间时从上一章结尾开始，用户可再校正。 */
  function add(range?: Interval) {
    const start = sorted.at(-1)?.end_ms
    const at = start !== undefined && start < bounds.end_ms ? start : bounds.start_ms
    setRows([...rows, { id: newID(), title: '第 ' + (rows.length + 1) + ' 章', start_ms: range?.start_ms ?? at, end_ms: range?.end_ms ?? bounds.end_ms }])
  }
  /** patch 接收行号和当前修改字段，只替换指定章节，返回空。编辑时保持控件位置和编号，避免校时中的临时顺序影响其他行。 */
  function patch(i: number, changes: Partial<MediaChapter>) {
    setRows(rows.map((row,index) => i === index ? { ...row, ...changes } : row))
  }
  /** save 无参数，异步按冻结父版本提交完整目录。网络超时保持同一操作号，重复点击由写锁隔离，授权失效立即关闭媒体。 */
  async function save() {
    if (blocked || writing.current) return
    writing.current = true
    wait(true); warn('')
    try {
      const outline = sorted.length ? { version, chapters: sorted } : undefined
      const data = { material: base.material, parents: base.heads, value: { ...base.value, outline } }
      const body = JSON.stringify(data)
      if (receipt.current.body !== body) receipt.current = { body, id: newID() }
      await api('/api/practice/materials', { method:'POST', timeoutMs:12000, headers:{'X-Practice-Scope':scope},
        body: JSON.stringify({ ...data, id:receipt.current.id }) })
      close()
    } catch (e) {
      if ([401,403].includes((e as {status?:number}).status ?? 0)) window.dispatchEvent(new Event(lockEvent))
      else warn(errText(e,'保存章节失败，请核对资料后重试'))
    } finally { writing.current = false; wait(false); reload() }
  }
  return <Dialog open wide="xl" mobileFullscreen title="核对课程章节" onClose={() => { if (!saving) close() }}>
    <div className="min-w-0 space-y-3 break-words text-sm">
      <p>{base.value.title} · {intervalText(bounds)}</p>
      <p className="text-xs text-muted">可识别 MP4 / M4A 内嵌目录、原文字幕中的“第 1 章”或“Chapter 1”等标题，也可选择独立章节轨。仅保存确认后的标题、编号、起止时间和文件指纹，随资料同步与备份。</p>
      <fieldset className="flex min-w-0 flex-wrap gap-2" disabled={saving || reading}>
        <button className="ui-btn ui-btn-sm" onClick={() => recognize('file')}>识别内嵌章节</button>
        <button className="ui-btn ui-btn-sm" disabled={!cues.length} onClick={() => recognize('cues')}>从原文字幕识别</button>
        <label className="ui-btn ui-btn-sm cursor-pointer focus-within:outline">导入章节轨
          <input className="sr-only" type="file" accept=".vtt,.srt" aria-label="章节轨" onChange={e => {
            const track = e.target.files?.[0]
            e.target.value = ''
            if (track) void recognize('track',track)
          }} />
        </label>
      </fieldset>
      {reading && <p role="status">正在本机读取章节…</p>}
      {error && <Notice tone="warn">{error}</Notice>}
      {preview && <section className="space-y-2 rounded-lg border border-hairline bg-surface-sunken p-3">
        <p>识别到 {preview.length} 章 · 仅预览，尚未写入资料</p>
        <div className="max-h-36 overflow-auto text-xs">
          {preview.map((r,i) => <p key={i}>{intervalText(r)} · {r.title}</p>)}
        </div>
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-sm" onClick={() => { setRows(preview); propose(undefined) }}>{rows.length ? '用候选替换编辑区' : '采用候选章节'}</button>
          {!!rows.length && <button className="ui-btn ui-btn-sm" onClick={() => {
            // 重跑只补全未出现过的章节号，不能覆盖已经手动改过标题或边界的章节。
            const known = new Set(rows.map(r => r.id))
            setRows([...rows,...preview.filter(r => !known.has(r.id))]); propose(undefined)
          }}>仅补充新章节</button>}
          <button className="ui-btn ui-btn-sm" onClick={() => propose(undefined)}>放弃候选</button>
        </div>
      </section>}
      <fieldset className="min-w-0 space-y-2" disabled={saving}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <strong>目录草稿 · {rows.length} / 200</strong>
          <div className="flex flex-wrap gap-1">
            {selection && <button className="ui-btn ui-btn-sm" disabled={rows.length >= 200} onClick={() => add(selection)}>添加所选区间</button>}
            <button className="ui-btn ui-btn-sm" disabled={rows.length >= 200} onClick={() => add()}>手动添加章节</button>
          </div>
        </div>
        <div className="max-h-[45vh] space-y-2 overflow-y-auto">
          {rows.map((r,i) => <div className="space-y-2 rounded-lg border border-hairline p-2" key={r.id + '/' + i}>
            <div className="flex items-center gap-2">
              <span className="text-xs text-muted">{i+1}</span>
              <input aria-label={'章节标题 ' + (i+1)} className="ui-input min-w-0 flex-1" value={r.title} onChange={e => patch(i,{title:e.target.value})} />
              <button aria-label={'移除第 ' + (i+1) + ' 章'} className="ui-btn ui-btn-sm" onClick={() => setRows(rows.filter((_,j) => j!==i))}>移除</button>
            </div>
            <div className="grid grid-cols-2 gap-2 text-xs text-muted">
              {(['start_ms','end_ms'] as const).map(k => {
                const label = k === 'start_ms' ? '章节开始毫秒' : '章节结束毫秒'
                return <label key={k}>{label}
                  <input className="ui-input mt-1 w-full" type="number" min={bounds.start_ms} max={bounds.end_ms} aria-label={label+' '+(i+1)}
                    value={Number.isFinite(r[k]) ? r[k] : ''} onChange={e => patch(i,{[k]:e.target.valueAsNumber})} />
                </label>
              })}
            </div>
          </div>)}
        </div>
      </fieldset>
      {stale && <Notice tone="warn">资料版本已更新，请对照当前草稿后关闭并重新打开目录。</Notice>}
      {problem && <Notice tone="warn">{problem}</Notice>}
      <div className="flex flex-wrap items-center justify-end gap-2">
        <span className="text-xs text-muted">确认时按起点排序，历史片段仍保留原位置。</span>
        <button disabled={saving} className="ui-btn" onClick={close}>取消</button>
        <button disabled={blocked} className="ui-btn ui-btn-primary" onClick={save}>{saving ? '正在保存…' : rows.length ? '保存课程章节' : '确认清除目录'}</button>
      </div>
    </div>
  </Dialog>
}
