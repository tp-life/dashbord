/** 专注停点另存为笔记。原停点随学习模块保存，另存预览和许可只在当前页面存活，离线队列不接收跨模块写入。 */
import { useEffect, useRef, useState, type RefObject } from 'react'
import { api, Notice } from './runtime'
import type { Session } from './study'
import { errText } from './shared'

/** 专注工作区只提供身份与退出回调。离线启动页不提供外部导航，避免切换时丢失解锁状态。 */
export type NoteAccess = { scope?: string; revoke: () => void; open?: (id: string) => void }
type Props = {
  session: Session; access: NoteAccess; editor: RefObject<HTMLTextAreaElement | null>
  text: string; offline: boolean; disabled: boolean; persist: () => Promise<boolean>
}
type Choice = { original: string; text: string; title: string; token?: string }
type Preview = { token: string; title: string; text: string }

/** useFocusNote 接收会话、当前停点、编辑器、身份、联网及保存状态，返回操作区域、忙碌标记和退出回调。
 * 仅传递明确选择的连续文字。停点更新、离线或身份失效后，旧预览不可再次确认，不自动将新内容带入旧许可。
 */
export function useFocusNote({ session, access, editor, text, offline, disabled, persist }: Props) {
  const [draft, show] = useState<Choice>()
  const [error, warn] = useState('')
  const [receipt, saveReceipt] = useState<{ id: string; text: string }>()
  const [busy, wait] = useState(false)
  const [unknown, uncertain] = useState(false)
  const active = useRef(false)
  const sequence = useRef(0)
  const scope = access.scope
  const changed = !!draft && draft.original !== text

  // 离线期间仅保留学习停点。网络恢复后需要再次主动发起预览，迟到的响应不得触发下一步操作。
  useEffect(() => {
    if (offline || !scope) { show(undefined); warn('') }
    return () => { sequence.current++ }
  }, [scope, offline, session.id])

  // 只要正文变动一次就撤下原许可。即使用户撤销编辑恢复了相同文字，也必须重新核对服务器版本。
  useEffect(() => {
    if (changed) show(current => current?.token ? { ...current, token: undefined } : current)
  }, [changed])

  /** choose 无参数，读取用户在停点框中的选择。未选择时先在本地展示整份停点，空选段不能发送。 */
  function choose() {
    const field = editor.current
    const part = field && field.selectionStart !== field.selectionEnd ? text.slice(field.selectionStart,field.selectionEnd) : text
    if (!part.trim()) { warn('请选择含有文字的内容。'); return }
    show({ original: text, text: part, title: '学习笔记 · ' + session.day.date })
    warn('')
  }

  /** cancel 无参数，仅撤销本次待确认表单，不删除原停点或已创建的笔记。发送期间禁止关闭。 */
  function cancel() {
    if (active.current) return
    show(undefined)
    warn('')
  }

  /** send 接收是否已经明确确认 create，异步预览或新建笔记，无返回值。
   * 发出预览前先按原通道确认停点。外部请求一旦发出，超时或无回执均需用户先去笔记核对，不能自动重试。
   */
  async function send(create: boolean) {
    if (active.current || !draft || create !== !!draft.token || changed || !scope || disabled || offline || !navigator.onLine || unknown) return
    active.current = true
    wait(true)
    warn('')
    const ticket = sequence.current
    let sent = false
    try {
      if (!create && !await persist()) {
        warn('请等停点保存并确认后再预览。')
        return
      }
      if (ticket !== sequence.current || !navigator.onLine) return
      const body = { action: create ? 'create' : 'preview', session: session.id, title: draft.title.trim(), text: draft.text, token: draft.token }
      const options = { method: 'POST', headers: { 'X-Practice-Scope': scope }, timeoutMs: 12000, body: JSON.stringify(body) }
      const url = '/api/practice/study-day/note'
      if (!create) {
        const result = await api<Preview>(url, options)
        if (ticket !== sequence.current) return
        if (!result.token || result.title !== body.title || result.text !== body.text) throw new Error('预览内容不一致，请重新选择。')
        show({ ...draft, ...result })
        return
      }
      sent = true
      const result = await api<{ note_id: string }>(url, options)
      if (!result.note_id) throw new Error('缺少笔记回执')
      saveReceipt({ id: result.note_id, text: draft.text })
      show(undefined)
    } catch (e) {
      const status = (e as { status?: number }).status
      if (status === 401 || status === 403) { access.revoke(); return }
      if (sent && status !== 400 && status !== 409) {
        uncertain(true)
        show(undefined)
      } else if (ticket === sequence.current) {
        show({ ...draft, token: undefined })
        warn(errText(e, '暂时无法核对笔记，请稍后重新预览。'))
      }
    } finally {
      active.current = false
      wait(false)
    }
  }

  const panel = <div className="mt-2 min-w-0 space-y-2 text-xs">
    {receipt && <p role="status" className="text-muted">已另存为笔记，原停点保留。
      {access.open && !offline && <button className="ml-1 underline" disabled={disabled || busy} onClick={() => access.open?.(receipt.id)}>保存停点并查看笔记</button>}
    </p>}
    {unknown ? <Notice tone="warn">未收到写入回执。请先到笔记中确认是否已创建，避免重复保存。
      <button className="ml-1 underline" onClick={() => uncertain(false)}>我已核对</button>
    </Notice> : offline || !scope ? <p className="text-muted">原工作区联网并确认停点后，可手动另存为笔记。</p> :
      !draft ? <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" disabled={!text.trim() || disabled || busy} onClick={choose}>另存为笔记</button>
        <span className="text-muted">可先选中一段文字，默认使用全部停点。</span>
      </div> : <section aria-label="核对专注笔记" className="space-y-2 rounded-lg border border-hairline p-3">
        <label className="block">笔记标题
          <input className="ui-input mt-1 w-full" aria-label="专注笔记标题" maxLength={100} disabled={busy || !!draft.token}
            value={draft.title} onChange={e => show({ ...draft, title:e.target.value })} />
        </label>
        <p>{draft.original === draft.text ? '全部停点' : '仅选中文字'} · 将按纯文本新建一篇笔记，保存后由笔记模块管理同步和备份。</p>
        <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface-subtle p-2 font-sans text-sm">{draft.text}</pre>
        {changed ? <p role="alert">停点已修改，请取消后重新选择。</p> : draft.token && <p>已核对停点。请在五分钟内确认，只会写入上方标题和文字。</p>}
        {receipt?.text === draft.text && <p className="text-tone-warn">刚才已保存相同内容，继续会新建另一篇笔记。</p>}
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-sm" disabled={busy} onClick={cancel}>取消另存</button>
          <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={busy || disabled || changed || !draft.title.trim()}
            onClick={() => void send(!!draft.token)}>{busy ? '正在处理…' : draft.token ? '确认新建笔记' : '核对停点并预览'}</button>
        </div>
      </section>}
    {error && <p role="alert" className="text-tone-error">{error}</p>}
  </div>
  return { panel, busy, cancel: draft ? cancel : undefined }
}
