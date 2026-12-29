import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Eye, EyeOff, Loader2, Lock } from 'lucide-react'
import { Dialog, Field } from './runtime'
import { useShell } from './runtime'
import { lockApi, noteTitle, type Note } from './api'

function PasswordInput({ value, onChange, autoFocus, placeholder, autoComplete = 'current-password' }: { value: string; onChange: (v: string) => void; autoFocus?: boolean; placeholder?: string; autoComplete?: string }) {
  const [show, setShow] = useState(false)
  return (
    <div className="relative">
      <input
        type={show ? 'text' : 'password'}
        value={value}
        autoFocus={autoFocus}
        autoComplete={autoComplete}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value)}
        className="ui-input pr-9"
      />
      <button type="button" tabIndex={-1} aria-label={show ? '隐藏密码' : '显示密码'} onClick={() => setShow((v) => !v)} className="absolute right-1.5 top-1/2 flex h-6 w-6 -translate-y-1/2 items-center justify-center rounded text-muted hover:text-ink">
        {show ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
      </button>
    </div>
  )
}

/** Shown instead of the page while a locked note is not unlocked in this tab. */
export function LockScreen({ note, onUnlocked }: { note: Note; onUnlocked: (n: Note) => void }) {
  const [pw, setPw] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!pw || busy) return
    setBusy(true)
    setErr('')
    try {
      onUnlocked(await lockApi.unlock(note.id, pw))
    } catch (e: any) {
      setErr(e.message)
      setBusy(false)
    }
  }
  return (
    <div className="mx-auto mt-16 max-w-sm">
      <form onSubmit={submit} className="ui-card px-6 py-7 text-center">
        <div className="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-primary/10 text-primary">
          <Lock className="h-5 w-5" />
        </div>
        <h2 className="text-[16px] font-semibold text-ink">
          {note.icon && <span className="mr-1">{note.icon}</span>}
          {noteTitle(note)}
        </h2>
        <p className="mt-1 text-[13px] text-muted">这篇笔记已加密，输入密码后查看和编辑。</p>
        <div className="mt-5 text-left">
          <PasswordInput value={pw} onChange={setPw} autoFocus placeholder="密码" />
        </div>
        {err && <div className="mt-2 text-left text-[12px] text-tone-error">{err}</div>}
        <button type="submit" disabled={!pw || busy} className="ui-btn ui-btn-primary mt-4 w-full">
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 解锁
        </button>
        <p className="mt-3 text-[11px] text-muted-soft">空闲 15 分钟后自动重新锁定</p>
      </form>
    </div>
  )
}

export type LockDialogMode = 'set' | 'change' | 'remove'

/**
 * 输入 note（Note）、mode（LockDialogMode）、descendantCount（可选数字）及关闭和成功回调。
 * 返回设置、修改、移除密码的弹窗，提交失败保留输入并在弹窗展示错误。隐藏开关不会另存至浏览器。
 */
export function LockDialog({
  note,
  mode,
  descendantCount = 0,
  onClose,
  onDone,
}: {
  note: Note
  mode: LockDialogMode
  descendantCount?: number
  onClose: () => void
  onDone: (n: Note) => void
}) {
  const { notify } = useShell()
  const [cur, setCur] = useState('')
  const [pw, setPw] = useState('')
  const [pw2, setPw2] = useState('')
  const [hideMetadata, setHideMetadata] = useState(!!note.hide_metadata)
  const [ack, setAck] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const needNew = mode !== 'remove'
  const mismatch = needNew && pw2 !== '' && pw !== pw2
  const ready = (mode === 'set' || cur) && (!needNew || (pw.length >= 4 && pw === pw2)) && (mode !== 'set' || ack)

  /** 无参数提交本次选择，返回 Promise<void>。阻止重复操作，服务端错误仅在本弹窗中展示。 */
  const submit = async () => {
    if (!ready || busy) return
    setBusy(true)
    setErr('')
    try {
      const n = mode === 'set' ? await lockApi.lock(note.id, pw, hideMetadata) : mode === 'change' ? await lockApi.change(note.id, cur, pw, hideMetadata === !!note.hide_metadata ? undefined : hideMetadata) : await lockApi.remove(note.id, cur)
      onDone(n)
      notify(
        mode === 'set'
          ? descendantCount > 0
            ? `已设置密码，当前笔记及 ${descendantCount} 个子页面已同步加密`
            : '已设置密码，笔记内容已加密'
          : mode === 'change'
            ? '密码已修改'
            : '已移除密码',
      )
      onClose()
    } catch (e: any) {
      setErr(e.message)
      setBusy(false)
    }
  }

  const title = mode === 'set' ? '为这篇笔记设置密码' : mode === 'change' ? '修改密码' : '移除密码'
  const description =
    mode === 'remove'
      ? descendantCount > 0
        ? '移除后正文、历史与本地附件恢复为明文保存，可被搜索（使用相同密码的子页面也会同步移除密码）。'
        : '移除后正文、历史与本地附件恢复为明文保存，可被搜索。'
      : mode === 'change'
        ? descendantCount > 0
          ? `修改「${noteTitle(note)}」的密码（使用相同密码的子页面也会同步更新）。`
          : `「${noteTitle(note)}」的正文会用新密码重新加密保存。`
        : descendantCount > 0
          ? `「${noteTitle(note)}」及其 ${descendantCount} 个子页面的正文都会用这个密码加密保存。`
          : `「${noteTitle(note)}」的正文会用这个密码加密保存。`
  return (
    <Dialog
      title={title}
      description={description}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className={`ui-btn ${mode === 'remove' ? 'ui-btn-danger' : 'ui-btn-primary'}`} disabled={!ready || busy} onClick={submit}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {mode === 'set' ? '加密' : mode === 'change' ? '修改' : '移除密码'}
          </button>
        </>
      }
    >
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {mode !== 'set' && (
          <Field label="当前密码">
            <PasswordInput value={cur} onChange={setCur} autoFocus />
          </Field>
        )}
        {needNew && (
          <>
            <Field label={mode === 'change' ? '新密码' : '密码'} hint="至少 4 位，与面板登录密码无关">
              <PasswordInput value={pw} onChange={setPw} autoFocus={mode === 'set'} autoComplete="new-password" />
            </Field>
            <Field label="再输入一次">
              <PasswordInput value={pw2} onChange={setPw2} autoComplete="new-password" />
            </Field>
            {mismatch && <div className="text-[12px] text-tone-error">两次输入的密码不一致</div>}
          </>
        )}
        {mode === 'change' && (
          <label className="flex items-center gap-1.5 text-[12px] text-ink">
            <input type="checkbox" checked={hideMetadata} onChange={(e) => setHideMetadata(e.target.checked)} /> 隐藏标题和图标（切换时同时更新同密码子页面及历史版本）
          </label>
        )}
        {mode === 'set' && (
          <div className="space-y-2 rounded-md border border-tone-warn/30 bg-tone-warn/5 px-3 py-2.5 text-[12px] leading-relaxed text-body">
            <div className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-tone-warn" />
              <div>
                <b className="text-ink">忘记密码将无法找回内容。</b>面板不保存密码，也没有其他钥匙能解开它。
                <ul className="mt-1 list-disc pl-4 text-muted">
                  <li>所有子页面会同步加密；之后新建的子页面也会自动继承加密。</li>
                  <li>页面层级和标签仍可见。正文不再参与搜索。</li>
                  <li>本机图片、录音和文件随正文及历史版本加密。普通页面共用的原件仍可访问。</li>
                  <li>外链原件、已发布文件及旧备份可能仍可读，不会自动删除。</li>
                </ul>
              </div>
            </div>
            <label className="flex items-center gap-1.5 pl-5.5 text-ink">
              <input type="checkbox" checked={hideMetadata} onChange={(e) => setHideMetadata(e.target.checked)} /> 同时隐藏标题和图标（含子页面及历史版本）
            </label>
            <label className="flex items-center gap-1.5 pl-5.5 text-ink">
              <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} /> 我已记住密码，明白忘记后无法恢复
            </label>
          </div>
        )}
        {err && <div className="text-[12px] text-tone-error">{err}</div>}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

const IDLE_MS = 15 * 60_000

/**
 * Locks an unlocked note after 15 minutes without keyboard / pointer activity, and keeps the
 * server-side session alive while the reader is active.
 */
export function useIdleLock(active: boolean, noteId: string, onIdle: () => void) {
  const idleRef = useRef(onIdle)
  idleRef.current = onIdle
  useEffect(() => {
    if (!active) return
    let last = Date.now()
    let touched = Date.now()
    const bump = () => {
      last = Date.now()
    }
    const evs = ['keydown', 'pointerdown', 'pointermove', 'wheel', 'touchstart'] as const
    evs.forEach((e) => window.addEventListener(e, bump, { passive: true }))
    const t = setInterval(() => {
      const now = Date.now()
      if (now - last >= IDLE_MS) {
        idleRef.current()
        return
      }
      if (last > touched && now - touched > 60_000) {
        touched = now
        lockApi.touch(noteId).catch((e) => {
          if (e?.status === 423) idleRef.current()
        })
      }
    }, 15_000)
    return () => {
      clearInterval(t)
      evs.forEach((e) => window.removeEventListener(e, bump))
    }
  }, [active, noteId])
}
