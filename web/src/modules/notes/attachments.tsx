import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Node, type Editor, type Range } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import {
  AlertCircle,
  Check,
  Download,
  ExternalLink,
  File,
  FileArchive,
  FileCode2,
  FileSpreadsheet,
  FileText,
  Film,
  Image as ImageIcon,
  Loader2,
  Mic,
  Music,
  Pause,
  Pencil,
  Play,
  RotateCcw,
  Square,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import {
  attachmentDownloadUrl,
  attachmentInlineUrl,
  formatDuration,
  formatFileSize,
  uploadAttachment,
  type UploadedAttachment,
} from './api'
import { Floating } from './rich'

// ---------------------------------------------------------------- helpers & markdown codecs

const AUDIO_EXT_RE = /\.(mp3|wav|m4a|aac|ogg|oga|opus|flac|amr|wma)$/i
const IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp)$/i
const PREVIEWABLE_EXT_RE = /\.(pdf|txt|md|csv|json|ya?ml|png|jpe?g|gif|webp|mp4|mov|webm)$/i
const SAFE_LOCAL_URL_RE = /^(?:\/api\/notes\/assets\/|assets\/)[a-f0-9]{24}\.[a-z0-9]{1,10}$/
const SAFE_DATA_URL_RE = /^data:[a-zA-Z0-9.+/-]+;base64,[A-Za-z0-9+/=]+$/

export function isSafeAttachUrl(raw: string): boolean {
  const u = (raw || '').trim()
  if (!u) return false
  if (SAFE_LOCAL_URL_RE.test(u) || SAFE_DATA_URL_RE.test(u)) return true
  return /^https?:\/\/[^\s"<>]+$/i.test(u)
}

export function isImageFile(file: File): boolean {
  const t = (file.type || '').toLowerCase()
  if (t.startsWith('image/') && t !== 'image/svg+xml') return true
  return !t && IMAGE_EXT_RE.test(file.name)
}

export function isAudioFile(file: File): boolean {
  const t = (file.type || '').toLowerCase()
  if (t.startsWith('audio/')) return true
  return AUDIO_EXT_RE.test(file.name)
}

export function escapeAttr(s: string): string {
  return String(s || '')
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

export function unescapeAttr(s: string): string {
  return String(s || '')
    .replace(/&quot;/g, '"')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&')
}

export interface AudioBlockAttrs {
  src: string
  name: string
  size: number
  duration: number
}

export interface FileBlockAttrs {
  src: string
  name: string
  size: number
  mime: string
}

export function audioBlockMarkdown(attrs: Partial<AudioBlockAttrs> & { src: string }): string {
  const parts = [`data-audio="${escapeAttr(attrs.src)}"`]
  if (attrs.name) parts.push(`data-name="${escapeAttr(attrs.name)}"`)
  if (attrs.size && attrs.size > 0) parts.push(`data-size="${Math.round(attrs.size)}"`)
  if (attrs.duration && attrs.duration > 0) parts.push(`data-duration="${Math.round(attrs.duration)}"`)
  return `<div ${parts.join(' ')}></div>`
}

export function fileBlockMarkdown(attrs: Partial<FileBlockAttrs> & { src: string }): string {
  const parts = [`data-file="${escapeAttr(attrs.src)}"`]
  if (attrs.name) parts.push(`data-name="${escapeAttr(attrs.name)}"`)
  if (attrs.size && attrs.size > 0) parts.push(`data-size="${Math.round(attrs.size)}"`)
  if (attrs.mime) parts.push(`data-mime="${escapeAttr(attrs.mime)}"`)
  return `<div ${parts.join(' ')}></div>`
}

function parseDataAttrs(rawAttrs: string): Record<string, string> {
  const out: Record<string, string> = {}
  const re = /\s+data-(audio|file|name|size|duration|mime)="([^"<>]*)"/g
  let m: RegExpExecArray | null
  while ((m = re.exec(rawAttrs))) {
    out[m[1]] = unescapeAttr(m[2])
  }
  return out
}

export function parseAudioAttrsString(rawAttrs: string): AudioBlockAttrs | null {
  const attrs = parseDataAttrs(rawAttrs)
  const src = (attrs.audio || '').trim()
  if (!isSafeAttachUrl(src)) return null
  return {
    src,
    name: attrs.name || '语音备忘',
    size: Number(attrs.size) || 0,
    duration: Number(attrs.duration) || 0,
  }
}

export function parseFileAttrsString(rawAttrs: string): FileBlockAttrs | null {
  const attrs = parseDataAttrs(rawAttrs)
  const src = (attrs.file || '').trim()
  if (!isSafeAttachUrl(src)) return null
  return {
    src,
    name: attrs.name || '附件文件',
    size: Number(attrs.size) || 0,
    mime: attrs.mime || '',
  }
}

export function pickFiles(opts?: { accept?: string; multiple?: boolean }): Promise<File[]> {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    if (opts?.accept) input.accept = opts.accept
    input.multiple = opts?.multiple ?? true
    input.onchange = () => resolve(Array.from(input.files || []))
    input.click()
  })
}

export function defaultVoiceName(d = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `语音 ${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fileExt(name: string): string {
  const m = /\.([a-z0-9]{1,10})$/i.exec(name.trim())
  return m ? m[1].toUpperCase() : ''
}

function pickFileIcon(name: string, mime: string) {
  const ext = fileExt(name).toLowerCase()
  const m = (mime || '').toLowerCase()
  if (m.startsWith('image/') || ['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg'].includes(ext)) return ImageIcon
  if (m.startsWith('video/') || ['mp4', 'mov', 'mkv', 'webm', 'avi'].includes(ext)) return Film
  if (m.startsWith('audio/') || ['mp3', 'wav', 'm4a', 'aac', 'ogg', 'flac', 'opus'].includes(ext)) return Music
  if (['zip', 'tar', 'gz', 'tgz', '7z', 'rar', 'bz2', 'xz'].includes(ext) || m.includes('zip') || m.includes('compressed')) return FileArchive
  if (['csv', 'xls', 'xlsx', 'numbers'].includes(ext) || m.includes('spreadsheet') || m.includes('excel')) return FileSpreadsheet
  if (['json', 'yaml', 'yml', 'xml', 'js', 'ts', 'tsx', 'jsx', 'go', 'py', 'rs', 'sh', 'sql', 'css', 'html'].includes(ext)) return FileCode2
  if (['pdf', 'doc', 'docx', 'txt', 'md', 'rtf', 'ppt', 'pptx'].includes(ext) || m.includes('pdf') || m.startsWith('text/')) return FileText
  return File
}

function canPreviewInline(name: string, mime: string): boolean {
  const m = (mime || '').toLowerCase()
  if (m.includes('html') || m.includes('svg') || m.includes('javascript') || m.includes('xml')) return false
  if (m === 'application/pdf' || m.startsWith('text/plain') || m.startsWith('image/') || m.startsWith('video/')) return true
  return PREVIEWABLE_EXT_RE.test(name)
}

// ---------------------------------------------------------------- Audio block UI & TipTap node

export function AudioBlockCard({
  src,
  name,
  size,
  duration,
  editable,
  onRename,
  onDurationLoaded,
  onDelete,
}: {
  src: string
  name: string
  size?: number
  duration?: number
  editable?: boolean
  onRename?: (nextName: string) => void
  onDurationLoaded?: (sec: number) => void
  onDelete?: () => void
}) {
  const [editingName, setEditingName] = useState(false)
  const [draft, setDraft] = useState(name)
  const [metaDur, setMetaDur] = useState(duration || 0)
  const [loadErr, setLoadErr] = useState(false)
  const audioRef = useRef<HTMLAudioElement | null>(null)

  useEffect(() => {
    setDraft(name)
  }, [name])
  useEffect(() => {
    if (duration && duration > 0) setMetaDur(duration)
  }, [duration])
  useEffect(() => {
    setLoadErr(false)
  }, [src])

  const displayName = name || '语音备忘'
  const dlUrl = attachmentDownloadUrl(src, displayName)
  const durLabel = formatDuration(metaDur)
  const sizeLabel = formatFileSize(size)

  const commitName = () => {
    const cleaned = draft.trim()
    setEditingName(false)
    if (cleaned && cleaned !== name) onRename?.(cleaned)
    else setDraft(name)
  }

  return (
    <div className="my-2 overflow-hidden rounded-xl border border-hairline bg-canvas p-3 shadow-xs">
      <div className="mb-2 flex items-center gap-2">
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary-soft text-primary-ink">
          <Mic className="h-3.5 w-3.5" />
        </span>
        <div className="min-w-0 flex-1">
          {editingName ? (
            <form
              className="flex items-center gap-1"
              onSubmit={(e) => {
                e.preventDefault()
                commitName()
              }}
            >
              <input
                autoFocus
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                onBlur={commitName}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    setDraft(name)
                    setEditingName(false)
                  }
                }}
                className="ui-input ui-input-sm h-7 flex-1 text-[13px]"
                aria-label="语音名称"
              />
              <button type="submit" className="ui-icon-btn h-7 w-7" aria-label="保存名称">
                <Check className="h-3.5 w-3.5" />
              </button>
            </form>
          ) : (
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
              <span className="truncate text-[13.5px] font-medium text-ink">{displayName}</span>
              {(durLabel || sizeLabel) && (
                <span className="font-mono text-[11.5px] tabular-nums text-muted">
                  {[durLabel, sizeLabel].filter(Boolean).join(' · ')}
                </span>
              )}
            </div>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          {editable && onRename && !editingName && (
            <button
              type="button"
              onClick={() => setEditingName(true)}
              title="重命名语音"
              aria-label="重命名语音"
              className="ui-icon-btn h-7 w-7"
            >
              <Pencil className="h-3.5 w-3.5" />
            </button>
          )}
          <a
            href={dlUrl}
            download={displayName}
            rel="noopener noreferrer"
            title="下载音频"
            aria-label="下载音频"
            className="ui-icon-btn h-7 w-7"
          >
            <Download className="h-3.5 w-3.5" />
          </a>
          {editable && onDelete && (
            <button
              type="button"
              onClick={onDelete}
              title="移除语音块"
              aria-label="移除语音块"
              className="ui-icon-btn h-7 w-7 hover:text-tone-error"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      {loadErr ? (
        <div className="flex items-center gap-2 rounded-lg border border-dashed border-hairline bg-surface px-3 py-2 text-[12px] text-muted">
          <AlertCircle className="h-4 w-4 shrink-0 text-tone-warn" />
          <span>
            无法加载音频文件{src.startsWith('/api/notes/assets/') ? '（仅保存在原设备本机；如需多端播放请在笔记设置中配置对象存储）' : '，请检查网络或文件地址'}
          </span>
        </div>
      ) : (
        <audio
          ref={audioRef}
          controls
          preload="metadata"
          src={src}
          className="block h-9 w-full"
          onLoadedMetadata={(e) => {
            const d = e.currentTarget.duration
            if (Number.isFinite(d) && d > 0) {
              const sec = Math.round(d)
              setMetaDur(sec)
              if (!duration && sec > 0) onDurationLoaded?.(sec)
            }
          }}
          onError={() => setLoadErr(true)}
        />
      )}
    </div>
  )
}

function AudioBlockView({ node, updateAttributes, deleteNode, editor }: NodeViewProps) {
  const src = String(node.attrs.src || '')
  const name = String(node.attrs.name || '语音备忘')
  const size = Number(node.attrs.size) || 0
  const duration = Number(node.attrs.duration) || 0
  return (
    <NodeViewWrapper contentEditable={false} data-audio-block={src}>
      <AudioBlockCard
        src={src}
        name={name}
        size={size}
        duration={duration}
        editable={editor.isEditable}
        onRename={(nextName) => editor.isEditable && updateAttributes({ name: nextName })}
        onDurationLoaded={(sec) => {
          if (editor.isEditable && !duration && sec > 0) updateAttributes({ duration: sec })
        }}
        onDelete={deleteNode}
      />
    </NodeViewWrapper>
  )
}

const AUDIO_BLOCK_RE = /^ {0,3}<div((?:\s+data-(?:audio|name|size|duration)="[^"<>]*")+)\s*><\/div>[ \t]*(?:\n+|$)/

export const AudioBlock = Node.create({
  name: 'audioBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return {
      src: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-audio') || '',
        renderHTML: (a: { src: string }) => ({ 'data-audio': a.src || '' }),
      },
      name: {
        default: '语音备忘',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-name') || '语音备忘',
        renderHTML: (a: { name: string }) => (a.name ? { 'data-name': a.name } : {}),
      },
      size: {
        default: 0,
        parseHTML: (el: HTMLElement) => Number(el.getAttribute('data-size')) || 0,
        renderHTML: (a: { size: number }) => (a.size > 0 ? { 'data-size': String(a.size) } : {}),
      },
      duration: {
        default: 0,
        parseHTML: (el: HTMLElement) => Number(el.getAttribute('data-duration')) || 0,
        renderHTML: (a: { duration: number }) => (a.duration > 0 ? { 'data-duration': String(a.duration) } : {}),
      },
    }
  },
  parseHTML() {
    return [
      {
        tag: 'div[data-audio]',
        getAttrs: (el: HTMLElement) => (isSafeAttachUrl(el.getAttribute('data-audio') || '') ? null : false),
      },
    ]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(AudioBlockView)
  },
  markdownTokenizer: {
    name: 'audioBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-audio='),
    tokenize(src: string) {
      const m = AUDIO_BLOCK_RE.exec(src)
      if (!m) return undefined
      const parsed = parseAudioAttrsString(m[1])
      if (!parsed) return undefined
      return { type: 'audioBlock', raw: m[0], ...parsed }
    },
  },
  parseMarkdown: (token: any, helpers: any) =>
    helpers.createNode('audioBlock', {
      src: token.src || '',
      name: token.name || '语音备忘',
      size: Number(token.size) || 0,
      duration: Number(token.duration) || 0,
    }),
  renderMarkdown: (node: any) =>
    audioBlockMarkdown({
      src: node.attrs?.src || '',
      name: node.attrs?.name || '',
      size: Number(node.attrs?.size) || 0,
      duration: Number(node.attrs?.duration) || 0,
    }),
} as any)

// ---------------------------------------------------------------- File block UI & TipTap node

export function FileBlockCard({
  src,
  name,
  size,
  mime,
  editable,
  onDelete,
}: {
  src: string
  name: string
  size?: number
  mime?: string
  editable?: boolean
  onDelete?: () => void
}) {
  const displayName = name || '附件文件'
  const Icon = useMemo(() => pickFileIcon(displayName, mime || ''), [displayName, mime])
  const ext = fileExt(displayName)
  const sizeLabel = formatFileSize(size)
  const dlUrl = attachmentDownloadUrl(src, displayName)
  const openUrl = attachmentInlineUrl(src, displayName)
  const previewable = canPreviewInline(displayName, mime || '')

  return (
    <div className="my-2 flex items-center gap-3 rounded-xl border border-hairline bg-canvas px-3.5 py-2.5 shadow-xs transition-colors hover:border-hairline-strong">
      <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-surface text-body">
        <Icon className="h-4.5 w-4.5" />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <a
            href={previewable ? openUrl : dlUrl}
            target={previewable ? '_blank' : undefined}
            download={previewable ? undefined : displayName}
            rel="noopener noreferrer"
            className="truncate text-[13.5px] font-medium text-ink no-underline hover:underline"
          >
            {displayName}
          </a>
        </div>
        <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted">
          {ext && <span className="rounded bg-surface px-1.5 py-px font-mono text-[10.5px] text-body">{ext}</span>}
          {sizeLabel && <span className="font-mono tabular-nums">{sizeLabel}</span>}
          {src.startsWith('/api/notes/assets/') && <span className="text-muted-soft">· 本机保存</span>}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-1">
        {previewable && (
          <a
            href={openUrl}
            target="_blank"
            rel="noopener noreferrer"
            title="新标签页预览"
            aria-label="新标签页预览"
            className="ui-icon-btn h-7 w-7"
          >
            <ExternalLink className="h-3.5 w-3.5" />
          </a>
        )}
        <a
          href={dlUrl}
          download={displayName}
          rel="noopener noreferrer"
          title="下载文件"
          aria-label="下载文件"
          className="ui-btn ui-btn-sm h-7 px-2.5 text-[12px] no-underline"
        >
          <Download className="h-3.5 w-3.5" />
          <span className="hidden sm:inline">下载</span>
        </a>
        {editable && onDelete && (
          <button
            type="button"
            onClick={onDelete}
            title="移除文件块"
            aria-label="移除文件块"
            className="ui-icon-btn h-7 w-7 hover:text-tone-error"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        )}
      </div>
    </div>
  )
}

function FileBlockView({ node, deleteNode, editor }: NodeViewProps) {
  return (
    <NodeViewWrapper contentEditable={false} data-file-block={String(node.attrs.src || '')}>
      <FileBlockCard
        src={String(node.attrs.src || '')}
        name={String(node.attrs.name || '附件文件')}
        size={Number(node.attrs.size) || 0}
        mime={String(node.attrs.mime || '')}
        editable={editor.isEditable}
        onDelete={deleteNode}
      />
    </NodeViewWrapper>
  )
}

const FILE_BLOCK_RE = /^ {0,3}<div((?:\s+data-(?:file|name|size|mime)="[^"<>]*")+)\s*><\/div>[ \t]*(?:\n+|$)/

export const FileBlock = Node.create({
  name: 'fileBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  addAttributes() {
    return {
      src: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-file') || '',
        renderHTML: (a: { src: string }) => ({ 'data-file': a.src || '' }),
      },
      name: {
        default: '附件文件',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-name') || '附件文件',
        renderHTML: (a: { name: string }) => (a.name ? { 'data-name': a.name } : {}),
      },
      size: {
        default: 0,
        parseHTML: (el: HTMLElement) => Number(el.getAttribute('data-size')) || 0,
        renderHTML: (a: { size: number }) => (a.size > 0 ? { 'data-size': String(a.size) } : {}),
      },
      mime: {
        default: '',
        parseHTML: (el: HTMLElement) => el.getAttribute('data-mime') || '',
        renderHTML: (a: { mime: string }) => (a.mime ? { 'data-mime': a.mime } : {}),
      },
    }
  },
  parseHTML() {
    return [
      {
        tag: 'div[data-file]',
        getAttrs: (el: HTMLElement) => (isSafeAttachUrl(el.getAttribute('data-file') || '') ? null : false),
      },
    ]
  },
  renderHTML({ HTMLAttributes }: any) {
    return ['div', HTMLAttributes]
  },
  addNodeView() {
    return ReactNodeViewRenderer(FileBlockView)
  },
  markdownTokenizer: {
    name: 'fileBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-file='),
    tokenize(src: string) {
      const m = FILE_BLOCK_RE.exec(src)
      if (!m) return undefined
      const parsed = parseFileAttrsString(m[1])
      if (!parsed) return undefined
      return { type: 'fileBlock', raw: m[0], ...parsed }
    },
  },
  parseMarkdown: (token: any, helpers: any) =>
    helpers.createNode('fileBlock', {
      src: token.src || '',
      name: token.name || '附件文件',
      size: Number(token.size) || 0,
      mime: token.mime || '',
    }),
  renderMarkdown: (node: any) =>
    fileBlockMarkdown({
      src: node.attrs?.src || '',
      name: node.attrs?.name || '',
      size: Number(node.attrs?.size) || 0,
      mime: node.attrs?.mime || '',
    }),
} as any)

// ---------------------------------------------------------------- Editor insertion helpers

export function insertAudioBlock(editor: Editor, att: UploadedAttachment, duration = 0, range?: Range) {
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c)
    .insertContent([
      {
        type: 'audioBlock',
        attrs: {
          src: att.url,
          name: att.name,
          size: att.size,
          duration: Math.max(0, Math.round(duration)),
        },
      },
      { type: 'paragraph' },
    ])
    .run()
}

export function insertFileBlock(editor: Editor, att: UploadedAttachment, range?: Range) {
  const c = editor.chain().focus()
  ;(range ? c.deleteRange(range) : c)
    .insertContent([
      {
        type: 'fileBlock',
        attrs: {
          src: att.url,
          name: att.name,
          size: att.size,
          mime: att.mime,
        },
      },
      { type: 'paragraph' },
    ])
    .run()
}

// ---------------------------------------------------------------- Voice Recorder component

function pickRecorderMime(): { mime: string; ext: string } {
  if (typeof MediaRecorder === 'undefined') return { mime: '', ext: 'webm' }
  const candidates: [string, string][] = [
    ['audio/webm;codecs=opus', 'webm'],
    ['audio/webm', 'webm'],
    ['audio/mp4', 'm4a'],
    ['audio/ogg;codecs=opus', 'ogg'],
    ['audio/ogg', 'ogg'],
  ]
  for (const [mime, ext] of candidates) {
    if (typeof MediaRecorder.isTypeSupported === 'function' && MediaRecorder.isTypeSupported(mime)) {
      return { mime, ext }
    }
  }
  return { mime: '', ext: 'webm' }
}

export interface VoiceRecordResult {
  attachment: UploadedAttachment
  duration: number
}

export function VoiceRecorderBox({
  autoStart = false,
  onUploaded,
  onCancel,
}: {
  autoStart?: boolean
  onUploaded: (res: VoiceRecordResult) => void
  onCancel?: () => void
}) {
  const [stage, setStage] = useState<'idle' | 'recording' | 'paused' | 'preview' | 'uploading'>('idle')
  const [elapsedSec, setElapsedSec] = useState(0)
  const [level, setLevel] = useState(0)
  const [error, setError] = useState('')
  const [blob, setBlob] = useState<Blob | null>(null)
  const [previewUrl, setPreviewUrl] = useState('')
  const [ext, setExt] = useState('webm')
  const [name, setName] = useState(() => defaultVoiceName())

  const recorderRef = useRef<MediaRecorder | null>(null)
  const streamRef = useRef<MediaStream | null>(null)
  const chunksRef = useRef<Blob[]>([])
  const timerRef = useRef<ReturnType<typeof setInterval> | undefined>(undefined)
  const elapsedMsRef = useRef(0)
  const lastTickRef = useRef(0)
  const rafRef = useRef<number | null>(null)
  const audioCtxRef = useRef<AudioContext | null>(null)
  const uploadAfterStopRef = useRef(false)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  const canRecord =
    typeof navigator !== 'undefined' &&
    Boolean(navigator.mediaDevices?.getUserMedia) &&
    typeof MediaRecorder !== 'undefined'

  const mountedRef = useRef(true)

  const cleanupMedia = useCallback(() => {
    clearInterval(timerRef.current)
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current)
      rafRef.current = null
    }
    if (audioCtxRef.current) {
      audioCtxRef.current.close().catch(() => {})
      audioCtxRef.current = null
    }
    if (recorderRef.current && recorderRef.current.state !== 'inactive') {
      try {
        recorderRef.current.onstop = null
        recorderRef.current.ondataavailable = null
        recorderRef.current.stop()
      } catch {
        // ignore recorder teardown errors
      }
    }
    if (streamRef.current) {
      streamRef.current.getTracks().forEach((t) => t.stop())
      streamRef.current = null
    }
    recorderRef.current = null
    if (mountedRef.current) setLevel(0)
  }, [])

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      cleanupMedia()
    }
  }, [cleanupMedia])

  useEffect(() => {
    return () => {
      if (previewUrl) URL.revokeObjectURL(previewUrl)
    }
  }, [previewUrl])

  const uploadRecorded = useCallback(
    async (audioBlob: Blob, audioExt: string, displayTitle: string, durationSec: number) => {
      setStage('uploading')
      setError('')
      try {
        const cleanTitle = (displayTitle || defaultVoiceName()).trim()
        const fileName = cleanTitle.toLowerCase().endsWith('.' + audioExt) ? cleanTitle : `${cleanTitle}.${audioExt}`
        const att = await uploadAttachment(audioBlob, { filename: fileName, kind: 'audio' })
        // Keep clean title without forced extension if user left default title
        onUploaded({ attachment: { ...att, name: cleanTitle }, duration: durationSec })
      } catch (e: any) {
        setError('上传语音失败：' + (e?.message || '请稍后重试'))
        setStage('preview')
      }
    },
    [onUploaded],
  )

  const startRecording = useCallback(async () => {
    setError('')
    if (!canRecord) {
      setError('当前浏览器环境不支持麦克风录音（局域网非 HTTPS 环境下浏览器会禁用麦克风），可直接上传本地音频文件。')
      return
    }
    try {
      cleanupMedia()
      if (previewUrl) {
        URL.revokeObjectURL(previewUrl)
        setPreviewUrl('')
      }
      setBlob(null)
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
      if (!mountedRef.current) {
        // Component unmounted while awaiting microphone permission/device init: release hardware immediately.
        stream.getTracks().forEach((t) => t.stop())
        return
      }
      streamRef.current = stream
      const chosen = pickRecorderMime()
      setExt(chosen.ext)
      const rec = chosen.mime ? new MediaRecorder(stream, { mimeType: chosen.mime }) : new MediaRecorder(stream)
      recorderRef.current = rec
      chunksRef.current = []
      elapsedMsRef.current = 0
      lastTickRef.current = Date.now()
      uploadAfterStopRef.current = false
      const title = defaultVoiceName()
      setName(title)
      setElapsedSec(0)

      // Live microphone volume meter (best-effort; silently skipped if unavailable)
      try {
        const Ctx = window.AudioContext || (window as any).webkitAudioContext
        if (Ctx) {
          const ctx: AudioContext = new Ctx()
          audioCtxRef.current = ctx
          const src = ctx.createMediaStreamSource(stream)
          const analyser = ctx.createAnalyser()
          analyser.fftSize = 256
          src.connect(analyser)
          const data = new Uint8Array(analyser.frequencyBinCount)
          const pump = () => {
            analyser.getByteTimeDomainData(data)
            let sum = 0
            for (let i = 0; i < data.length; i++) {
              const v = (data[i] - 128) / 128
              sum += v * v
            }
            const rms = Math.sqrt(sum / data.length)
            setLevel(Math.min(1, rms * 3.8))
            rafRef.current = requestAnimationFrame(pump)
          }
          rafRef.current = requestAnimationFrame(pump)
        }
      } catch {
        // ignore audio meter errors
      }

      rec.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) chunksRef.current.push(ev.data)
      }
      rec.onstop = () => {
        if (!mountedRef.current) {
          cleanupMedia()
          return
        }
        const durSec = Math.max(1, Math.round(elapsedMsRef.current / 1000))
        const mimeType = rec.mimeType || chosen.mime || 'audio/webm'
        const outBlob = new Blob(chunksRef.current, { type: mimeType })
        const shouldUpload = uploadAfterStopRef.current
        cleanupMedia()
        if (!outBlob.size) {
          setError('没有录到音频数据，请重试')
          setStage('idle')
          return
        }
        setBlob(outBlob)
        setElapsedSec(durSec)
        const nextUrl = URL.createObjectURL(outBlob)
        setPreviewUrl(nextUrl)
        if (shouldUpload) {
          void uploadRecorded(outBlob, chosen.ext, title, durSec)
        } else {
          setStage('preview')
        }
      }

      rec.start(250)
      setStage('recording')
      timerRef.current = setInterval(() => {
        const now = Date.now()
        if (recorderRef.current?.state === 'recording') {
          elapsedMsRef.current += now - lastTickRef.current
          setElapsedSec(Math.floor(elapsedMsRef.current / 1000))
        }
        lastTickRef.current = now
      }, 200)
    } catch (e: any) {
      cleanupMedia()
      if (e?.name === 'NotAllowedError' || e?.name === 'PermissionDeniedError') {
        setError('麦克风权限被拒绝，请在浏览器地址栏允许麦克风访问，或直接上传本地音频。')
      } else if (e?.name === 'NotFoundError') {
        setError('未检测到可用的麦克风设备，可直接上传本地音频文件。')
      } else {
        setError('无法启动录音：' + (e?.message || '未知错误'))
      }
      setStage('idle')
    }
  }, [canRecord, cleanupMedia, previewUrl, uploadRecorded])

  useEffect(() => {
    if (autoStart && canRecord) {
      void startRecording()
    }
    // run once on mount when autoStart is requested
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const togglePause = () => {
    const rec = recorderRef.current
    if (!rec) return
    if (rec.state === 'recording' && typeof rec.pause === 'function') {
      elapsedMsRef.current += Date.now() - lastTickRef.current
      rec.pause()
      setStage('paused')
    } else if (rec.state === 'paused' && typeof rec.resume === 'function') {
      lastTickRef.current = Date.now()
      rec.resume()
      setStage('recording')
    }
  }

  const stopRecording = (uploadImmediately: boolean) => {
    const rec = recorderRef.current
    if (!rec || rec.state === 'inactive') return
    if (rec.state === 'recording') {
      elapsedMsRef.current += Date.now() - lastTickRef.current
    }
    uploadAfterStopRef.current = uploadImmediately
    rec.stop()
  }

  const handleLocalAudio = async (file: File) => {
    setStage('uploading')
    setError('')
    try {
      const att = await uploadAttachment(file, { filename: file.name, kind: 'audio' })
      onUploaded({ attachment: att, duration: 0 })
    } catch (e: any) {
      setError('音频上传失败：' + (e?.message || '请稍后重试'))
      setStage('idle')
    } finally {
      if (fileInputRef.current) fileInputRef.current.value = ''
    }
  }

  const bars = [0.45, 0.75, 1, 0.85, 0.6, 0.95, 0.7, 1, 0.8, 0.55, 0.9, 0.65]

  return (
    <div className="space-y-3">
      <input
        ref={fileInputRef}
        type="file"
        accept="audio/*"
        className="hidden"
        onChange={(e) => {
          const f = e.target.files?.[0]
          if (f) void handleLocalAudio(f)
        }}
      />

      {error && (
        <div className="flex items-start gap-2 rounded-lg bg-tone-error-soft px-2.5 py-2 text-[12px] leading-relaxed text-tone-error">
          <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {stage === 'idle' && (
        <div className="space-y-2.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12.5px] font-medium text-ink">录制语音备忘</span>
            {onCancel && (
              <button type="button" onClick={onCancel} className="ui-icon-btn h-6 w-6" aria-label="关闭">
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void startRecording()}
              className="ui-btn ui-btn-primary flex-1 justify-center"
            >
              <Mic className="h-3.5 w-3.5" /> 开始录音
            </button>
            <button
              type="button"
              onClick={() => fileInputRef.current?.click()}
              className="ui-btn justify-center"
              title="从本地选择 MP3/M4A/WAV 等音频文件"
            >
              <Upload className="h-3.5 w-3.5" /> 上传音频
            </button>
          </div>
          <p className="text-[11px] text-muted-soft">录音会保存到当前笔记存储后端，支持随时回放与下载。</p>
        </div>
      )}

      {(stage === 'recording' || stage === 'paused') && (
        <div className="space-y-3">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className={`h-2.5 w-2.5 rounded-full ${stage === 'recording' ? 'animate-pulse bg-tone-error-bright' : 'bg-tone-warn-bright'}`} />
              <span className="text-[12.5px] font-medium text-ink">{stage === 'recording' ? '正在录音…' : '已暂停'}</span>
            </div>
            <span className="font-mono text-[14px] font-semibold tabular-nums text-ink">{formatDuration(elapsedSec) || '00:00'}</span>
          </div>

          <div className="flex h-8 items-center justify-center gap-1 rounded-lg border border-hairline-soft bg-surface px-3" aria-hidden="true">
            {bars.map((w, i) => {
              const h = stage === 'recording' ? Math.max(18, Math.min(100, Math.round(level * 100 * w + 16))) : 18
              return (
                <span
                  key={i}
                  className="w-1 rounded-full bg-primary transition-[height] duration-100"
                  style={{ height: `${h}%`, opacity: stage === 'recording' ? 0.85 : 0.3 }}
                />
              )
            })}
          </div>

          <div className="flex items-center gap-1.5">
            {typeof recorderRef.current?.pause === 'function' && (
              <button type="button" onClick={togglePause} className="ui-btn ui-btn-sm">
                {stage === 'recording' ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
                {stage === 'recording' ? '暂停' : '继续'}
              </button>
            )}
            <button type="button" onClick={() => stopRecording(false)} className="ui-btn ui-btn-sm">
              <Square className="h-3 w-3" /> 试听
            </button>
            <button type="button" onClick={() => stopRecording(true)} className="ui-btn ui-btn-primary ui-btn-sm ml-auto">
              <Check className="h-3.5 w-3.5" /> 完成并插入
            </button>
          </div>
          {onCancel && (
            <button
              type="button"
              onClick={() => {
                cleanupMedia()
                onCancel()
              }}
              className="w-full text-center text-[11.5px] text-muted hover:text-ink"
            >
              取消并丢弃录音
            </button>
          )}
        </div>
      )}

      {stage === 'preview' && blob && (
        <div className="space-y-2.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12.5px] font-medium text-ink">录音预览</span>
            <span className="font-mono text-[11.5px] tabular-nums text-muted">
              {[formatDuration(elapsedSec), formatFileSize(blob.size)].filter(Boolean).join(' · ')}
            </span>
          </div>
          {previewUrl && <audio controls src={previewUrl} className="block h-9 w-full" />}
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="语音标题"
            className="ui-input ui-input-sm w-full text-[12.5px]"
            aria-label="语音标题"
          />
          <div className="flex items-center justify-between gap-2">
            <button type="button" onClick={() => void startRecording()} className="ui-btn ui-btn-sm">
              <RotateCcw className="h-3.5 w-3.5" /> 重录
            </button>
            <div className="flex items-center gap-1.5">
              {onCancel && (
                <button type="button" onClick={onCancel} className="ui-btn ui-btn-sm">
                  取消
                </button>
              )}
              <button
                type="button"
                onClick={() => void uploadRecorded(blob, ext, name, elapsedSec)}
                className="ui-btn ui-btn-primary ui-btn-sm"
              >
                <Check className="h-3.5 w-3.5" /> 插入笔记
              </button>
            </div>
          </div>
        </div>
      )}

      {stage === 'uploading' && (
        <div className="flex items-center justify-center gap-2 py-4 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin text-primary" /> 正在保存语音…
        </div>
      )}
    </div>
  )
}

/** Floating voice recorder popover anchored at the editor caret or toolbar button. */
export function VoiceRecorderPanel({
  rect,
  editor,
  onClose,
}: {
  rect: DOMRect
  editor: Editor
  onClose: () => void
}) {
  return (
    <Floating rect={rect} onClose={onClose} width={340}>
      <VoiceRecorderBox
        onCancel={onClose}
        onUploaded={({ attachment, duration }) => {
          insertAudioBlock(editor, attachment, duration)
          onClose()
        }}
      />
    </Floating>
  )
}
