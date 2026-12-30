/** 今日页主动下载复习单元，独立于离线启动授权和评分操作。清理前展示所有待交数量，不访问其他工作区。 */
import { useEffect, useRef, useState } from 'react'
import { deckName, downloadDeck, loadDeck } from './reviewDownload'
import type { StudyIdentity } from './studyWorkspace'

/** ReviewDownloads 接收当前解锁身份，返回选择数量、下载、清理及占用提示。损坏的下载允许独立删除。 */
export function ReviewDownloads({ owner }: { owner: StudyIdentity }) {
  const [limit, size] = useState(20)
  const [busy, wait] = useState(false)
  const [message, report] = useState('')
  const [stored, show] = useState('')
  const [waiting, queued] = useState(0)
  const alive = useRef(false)
  const [rev, reload] = useState(0)
  const name = deckName(owner.scope)
  const ratings = 'practice.rating.v1.' + owner.scope + '.'
  useEffect(() => {
    alive.current = true
    /** sync 接收站点变更通知，同工作区的卡片或待交数量变化时触发重新读取，无返回值。 */
    function sync(e: StorageEvent) {
      if (!e.key || e.key === name || e.key.startsWith(ratings)) reload(n => n + 1)
    }
    window.addEventListener('storage', sync)
    return () => { alive.current = false; window.removeEventListener('storage', sync) }
  }, [name, ratings])
  useEffect(() => {
    let stale = false
    loadDeck(owner).then(deck => {
      if (stale) return
      queued(Object.keys(localStorage).filter(key => key.startsWith(ratings)).length)
      show(deck ? deck.units.length + ' 个单元 · 约 ' + Math.ceil((localStorage.getItem(name)?.length ?? 0) / 512) + ' KiB' : '')
    }).catch(() => { if (!stale) show('无法读取上次下载') })
    return () => { stale = true }
  }, [rev, owner, name, ratings])

  /** download 无参数，更新已派发的题面。下载失败不清空上次副本，异步结束后重新读取实际用量。 */
  async function download() {
    wait(true); report('')
    try {
      const count = await downloadDeck(owner, limit, () => alive.current)
      report('已加密下载 ' + count + ' 个复习单元。')
    } catch (error) {
      report(error instanceof Error ? error.message : '下载失败，请检查本机空间。')
    } finally { wait(false); reload(n => n + 1) }
  }

  /** remove 无参数，重新计算待交数量后确认清理，只删除本次看到的整批卡片，失败时提示。 */
  function remove() {
    try {
      const value = localStorage.getItem(name)
      const count = Object.keys(localStorage).filter(key => key.startsWith(ratings)).length
      if (!window.confirm('清理离线卡片和答案？' + count + ' 条评分、标疑、重练或撤销操作仍会保留。')) return
      if (localStorage.getItem(name) !== value) { report('其他页面已更新，请重新核对。'); return }
      localStorage.removeItem(name); report('本机离线卡片已清理。'); reload(n => n + 1)
    } catch { report('清理失败，请检查本机存储权限。') }
  }
  return <details className="space-y-2 text-sm">
    <summary className="cursor-pointer text-muted">离线复习卡 · {stored || '未下载'} · 待确认 {waiting} 条</summary>
    <p>在此浏览器加密保留当前复习队列中的卡面与答案，最多 512 KiB。排除面试卡、临时重练和未派发的题目。更新会替换上次下载。</p>
    <div className="flex flex-wrap items-center gap-2">
      <select className="ui-select w-auto" value={limit} aria-label="下载复习单元数" onChange={e => size(Number(e.target.value))}>
        {[5, 10, 20, 50].map(n => <option key={n} value={n}>前 {n} 个</option>)}
      </select>
      <button className="ui-btn" disabled={busy} onClick={download}>下载复习卡</button>
      {stored && <button className="ui-btn" disabled={busy} onClick={remove}>清理离线复习卡</button>}
    </div>
    {message && <p role="status">{message}</p>}
  </details>
}
