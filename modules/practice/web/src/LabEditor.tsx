/** 实验源码以纯文本为准，高亮仅用于本次显示，不进入版本、同步或备份。前端不动态加载或执行提交的程序，文件名由服务端再次核对。 */
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { languages, testFile, type Source } from './labModel'
import { formatLabFile } from './labFormat'
import { errText } from './shared'
import { Notice } from './runtime'

/** LabEditor 接收当前源码和更新函数，返回文件编辑器。补全仅使用本次文件集，格式化请求迟到时丢弃结果。 */
export function LabEditor({ source, update, reservedEntry }: { reservedEntry?: boolean; source: Source; update: (v: Source) => void }) {
  const [active, select] = useState(0)
  const [name, rename] = useState('')
  const [error, fail] = useState('')
  const [choices, suggest] = useState<string[]>([])
  const area = useRef<HTMLTextAreaElement>(null)
  const backdrop = useRef<HTMLPreElement>(null)
  const [markdown, setMarkdown] = useState<typeof import('@workbench/ui/markdown')>()
  const index = Math.min(active, source.files.length - 1)
  const file = source.files[index]
  const spec = languages[source.language]
  // 只在打开实验室时加载通用语法库。离线首次加载失败时继续显示原生文本，避免透明输入框变成空白。
  useEffect(() => {
    let active = true
    import('@workbench/ui/markdown').then(lib => { if (active) setMarkdown(lib) }).catch(() => {})
    return () => { active = false }
  }, [])
  // Shell 源文件使用 Bash 语法。通用渲染器会转义源码，解析失败也只返回转义后的纯文本。
  const highlighted = useMemo(() => markdown?.highlightCode(file.text, source.language === 'shell' ? 'bash' : source.language),
    [markdown, file.text, source.language])

  /** syncScroll 无参数，将输入框的双向滚动位置同步给着色层，无返回值。切换文件期间节点缺失时跳过。 */
  function syncScroll() {
    const input = area.current
    const layer = backdrop.current
    if (!input || !layer) return
    layer.scrollLeft = input.scrollLeft
    layer.scrollTop = input.scrollTop
  }
  // 替换文件或格式化也可能改变可滚动范围，浏览器不一定派发滚动事件。
  useLayoutEffect(syncScroll, [highlighted, file.name])
  // 与服务端文件规则一致。入口不能由用户切换，C++ 仅增加头文件许可。
  const suffix=spec.entry.slice(spec.entry.lastIndexOf('.'))
  const extensions=source.language==='cpp'?[suffix,'.h','.hpp']:[suffix]
  const limit = reservedEntry ? 11 : 12
  const [busy, setBusy] = useState(false)
  const [undo, setUndo] = useState<{ file: Source['files'][number]; before: string }>()
  const [status, setStatus] = useState('')
  const current = useRef({ source, index, update })
  current.current = { source, index, update }
  const request = useRef(0)
  // 切换文件或项目时令等待中的结果失效。仅课程外壳重绘时保留请求，避免丢失同一个文件的格式化结果。
  useEffect(() => {
    setBusy(false); setStatus(''); setUndo(old => old?.file === file ? old : undefined)
    return () => { request.current++ }
  }, [file, source.language])
  /** edit 接收新文本，只替换选定文件并撤回旧建议。无返回值，非法尺寸在保存时提示。 */
  function edit(text: string) {
    suggest([]); fail('')
    update({ ...source, files: source.files.map((f, i) => i === index ? { ...f, text } : f) })
  }
  /** add 接收文件名与初始正文，追加新文件并激活。重名或扩展名错误保留表单，没有外部写入。 */
  function add(filename: string, text = '') {
    if (!/^[a-z][a-z0-9_]{0,47}\.[a-z]{1,4}$/i.test(filename) || !extensions.some(ext=>filename.endsWith(ext)) || reservedEntry && filename.toLowerCase() === spec.entry || source.files.some(f => f.name.toLowerCase() === filename.toLowerCase())) {
      fail('请输入不重名的文件名，使用英文字母开头、数字或下划线和 ' + extensions.join('、') + ' 后缀。')
      return
    }
    update({ ...source, files: [...source.files, { name: filename, text }] })
    rename(''); select(source.files.length); fail(''); suggest([])
  }
  /** insert 接收插入文本和替换前缀长度，返回空。先恢复光标位置，防止连续补全把后面的文字覆盖。 */
  function insert(value: string, before = 0) {
    const el = area.current
    if (!el) return
    const start = el.selectionStart - before
    edit(file.text.slice(0, start) + value + file.text.slice(el.selectionEnd))
    requestAnimationFrame(() => { el.focus(); el.setSelectionRange(start + value.length, start + value.length) })
  }
  /** prefix 无参数，返回当前标识符前缀。没有可用选区时返回空串。 */
  function prefix() { return file.text.slice(0, area.current?.selectionStart ?? 0).match(/[a-zA-Z_][a-zA-Z_0-9.]*$/)?.[0] ?? '' }
  /** complete 无参数，列出同工作区标识符与语言常用词，最多显示十二项。无匹配时只提示，不自动写入。 */
  function complete() {
    const needle = prefix()
    const tokens = new Set(spec.words.split(' '))
    for (const f of source.files) for (const t of f.text.match(/[a-zA-Z_]\w+/g) ?? []) tokens.add(t)
    const items = [...tokens].filter(t => t.startsWith(needle) && t !== needle).slice(0, 12)
    suggest(items); fail(items.length ? '' : '未找到匹配的本地标识符。')
  }
  /** format 无参数，返回 Promise<void>。解析错误显示在当前文件，已经切换或手动修改的文件不接收旧结果。 */
  async function format() {
    if (busy) return
    const id = ++request.current
    setBusy(true); fail(''); setStatus(''); suggest([])
    try {
      const text = await formatLabFile(source.language, file.text, file.name)
      const latest = current.current
      // 编辑标题、用例等操作不会更换文件对象，按最新文件集替换一项，保留同时发生的其他编辑。
      if (id !== request.current || latest.index !== index || latest.source.files[index] !== file) return
      if (text === file.text) { setStatus('当前文件无需调整。'); return }
      const next = { ...file, text }
      setUndo({ file: next, before: file.text })
      latest.update({ ...latest.source, files: latest.source.files.map(f => f === file ? next : f) })
    } catch (e) {
      if (id === request.current) fail(errText(e, '格式化失败，请检查语法和本机资源。'))
    } finally {
      if (id === request.current) setBusy(false)
    }
  }
  return <div className="min-w-0 space-y-2">
    <div className="flex flex-wrap gap-1">
      {source.files.map((f, i) => <button key={f.name} className={'ui-btn ui-btn-sm max-w-full truncate ' + (i === index ? 'ui-btn-primary' : '')}
        aria-pressed={i === index} onClick={() => { select(i); suggest([]); fail('') }}>{f.name}</button>)}
    </div>
    <div className="flex flex-wrap gap-2">
      <input className="ui-input min-w-0 flex-1" aria-label="新文件名" value={name} placeholder={'例如 util' + suffix} onChange={e => rename(e.target.value)} />
      <button disabled={!name || source.files.length >= limit} className="ui-btn ui-btn-sm" onClick={() => add(name)}>新增文件</button>
      <button disabled={source.files.length >= limit || source.files.some(f => f.name === spec.test)} className="ui-btn ui-btn-sm" onClick={() => { const f = testFile(source.language); add(f.name, f.text) }}>添加单测模板</button>
      {index > 0 && <button className="ui-btn ui-btn-sm" onClick={() => {
        if (!window.confirm('从当前编辑版本移除 ' + file.name + '？已保存的历史保留。')) return
        update({ ...source, files: source.files.filter((_, i) => i !== index) }); select(0); suggest([])
      }}>移除当前文件</button>}
    </div>
    {error && <Notice tone="warn">{error}</Notice>}
    {/* 只有原生输入框处理输入法、选区和复制。两层共享字形、缩进和行距，末尾补换行以对齐最后一行空行。 */}
    <div className="ui-code-editor relative overflow-hidden rounded-xl border border-hairline bg-surface-subtle font-mono text-[13px] leading-6 tabular-nums">
      {highlighted !== undefined && <pre ref={backdrop} aria-hidden="true"
        className="pointer-events-none absolute inset-0 m-0 select-none overflow-hidden whitespace-pre p-3 text-ink forced-colors:hidden"
        style={{ tabSize: 4, font: 'inherit' }} dangerouslySetInnerHTML={{ __html: highlighted + '\n' }} />}
      <textarea key={file.name} ref={area} onScroll={syncScroll}
        className={'relative block min-h-72 w-full resize-y whitespace-pre bg-transparent p-3 caret-[var(--color-ink)] focus:outline-offset-[-2px] ' +
          (highlighted === undefined ? 'text-ink' : 'text-transparent forced-colors:text-[CanvasText]')}
        style={{ tabSize: 4, font: 'inherit' }}
      aria-label="实验源码" rows={15} wrap="off" spellCheck={false} autoCapitalize="off" autoCorrect="off" value={file.text} onChange={e => edit(e.target.value)}
      onKeyDown={e => {
        if (e.nativeEvent.isComposing) return
        if (e.ctrlKey && e.code === 'Space') { e.preventDefault(); complete() }
        else if (e.key === 'Enter' && !e.ctrlKey && !e.metaKey) {
          const line = file.text.slice(0, e.currentTarget.selectionStart).split('\n').at(-1) ?? ''
          const extra = /[{:]\s*$/.test(line) ? (source.language === 'python' ? '    ' : '\t') : ''
          e.preventDefault(); insert('\n' + (line.match(/^\s*/)?.[0] ?? '') + extra)
        } else suggest([])
      }} />
    </div>
    {choices.length > 0 && <div className="flex flex-wrap gap-1">{choices.map(t => <button className="ui-btn ui-btn-sm font-mono" key={t} onClick={() => insert(t, prefix().length)}>{t}</button>)}</div>}
    <div className="flex flex-wrap items-center gap-2">
      <button className="ui-btn ui-btn-sm" onClick={complete}>补全 · Ctrl 空格</button>
      <button className="ui-btn ui-btn-sm" disabled={busy} onClick={format}>{busy ? '整理中…' : '格式化 ' + spec.name}</button>
      {undo?.file === file && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => edit(undo.before)}>撤销整理</button>}
      {status && <span role="status" className="text-xs text-muted">{status}</span>}
      <span className="ml-auto text-xs text-muted">{file.text.split('\n').length} 行 · {source.files.length} / {limit} 个文件</span>
    </div>
  </div>
}
