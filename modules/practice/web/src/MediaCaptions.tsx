// 课程字幕选择器。字幕是临时文件，在本次阅读器中解析和对齐，只有另行预览并同意的选文才能交给模型翻译。
import { useEffect, useMemo, useRef, useState } from 'react'
import { MediaBatchView } from './MediaBatchView'
import { CaptionTranslation, type CaptionContext } from './CaptionTranslation'
import { SpeechPanel } from './SpeechPanel'
import { Notice } from './runtime'
import { clockText, loadTrack, timeline, type Cue, type Interval, type MediaClip, type SubtitleTrack } from './mediaTimeline'

type Props = {
  at: number; bounds: Interval; fixed?: MediaClip; chosen?: MediaClip
  choose: (cue: Cue, track: string, repeat: boolean) => void
  clear: () => void
  context?: CaptionContext
  original?: (cues: Cue[]) => void
}

const size = 30

/** blanks 接收单条字幕文本，返回可独立遮盖的范围。汉字按单字、拉丁字母等按单词分段，保留标点与空格供上下文辨认。
 * 同一词在句内反复出现时只遮盖选中的那一处。没有可练习的文字时返回空数组，不强行遮住符号。
 */
function blanks(text: string) {
  return Array.from(text.matchAll(/\p{Script=Han}|(?:(?!\p{Script=Han})[\p{L}\p{N}\p{M}])+/gu), m => ({
    start: m.index!, answer: m[0],
  }))
}

/** CaptionPicker 接收轨道名称、当前轨道、可选引用及变化回调，返回一次性文件选择器。
 * 更换文件时先销毁旧轨，后发授权始终优先。卡片回看还须核对原字幕版本、段号和边界，拒绝用改版字幕猜测原段。
 */
function CaptionPicker({ label, track, fixed, change }: {
  label: string; track?: SubtitleTrack; fixed?: MediaClip; change: (next?: SubtitleTrack) => void
}) {
  const pending = useRef<AbortController | null>(null)
  const [error, warn] = useState('')
  const [busy, wait] = useState(false)
  useEffect(() => () => pending.current?.abort(), [])

  /** read 接收用户选择的文件或清空请求，异步解析一轨。格式、编码、权限或时间不匹配时显示错误，不保留上一次结果。 */
  async function read(file?: File) {
    pending.current?.abort()
    change(); warn(''); wait(!!file)
    if (!file) return
    const controller = new AbortController()
    pending.current = controller
    try {
      const next = await loadTrack(file, controller.signal)
      if (controller.signal.aborted) return
      if (fixed?.track) {
        const cue = next.cues.find(c => c.number === fixed.cue)
        if (next.version !== fixed.track || cue?.start_ms !== fixed.start_ms || cue.end_ms !== fixed.end_ms) {
          warn('字幕版本或时间已变化，请选择制卡时的原字幕。仍可回放原媒体。')
          return
        }
      }
      change(next)
    } catch (e) {
      if (!controller.signal.aborted) warn(e instanceof Error && !(e instanceof DOMException || e instanceof TypeError) ? e.message : '读取失败，请重新选择 UTF-8 字幕')
    } finally { if (!controller.signal.aborted) wait(false) }
  }

  return <div className="min-w-0 space-y-1">
    <div className="flex flex-wrap items-center gap-2">
      <label className="ui-btn ui-btn-sm cursor-pointer focus-within:outline">
        {busy ? '载入中…' : (track ? '更换' : '载入') + label}
        <input type="file" className="sr-only" aria-label={label} accept=".srt,.vtt" onChange={e => {
          const file = e.target.files?.[0]
          e.target.value = ''
          if (file) void read(file)
        }} />
      </label>
      {track && <span className="text-xs text-muted">{track.cues.length} 段</span>}
      {(track || busy) && <button className="ui-btn ui-btn-sm" onClick={() => read()}>清除{label}</button>}
    </div>
    {error && <Notice tone="warn">{error}</Notice>}
  </div>
}

/** MediaCaptions 接收时间、许可范围、可选固定引用、当前选择、可选翻译上下文、原文轨变化与定位回调，返回双语字幕和可检索的全轨目录。
 * 第二轨按播放时间独立匹配，避免不同语言的分句数量不同导致错位。只允许选择完全落在当前范围内的句子。
 */
export function MediaCaptions({ at, bounds, fixed, chosen, choose, clear, original, context }: Props) {
  const [track, setTrack] = useState<SubtitleTrack>()
  const [translation, translate] = useState<SubtitleTrack>()
  const [reviewed, save] = useState<Record<number,string>>({})
  const [enabled, enable] = useState(true)
  const count = useMemo(() => Object.keys(reviewed).length,[reviewed])
  const [query, search] = useState('')
  const [page, turn] = useState(0)
  const [hidden, hide] = useState(false)
  const [gap, setGap] = useState<number>()
  const [dictation, type] = useState('')
  const [reveal, show] = useState(false)
  /** visible 接收已解析轨道，返回可选段落。片段回看不展示授权范围之外的字幕，无可选内容时返回空数组。 */
  function visible(source?: SubtitleTrack) {
    return source?.cues.filter(c => c.start_ms >= bounds.start_ms && c.end_ms <= bounds.end_ms) ?? []
  }
  const cues = useMemo(() => visible(track), [track, bounds])
  const current = useMemo(() => timeline(cues), [cues])(at)
  const second = useMemo(() => timeline(visible(translation)), [translation, bounds])(at)
  // 用户确认的译文只跟随原轨的稳定段号。导入的第二轨仍按其自身时间显示，临时隐藏或清除校对稿即可回到原对照。
  const local = enabled && current ? reviewed[current.number] : undefined
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase()
    if (!needle) return cues
    if (/^#\d+$/.test(needle)) return cues.filter(c => c.number === Number(needle.slice(1)))
    return cues.filter(c => c.text.toLowerCase().includes(needle))
  }, [cues, query])
  const selected = useMemo(() => chosen?.track === track?.version && chosen?.cue
    ? cues.find(c => c.number === chosen.cue) : undefined, [chosen, track, cues])

  const gaps = useMemo(() => selected ? blanks(selected.text) : [], [selected])
  const target = gap === undefined ? undefined : gaps[gap]
  /** practice 接收可选的挖空索引，进入本机听写或填空，清空上题输入，无返回值。核对由用户自行判断，不写入复习评分。 */
  function practice(index?: number) {
    hide(true); setGap(index); show(false); type('')
    if (selected) jump(selected, true)
  }

  /** replace 接收新的主轨或空值，清空旧检索、译文和练习输入，无返回或网络错误。旧选择不得携带新版段号。 */
  function replace(next?: SubtitleTrack) {
    context?.toggle()
    save({}); enable(true)
    original?.(visible(next))
    setTrack(next); translate(undefined); search(''); turn(0); show(false); type(''); setGap(undefined); hide(false)
    if (chosen?.track && !fixed) clear()
  }
  /** jump 接收选中段和是否循环，按绝对时间回放。切换听写目标清空用户上次的本地试答，无外部写入。 */
  function jump(cue: Cue, repeat = false) {
    if (!track) return
    if (selected !== cue) { show(false); type(''); setGap(undefined) }
    choose(cue, track.version, repeat)
  }

  return <section className="min-w-0 space-y-2 border-t border-hairline pt-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>字幕对照</strong><span className="text-xs text-muted">本机 SRT / VTT · UTF-8</span>
    </div>
    <div className="flex flex-wrap gap-2">
      {context && <button className="ui-btn ui-btn-sm" onClick={() => context.toggle('speech')}>选段转写</button>}
      {context?.panel === 'speech' && <SpeechPanel key={JSON.stringify([context.scope, context.material, context.heads, context.version])}
        file={context.file} at={at} bounds={bounds} chosen={chosen} context={context} replacing={!!track}
        close={() => context.toggle()} apply={replace} />}
      <CaptionPicker label="原文字幕" track={track} change={replace} fixed={fixed} />
      {track && <CaptionPicker key={track.version} label="对照字幕" track={translation} change={translate} />}
    </div>
    {context && !fixed && <MediaBatchView source={context} bounds={bounds} track={track} cues={cues} replace={replace} translate={translate} />}
    {track && !cues.length && <Notice tone="warn">没有完整落在当前播放范围内的字幕，请核对时间和文件。</Notice>}
    {!!cues.length && <>
      {context && track && <>
        <div className="flex flex-wrap items-center gap-2">
          <button className="ui-btn ui-btn-sm" onClick={() => context.toggle('translation')}>翻译与校对</button>
          {!!count && <>
            <label className="flex items-center gap-1 text-xs"><input type="checkbox" aria-label="显示已校对译文" checked={enabled}
              onChange={e => enable(e.target.checked)} />已校对 {count} 段</label>
            <button className="ui-btn ui-btn-sm" onClick={() => save({})}>清除校对译文</button>
          </>}
        </div>
        {context.panel === 'translation' && <CaptionTranslation key={JSON.stringify([context.scope,context.material,context.heads,context.version,track.version])}
          track={track.version} cues={cues} selected={chosen} current={current} context={context} reviewed={reviewed}
          apply={edits => { save({...reviewed,...edits}); enable(true) }} />}
      </>}
      <div className="rounded-lg bg-surface-sunken p-3" aria-label="当前字幕">
        <p className="whitespace-pre-wrap font-medium">{hidden ? '原文已隐藏' : current?.text || '当前时间没有字幕'}</p>
        {(local || second) && <p className="mt-1 whitespace-pre-wrap text-muted">{local || second?.text}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" aria-pressed={hidden} onClick={() => { hide(!hidden); setGap(undefined); show(false); type('') }}>{hidden ? '显示原文' : '隐藏原文听写'}</button>
        {selected && !!gaps.length && <button className="ui-btn ui-btn-sm" onClick={() => practice(gap === undefined ? Math.floor(gaps.length / 2) : (gap + 1) % gaps.length)}>{target ? '换一个空' : '本句填空'}</button>}
        {current && <button className="ui-btn ui-btn-sm" onClick={() => jump(current, true)}>循环当前句</button>}
        {!fixed && current && <button className="ui-btn ui-btn-sm" onClick={() => { search(''); turn(Math.floor(cues.indexOf(current) / size)) }}>定位当前句</button>}
      </div>
      {hidden && selected && <div className="space-y-2">
        {target && <p className="whitespace-pre-wrap">{selected.text.slice(0, target.start)}<strong className="px-1 text-primary">____</strong>{selected.text.slice(target.start + target.answer.length)}</p>}
        <textarea aria-label={target ? '填写空缺' : '本句听写'} rows={2} maxLength={2000} className="ui-input h-auto w-full" placeholder="写下听到的内容，仅本次对照" value={dictation}
          onChange={e => { type(e.target.value); show(false) }} />
        <button className="ui-btn ui-btn-sm" onClick={() => show(!reveal)}>{reveal ? '收起原句' : '核对原句'}</button>
        {reveal && <p className="whitespace-pre-wrap">{target ? <>原文填入「{target.answer}」 · {selected.text}</> : selected.text}</p>}
      </div>}
      {!fixed && <>
        <input type="search" className="ui-input w-full" aria-label="查找字幕" value={query} placeholder="搜索原文，或输入 #61 跳到第 61 段" maxLength={128}
          onChange={e => { search(e.target.value); turn(0) }} />
        <div className="flex flex-wrap items-center justify-between gap-1 text-xs text-muted">
          <span>{filtered.length} 段 · 第 {page + 1} / {Math.max(1, Math.ceil(filtered.length / size))} 页</span>
          <div className="flex gap-1">
            <button className="ui-btn ui-btn-sm" disabled={!page} onClick={() => turn(page - 1)}>上一页字幕</button>
            <button className="ui-btn ui-btn-sm" disabled={(page + 1) * size >= filtered.length} onClick={() => turn(page + 1)}>下一页字幕</button>
          </div>
        </div>
        <div className="max-h-64 overflow-auto" key={page + query}>
          {filtered.slice(page * size, page * size + size).map(c => <div key={c.number} className={'flex items-center gap-2 border-b border-hairline py-1 ' + (selected === c ? 'bg-surface-sunken' : '')}>
            <button className="min-h-11 min-w-0 flex-1 text-left" aria-label={'播放第 ' + c.number + ' 段'} aria-pressed={selected === c} onClick={() => jump(c)}>
              <span className="text-xs tabular-nums text-primary">#{c.number} · {clockText(c.start_ms)}</span>
              {!hidden && <span className="block whitespace-pre-wrap break-words">{c.text}</span>}
              {enabled && reviewed[c.number] && <span className="block whitespace-pre-wrap break-words text-xs text-muted">{reviewed[c.number]}</span>}
            </button>
            <button className="ui-btn ui-btn-sm shrink-0" aria-label={'循环第 ' + c.number + ' 段'} onClick={() => jump(c, true)}>循环</button>
          </div>)}
        </div>
      </>}
    </>}
  </section>
}
