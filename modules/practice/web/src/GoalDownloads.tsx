/** 学习目标的本机离线路线。用户选择的已确认版本可从工作区重新下载，仅属设备缓存，不同步、不备份。
 * 下载与编辑副本使用不同的键空间。清理缓存只删除用户选中的具体版本，不能连带删除草稿或等待回执的提交。
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import type { GoalCopy, Identity } from './goalDraft'
import type { Edit, Goal } from './GoalsView'
import { seal, unseal } from './localCopy'
import { newID } from './shared'
import { GoalReading } from './GoalReading'
import { Notice } from './runtime'

type Route = { id: string; version: string; goal: Goal }
type Saved = Route & { downloaded: number }
type File = { name: string; value: string; route?: Saved }
type Props = { rev?: number; readGoal?: (id: string, title: string) => void; identity: Identity; items: Route[] | null; drafts: GoalCopy[]; busy: boolean; open: (edit: Edit) => void }

/** bytes 接收缓存键和 Base64 密文，按键值各字符两字节估算空间，返回字节数。实际站点配额由浏览器决定。 */
function bytes(file: File) {
  return (file.name.length + file.value.length) * 2
}

/** size 接收字节数，返回向上取整的 KiB 提示。无外部依赖和错误。 */
function size(total: number) {
  return Math.ceil(total / 1024) + ' KiB'
}

/** read 接收身份 Identity 与下载前缀，异步返回已保存路线。单项损坏仍可单独清理，存储被禁时交给界面报告。 */
async function read(identity: Identity, prefix: string) {
  const files: File[] = []
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(prefix)) continue
    const value = localStorage.getItem(name)
    if (value === null) continue
    const file: File = { name, value }
    try {
      const route = await unseal<Saved>(identity.key, name, value)
      if (route.id && route.version && Number.isSafeInteger(route.downloaded) && Array.isArray(route.goal.nodes)) file.route = route
    } catch {
      // 密文中包含用户选择的内容。认证失败时禁止展示或以空内容覆盖，只提供删除该下载的入口。
    }
    files.push(file)
  }
  return files.sort((a,b) => (b.route?.downloaded ?? 0) - (a.route?.downloaded ?? 0))
}

/** GoalDownloads 接收工作区身份、最新列表或离线空值、草稿清单、忙状态、刷新序号、离线阅读和编辑回调。返回下载管理区，读写失败仅提示。 */
export function GoalDownloads({ identity, items, drafts, busy, open, rev = 0, readGoal }: Props) {
  const prefix = 'practice.route.v1.' + identity.scope + '.'
  const [files, setFiles] = useState<File[]>([])
  const [preparing, prepare] = useState<Route>()
  const [choice, choose] = useState('')
  const [cap, limit] = useState(1024)
  const [error, report] = useState('')
  const [saving, setSaving] = useState(false)
  const reader = useRef(0)
  const alive = useRef(false)
  const candidates = items?.filter(item => item.goal.status === 'active') ?? []
  const selected = candidates.find(item => item.id === choice) ?? candidates[0]
  const existing = files.find(file => file.route?.id === selected?.id)
  const used = files.reduce((sum, file) => sum + bytes(file), 0)

  /** refresh 无参数，异步读取本机密文列表。跨页和跨标签读取可能交错，仅最后一次读取可改变当前页面。 */
  const refresh = useCallback(async () => {
    const seq = ++reader.current
    try {
      const result = await read(identity, prefix)
      if (alive.current && seq === reader.current) setFiles(result)
    } catch {
      if (alive.current && seq === reader.current) report('无法读取离线路线，请检查浏览器的站点存储权限。')
    }
  }, [identity, prefix])

  useEffect(() => {
    alive.current = true
    void refresh()
    /** storage 接收浏览器存储通知，仅重读同一工作区的路线缓存，无返回值。读取失败由 refresh 处理。 */
    function storage(e: StorageEvent) {
      if (!e.key || e.key.startsWith(prefix)) void refresh()
    }
    window.addEventListener('storage', storage)
    return () => {
      alive.current = false
      reader.current++
      window.removeEventListener('storage', storage)
    }
  }, [prefix, refresh])

  /** download 无参数，异步加密所选路线版本。只保存当前目标内容，排除历史分支、作答正文、进度和工作区凭据。 */
  async function download() {
    if (!selected || saving || busy) return
    setSaving(true); report('')
    try {
      const { id, version, goal } = selected
      const name = existing?.name ?? prefix + newID()
      const value = await seal(identity.key, name, { id, version, goal, downloaded: Date.now() })
      // 多页下载共享同一配额。加密在锁外，临界区仅核对旧版、计算占用并原子替换单键，写入失败仍有原副本。
      await navigator.locks.request(prefix, async () => {
        const latest = await read(identity, prefix)
        if (!alive.current) return
        const old = latest.find(f => f.route?.id === id)
        if (old?.value !== existing?.value || localStorage.getItem(name) !== (existing?.value ?? null)) {
          report('另一页已更新或清理这份下载，请核对后再试。')
          return
        }
        const total = latest.reduce((sum,f) => f.name === name ? sum : sum + bytes(f), bytes({ name, value }))
        if (total > cap * 1024) {
          report('下载后约占 ' + size(total) + '，超过所选上限。可先清理旧路线或调整本次上限。')
          return
        }
        localStorage.setItem(name, value)
      })
    } catch {
      report('无法保存下载，请检查浏览器是否支持安全存储和跨页锁，以及剩余空间。')
    } finally {
      if (alive.current) { setSaving(false); void refresh() }
    }
  }

  /** remove 接收选中的 File，核对未交数量后只删除原密文，返回空。另一页已更新时保持新版并提示。 */
  function remove(file: File) {
    const count = drafts.filter(entry => !file.route || entry.copy.edit.id === file.route.id).length
    if (!window.confirm('仅清理这份路线下载？' + (file.route ? '此目标' : '本工作区') + '有 ' + count + ' 份草稿或待交操作，全部保留。')) return
    report('')
    try {
      if (localStorage.getItem(file.name) === file.value) localStorage.removeItem(file.name)
      else report('该下载已变化，请核对最新列表。')
      void refresh()
    } catch { report('无法清理离线路线，请检查站点存储权限。') }
  }

  return <details className="rounded-xl border border-hairline p-3 text-sm" open={!items || undefined}>
    <summary className="cursor-pointer font-medium">离线路线 · {files.length} 份 · 约 {size(used)}</summary>
    <fieldset disabled={busy || saving} className="mt-3 min-w-0 space-y-3">
      <p className="text-xs text-muted">在本浏览器加密保存所选路线和验收条件。关联资料需单独选择并授权，清理路线会保留资料和待交位置。断网后可在当前学习会话内切页续编。可在今日学习开启离线启动。退出账号后须联网解锁。</p>
      {error && <Notice tone="warn">{error}</Notice>}
      {selected && <div className="flex flex-wrap items-center gap-2">
        <select aria-label="选择离线目标" className="ui-select min-w-0 max-w-full flex-1 basis-48" value={selected.id} onChange={e => choose(e.target.value)}>
          {candidates.map(item => <option key={item.id} value={item.id}>{item.goal.title}</option>)}
        </select>
        <label className="flex items-center gap-2">下载后总占用上限
          <select aria-label="路线下载上限" className="ui-select" value={cap} onChange={e => limit(Number(e.target.value))}>
            {[256,512,1024,2048].map(k => <option key={k} value={k}>{k} KiB</option>)}
          </select>
        </label>
        <button className="ui-btn" disabled={existing?.route?.version === selected.version} onClick={download}>
          {!existing ? '下载路线' : existing.route?.version === selected.version ? '已是最新版' : '更新下载'}
        </button>
        <button className="ui-btn" onClick={() => prepare(selected)}>按目标准备资料</button>
      </div>}
      {!files.length && <p className="text-xs text-muted">尚未下载路线。联网后可选择进行中的目标。</p>}
      {files.map(file => {
        const route = file.route
        const current = items?.find(item => item.id === route?.id)
        const valid = !items || current?.goal.status === 'active'
        const state = !items ? '离线副本' : !valid ? '原目标不可用' : current?.version === route?.version ? '已是最新版' : '有新版本'
        return <div key={file.name} className="flex flex-wrap items-center gap-2 border-t border-hairline pt-2">
          <div className="min-w-0 flex-1 basis-48 break-words">
            <strong>{route?.goal.title || '无法解密此下载'}</strong>
            <p className="text-xs text-muted">{size(bytes(file))}{route && ' · ' + route.goal.nodes.length + ' 步 · ' + state + ' · ' + new Date(route.downloaded).toLocaleString()}</p>
          </div>
          {route && valid && <button className="ui-btn ui-btn-sm" onClick={() => readGoal ? readGoal(route.id,route.goal.title) : prepare(current ?? route)}>阅读路线资料</button>}
          {route && valid && <button className="ui-btn ui-btn-sm" onClick={() => open({ id:route.id, version:route.version, goal:route.goal, operation:newID() })}>打开离线路线</button>}
          <button className="ui-btn ui-btn-sm" onClick={() => remove(file)}>清理下载</button>
        </div>
      })}
    </fieldset>
    {preparing && <GoalReading key={identity.scope + preparing.id} identity={identity} goal={preparing.id} title={preparing.goal.title}
      rev={rev} canPrepare={candidates.some(item => item.id === preparing.id)} close={() => prepare(undefined)} />}
  </details>
}
