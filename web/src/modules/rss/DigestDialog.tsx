import { useCallback, useEffect, useRef, useState } from 'react'
import { Loader2, NotebookPen, RefreshCw, Sparkles, Square } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { Dialog } from '../../ui/forms'
import { formatTime } from '../../api'
import { streamSSE } from '../ai/api'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { QuoteToNoteDialog } from './NoteTarget'
import { digestQuery, readingApi, type Digest, type DigestRef } from './reading'

/** Turns the [3] citations into links. */
function linkRefs(md: string, refs: DigestRef[], href: (r: DigestRef) => string, label: (r: DigestRef) => string) {
  const byN = new Map(refs.map((r) => [r.n, r]))
  return md.replace(/\[(\d+(?:\s*[,，、]\s*\d+)*)\](?!\()/g, (all, ns: string) => {
    const found = ns.split(/[,，、]/).map((n) => byN.get(Number(n)))
    return found.every(Boolean) ? found.map((r) => (href(r!) ? `[${label(r!)}](${href(r!)})` : label(r!))).join(' ') : all
  })
}

/** 未读简报: a briefing of recent unread articles written by the configured AI model, on request. */
export function DigestDialog({ folders, initialFolder, onClose }: { folders: string[]; initialFolder: string; onClose: () => void }) {
  const { openPanelSettings } = useShell()
  const notesOn = useFeatures().enabled('notes')
  const [folder, setFolder] = useState(initialFolder)
  const [days, setDays] = useState(1)
  const [info, setInfo] = useState<{ digest?: Digest; candidates: number; total: number; configured: boolean } | null>(null)
  const [gen, setGen] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const abort = useRef<AbortController | null>(null)
  const seq = useRef(0)
  useEffect(() => () => abort.current?.abort(), [])

  const load = useCallback(() => {
    const n = ++seq.current
    return readingApi.digest(folder, days).then(
      (r) => n === seq.current && setInfo(r),
      (e) => n === seq.current && setError(e.message),
    )
  }, [folder, days])
  useEffect(() => {
    setInfo(null)
    setError('')
    void load()
  }, [load])

  const generate = async () => {
    const ctl = new AbortController()
    abort.current = ctl
    setError('')
    setGen('')
    let acc = ''
    try {
      await streamSSE(`/api/rss/digest?${digestQuery(folder, days)}`, {}, (d) => setGen((acc += d)), ctl.signal)
      await load()
    } catch (e: any) {
      if (e.name !== 'AbortError') setError(e.message)
    } finally {
      setGen(null)
    }
  }

  const d = info?.digest
  const shown = gen !== null ? gen : d ? linkRefs(d.content, d.refs, (r) => `#rss/all/${r.id}`, (r) => `\\[${r.n}\\]`) : ''
  return (
    <Dialog
      title="未读简报"
      description="把最近的未读文章按主题归纳成一页。只把标题和摘要发给你配置的 AI 模型。"
      onClose={onClose}
      footer={
        <>
          {d && gen === null && notesOn && (
            <button type="button" className="ui-btn mr-auto" onClick={() => setNote(linkRefs(d.content, d.refs, (r) => r.url, (r) => r.title.replace(/[[\]]/g, ' ') || '原文'))}>
              <NotebookPen className="h-3.5 w-3.5" /> 存为笔记
            </button>
          )}
          {gen !== null ? (
            <button type="button" className="ui-btn" onClick={() => abort.current?.abort()}>
              <Square className="h-3 w-3" /> 停止
            </button>
          ) : (
            <button type="button" className={`ui-btn ${d ? '' : 'ui-btn-primary'}`} disabled={!info?.candidates || !info.configured} onClick={() => void generate()}>
              {d ? <RefreshCw className="h-3.5 w-3.5" /> : <Sparkles className="h-3.5 w-3.5" />} {d ? '重新生成' : '生成简报'}
            </button>
          )}
        </>
      }
    >
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <select className="ui-input w-auto" aria-label="范围" value={folder} disabled={gen !== null} onChange={(e) => setFolder(e.target.value)}>
          <option value="">全部订阅</option>
          {folders.map((f) => (
            <option key={f} value={f}>
              {f}
            </option>
          ))}
        </select>
        <select className="ui-input w-auto" aria-label="时间" value={days} disabled={gen !== null} onChange={(e) => setDays(Number(e.target.value))}>
          <option value={1}>最近 1 天</option>
          <option value={3}>最近 3 天</option>
        </select>
        {info && (
          <span className="text-[12px] text-muted">
            {info.total === 0 ? '没有未读文章' : info.total > info.candidates ? `${info.total} 篇未读，取最新的 ${info.candidates} 篇` : `${info.total} 篇未读`}
          </span>
        )}
      </div>
      {info && !info.configured && (
        <p className="mb-3 rounded-md bg-tone-warn-soft px-3 py-2 text-[12px] text-tone-warn">
          还没有配置 AI 模型。
          <button type="button" className="ml-1 underline" onClick={() => openPanelSettings('ai')}>
            去设置
          </button>
        </p>
      )}
      {error && <p className="mb-3 rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">{error}</p>}
      {shown ? (
        <>
          <div
            className="note-prose rss-ai-answer max-h-[55vh] overflow-y-auto text-[13.5px]"
            onClick={(e) => (e.target as Element).closest('a[href^="#rss/"]') && onClose()}
            dangerouslySetInnerHTML={{ __html: renderMarkdown(shown) }}
          />
          {gen === null && d && (
            <p className="mt-3 text-[11.5px] text-muted-soft">
              {formatTime(d.created_at)} 生成{d.model ? ` · ${d.model}` : ''} · 点编号打开文章
            </p>
          )}
        </>
      ) : gen !== null ? (
        <p className="flex items-center gap-2 py-6 text-[12px] text-muted">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在归纳…
        </p>
      ) : null}
      {note && <QuoteToNoteDialog markdown={note} newTitle={`未读简报 ${new Date().toLocaleDateString('sv')}`} title="存为笔记" description="简报会加到笔记末尾，编号换成原文链接。" onClose={() => setNote('')} />}
    </Dialog>
  )
}
