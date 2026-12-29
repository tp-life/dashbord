/** 加密附件只在当前页面的解锁会话内读取。临时对象地址不写入正文、浏览器持久缓存或同步载荷。 */
import { createContext, useContext, useEffect, useState, type RefObject } from 'react'
import { attachmentsManageApi, notesApi, unlockHeaders, type AttachmentIsolationPreview, type Note } from './api'
import { useShell } from './runtime'

export const AssetNoteContext = createContext('')
const protectedPath = /^\/api\/notes\/assets\/prot_[a-f0-9]{24}\.[a-z0-9]{1,10}$/

/**
 * 读取 src（string，模块内受保护地址）对应的 Blob，id（string）限定当前页面，signal 控制切页取消。
 * 返回 Promise<Blob>。只给固定格式的同源路径附加会话头，拒绝外链与重定向，防止文档内容窃取会话。
 */
async function readFile(src: string, id: string, signal: AbortSignal): Promise<Blob> {
  if (!protectedPath.test(src) || !id) throw new Error('请先解锁附件所属页面')
  const response = await fetch(src, {
    headers: { 'X-Note-ID': id, ...unlockHeaders(id) },
    cache: 'no-store',
    mode: 'same-origin',
    redirect: 'error',
    signal,
  })
  if (!response.ok) throw new Error(response.status === 423 ? '会话已过期，请重新解锁笔记' : '附件不可用，请检查本机副本或重新下载')
  return response.blob()
}

/**
 * 解析 src（string，图片或录音地址）在当前页面中的临时播放地址。
 * 返回普通 URL 或临时对象 URL 以及失败状态。等待时不设置 src，避免浏览器发起缺少解锁头的直接请求。
 */
export function useProtectedMedia(src: string) {
  const id = useContext(AssetNoteContext)
  const [result, setResult] = useState<{ src: string; id: string; url?: string; failed?: boolean }>()
  useEffect(() => {
    if (!protectedPath.test(src) || !id) return
    const controller = new AbortController()
    let url = ''
    void readFile(src, id, controller.signal).then((blob) => {
      if (controller.signal.aborted) return
      url = URL.createObjectURL(blob)
      setResult({ src, id, url })
    }).catch(() => {
      if (!controller.signal.aborted) setResult({ src, id, failed: true })
    })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [src, id])
  if (!protectedPath.test(src)) return { url: src }
  return result?.id === id && result.src === src ? result : { failed: !id, url: undefined }
}

/**
 * 为静态预览中由 Markdown 渲染的图片补充授权。root（RefObject）是已消毒 HTML 的容器，html（string）标识渲染版本。
 * 无返回值。新内容、切页或上锁时终止旧请求并撤销对象地址，失败仅提示该图片不可用。
 */
export function useProtectedPreview(root: RefObject<HTMLDivElement | null>, html: string) {
  const id = useContext(AssetNoteContext)
  useEffect(() => {
    if (!id || !root.current || !html.includes('/api/notes/assets/prot_')) return
    const controller = new AbortController()
    const urls: string[] = []
    for (const img of root.current.querySelectorAll<HTMLImageElement>('img[data-protected-src]')) {
      const src = img.dataset.protectedSrc || ''
      if (!protectedPath.test(src)) continue
      void readFile(src, id, controller.signal).then((blob) => {
        if (controller.signal.aborted) return
        img.src = URL.createObjectURL(blob)
        urls.push(img.src)
      }).catch(() => {
        if (!controller.signal.aborted) img.alt = '图片不可用，请重新解锁或下载'
      })
    }
    return () => {
      controller.abort()
      for (const url of urls) URL.revokeObjectURL(url)
    }
  }, [root, html, id])
}

/**
 * 在页面容器 root（RefObject）捕获加密附件链接，id（string）限定当前解锁页。
 * 无返回值。只有用户点击才读取大文件，失败以通知说明，重新锁定或离开页面时释放所有临时地址。
 */
export function useProtectedDownloads(root: RefObject<HTMLElement | null>, id: string) {
  const { notify } = useShell()
  useEffect(() => {
    const el = root.current
    if (!id || !el) return
    const controller = new AbortController()
    const urls = new Set<string>()
    /** 消费 click 事件 e（MouseEvent），仅拦截模块生成的受保护链接。无返回值，异步错误就地反馈。 */
    function onClick(e: MouseEvent) {
      const link = e.target instanceof Element ? e.target.closest('a') : null
      const href = link?.getAttribute('href') || ''
      const src = href.split('?')[0]
      if (!link || !protectedPath.test(src)) return
      e.preventDefault()
      e.stopPropagation()
      const params = new URLSearchParams(href.split('?')[1])
      void readFile(src, id, controller.signal).then((blob) => {
        if (controller.signal.aborted) return
        const url = URL.createObjectURL(blob)
        urls.add(url)
        // 仅允许明确的被动媒体类型直接预览，未知、HTML、SVG 一律下载，防止对象地址在同源执行脚本。
        const preview = /^(image\/(png|jpeg|webp|gif)|audio\/[\w.+-]+|video\/[\w.+-]+|application\/pdf|text\/plain)(;|$)/i.test(blob.type)
        const a = document.createElement('a')
        a.href = url
        a.rel = 'noopener noreferrer'
        if (link.hasAttribute('download') || params.get('download') === '1' || !preview) {
          a.download = link.download || params.get('filename') || src.split('/').pop() || '附件'
        } else a.target = '_blank'
        a.click()
        window.setTimeout(() => {
          if (urls.delete(url)) URL.revokeObjectURL(url)
        }, 60_000)
      }).catch((error: Error) => {
        if (!controller.signal.aborted) notify(error.message, true)
      })
    }
    el.addEventListener('click', onClick, true)
    return () => {
      controller.abort()
      el.removeEventListener('click', onClick, true)
      for (const url of urls) URL.revokeObjectURL(url)
    }
  }, [root, id, notify])
}

/**
 * 已解锁旧页的迁移入口。note 是当前笔记，saved 为是否已保存，onDone 在重读成功后更新编辑器。
 * 返回风险清单或空节点。提交携带预览版本，失败保持原引用，未保存和并发编辑不自动覆盖。
 */
export function LegacyAttachmentNotice({ note, saved, onDone }: { note: Note; saved: boolean; onDone: (n: Note) => void }) {
  const [preview, setPreview] = useState<AttachmentIsolationPreview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const id = note.id
  useEffect(() => {
    let live = true
    setError('')
    void attachmentsManageApi.previewIsolation(id).then((p) => {
      if (live) setPreview(p)
    }).catch((e: Error) => {
      if (live) setError(e.message)
    })
    return () => { live = false }
  }, [id, attempt])
  /** 执行已确认版本的迁移。无参数，返回 Promise<void>，版本冲突和缺失原件会提示重试。 */
  async function migrate() {
    if (!preview || !saved || busy) return
    setBusy(true)
    try {
      await attachmentsManageApi.isolate(id, preview.updated_at)
      const fresh = await notesApi.get(id)
      if (!fresh.unlocked) throw new Error('附件已迁移，请重新解锁页面')
      setPreview(undefined)
      onDone(fresh)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  if (!error && !preview?.files.length) return null
  return (
    <aside className="mb-3 rounded-lg border border-hairline bg-surface p-3 text-[13px] text-body">
      {error ? (
        <div role="alert">附件保护检查失败，{error} <button className="ui-btn ui-btn-sm" onClick={() => setAttempt((v) => v + 1)}>重新检查</button></div>
      ) : preview && (
        <details>
          <summary className="cursor-pointer">本页或历史版本仍引用 {preview.files.length} 个明文附件，查看迁移预览</summary>
          <ul className="my-2 max-h-32 overflow-auto font-mono text-xs">{preview.files.map((f) => <li key={f}>{f}</li>)}</ul>
          <p>为本页及历史版本创建加密副本。其他普通页面的共享原件及旧备份不会撤回。</p>
          {preview.external_count > 0 && <p>检测到 {preview.external_count} 处外部链接，原地址仍可能公开可读，不会自动删除或下载。</p>}
          <button className="ui-btn ui-btn-sm ui-btn-primary mt-2" disabled={busy || !saved} onClick={migrate}>
            {busy ? '正在加密…' : saved ? '确认迁移本页附件' : '请先保存本页'}
          </button>
        </details>
      )}
    </aside>
  )
}
