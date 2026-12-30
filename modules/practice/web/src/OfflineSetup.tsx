/** 今日页的离线启动设置。仅在已取得设备授权后接受操作，所有口令只在本机使用，停用不删除已加密的队列。 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { grant, prepareOffline, revokeOffline, unlockSlot } from './offlineAccess'

/** OfflineSetup 接收原工作区标识，返回开启、更新和撤销面板。口令或存储错误就地提示，关闭面板时销毁输入。 */
export function OfflineSetup({ scope }: { scope: string }) {
  const [saved, update] = useState(grant)
  const [busy, wait] = useState(false)
  const [message, report] = useState('')
  const form = useRef<HTMLFormElement>(null)
  const alive = useRef(false)
  const current = saved?.scope === scope ? saved : undefined
  useEffect(() => {
    alive.current = true
    /** sync 接收同源窗口的存储变更，更新启用状态并清空口令输入，无返回值。 */
    function sync(event: StorageEvent) {
      if (!event.key || event.key === unlockSlot) {
        form.current?.reset(); update(grant()); report('')
      }
    }
    window.addEventListener('storage', sync)
    return () => { alive.current = false; window.removeEventListener('storage', sync) }
  }, [scope])

  /** submit 接收表单事件，异步准备授权。两次输入需完全一致，网络请求不携带口令，注销或切页后禁止迟到写入。 */
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    const data = new FormData(event.currentTarget)
    const password = String(data.get('secret') ?? '')
    if (password !== data.get('again')) { report('两次口令不同，请重新输入。'); return }
    wait(true); report('')
    try {
      const next = await prepareOffline(scope, password, () => alive.current)
      update(next); report('已准备好。断网后重新打开本页，输入离线口令即可继续。')
    } catch (error) {
      report(error instanceof Error ? error.message : '未能准备离线学习，请检查网络和浏览器权限。')
    } finally { form.current?.reset(); wait(false) }
  }

  /** disable 无参数，用户确认后移除本机离线解锁能力。旧笔记和待交评分仍可在线核对，存储错误保留提示。 */
  function disable() {
    if (!current || !window.confirm('关闭本机离线启动？已下载的内容和待交记录仍会保留。')) return
    try {
      revokeOffline(current); update(grant()); form.current?.reset(); report('已关闭本机离线启动。')
    } catch { report('未能关闭，请检查站点存储权限。') }
  }

  return <details className="space-y-3 text-sm" onToggle={event => { if (!event.currentTarget.open) form.current?.reset() }}>
    <summary className="cursor-pointer text-muted">离线启动 · {current ? '有效至 ' + new Date(current.until).toLocaleString() : '未开启'}</summary>
    <p>在自己的设备上设置独立口令，7 天内可断网重开「今日学习」，查看已下载的内容。退出账号会撤销入口。忘记口令可联网重新设置。</p>
    <p className="text-xs text-muted">口令可解锁本浏览器的学习数据。请勿使用登录密码或在共享设备上开启。清除浏览器数据会丢失未提交的记录。</p>
    <form ref={form} className="flex flex-wrap gap-2" onSubmit={submit}>
      <input type="password" name="secret" autoComplete="new-password" className="ui-input min-w-0 flex-1 basis-44" placeholder="独立口令，至少 12 个字符" aria-label="设置离线口令" minLength={12} maxLength={256} required />
      <input type="password" name="again" autoComplete="new-password" className="ui-input min-w-0 flex-1 basis-44" placeholder="再次输入离线口令" aria-label="确认离线口令" minLength={12} maxLength={256} required />
      <button className="ui-btn ui-btn-primary" disabled={busy}>{busy ? '正在准备…' : current ? '更新口令并续期' : '开启离线启动'}</button>
      {current && <button type="button" className="ui-btn" disabled={busy} onClick={disable}>关闭离线启动</button>}
    </form>
    {message && <p role="status">{message}</p>}
  </details>
}
