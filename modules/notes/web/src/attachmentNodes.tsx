/** 富文本节点只保存稳定的受管 URL，不能将临时对象地址写入 Markdown。 */
import { useProtectedMedia } from './protectedAttachments'
import { Node, type Editor, type Range } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import type { UploadedAttachment } from './api'
import { AudioBlockCard, audioBlockMarkdown, FileBlockCard, fileBlockMarkdown, isSafeAttachUrl, parseAudioAttrsString, parseFileAttrsString, VoiceRecorderBox } from './attachments'
import { Floating } from './rich'

/*
 * Tiptap side of the audio / file blocks. Kept apart from attachments.tsx so that code that only
 * needs the cards and Markdown helpers (quick note on the home page, mobile capture) does not pull
 * the whole editor into the entry bundle: import this file from the block editor only.
 */

/** 用节点属性（NodeViewProps）构造图片视图。展示失败时使用替代文字，序列化仍由原生 Image 扩展处理。 */
export function ManagedImageView({ node }: NodeViewProps) {
  const media = useProtectedMedia(String(node.attrs.src || ''))
  return <NodeViewWrapper as="span" contentEditable={false}><img src={media.url} alt={media.failed ? '图片不可用，请重新解锁或下载' : node.attrs.alt || ''} title={node.attrs.title || undefined} width={node.attrs.width || undefined} height={node.attrs.height || undefined} /></NodeViewWrapper>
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

/** 接收 noteId（string，所属页面）、rect（DOMRect，锚点）、编辑器与关闭回调。返回录音浮层，录音失败由内部控件提示。 */
export function VoiceRecorderPanel({
  noteId,
  rect,
  editor,
  onClose,
}: {
  noteId?: string
  rect: DOMRect
  editor: Editor
  onClose: () => void
}) {
  return (
    <Floating rect={rect} onClose={onClose} width={340}>
      <VoiceRecorderBox
        noteId={noteId}
        onCancel={onClose}
        onUploaded={({ attachment, duration }) => {
          insertAudioBlock(editor, attachment, duration)
          onClose()
        }}
      />
    </Floating>
  )
}
