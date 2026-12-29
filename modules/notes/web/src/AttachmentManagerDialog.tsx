import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, HardDrive, Loader2, Lock, Paperclip, Pin, ShieldCheck } from 'lucide-react'
import { api, Dialog, Notice, Pill, Segmented, useShell } from './runtime'
import { attachmentsManageApi, unlockCandidates, type AttachmentAuditReport, type AttachmentIsolationPreview } from './api'

/** 将 n（字节数）转为可读大小，返回格式化字符串，无副作用。 */
function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(2)} MB`
}

/**
 * 笔记附件管理弹窗（Phase 5）：
 * 按类型筛选、查看保护范围与校验状态、明文遗留检查、失效引用报告及离线固定。
 */
export function AttachmentManagerDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { notify } = useShell()
  const [kind, setKind] = useState<'all' | 'image' | 'audio' | 'video' | 'file'>('all')
  const [report, setReport] = useState<AttachmentAuditReport | null>(null)
  const [loading, setLoading] = useState(false)

  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [progress, setProgress] = useState('')
  const [filter, setFilter] = useState('')
  const [issues, setIssues] = useState<string[]>([])
  const task = useRef<AbortController | null>(null)
  const [status, setStatus] = useState('all')
  const [since, setSince] = useState('')
  const [minimum, setMinimum] = useState('')
  const [references, setReferences] = useState('')
  // 同一摘要只有在保护范围也一致时才算重复，不在普通页面暴露受保护内容的关联。
  const counts = new Map<string, number>()
  for (const a of report?.items ?? []) {
    const key = a.protection_scope + ':' + a.sha256
    if (a.sha256) counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  const visible = (report?.items ?? []).filter(a => {
    if (filter && ![a.original_name, a.filename, a.note_title, a.external_url].some(text => text?.toLowerCase().includes(filter.toLowerCase()))) return false
    if (since && new Date(a.created_at) < new Date(since + 'T00:00:00')) return false
    if (minimum && a.size_bytes < Number(minimum) * 1048576) return false
    switch (status) {
      case 'missing': return !a.local_present && !a.external_url
      case 'pending': return a.local_present && !a.blob_synced
      case 'cloud': return a.blob_synced
      case 'pinned': return a.offline_pinned
      case 'duplicate': return (counts.get(a.protection_scope + ':' + a.sha256) ?? 0) > 1
      default: return true
    }
  })
  /** 按 id（附件标识）获取三类引用计数，返回完成信号，读取失败显示原因。 */
  const inspect = async (id:string) => {
    try {
      const v = await api<{current:number;trash:number;history:number;unknown:number}>(`/api/notes/attachments/${encodeURIComponent(id)}/references`)
      const entry = report?.items?.find(item => item.id === id)
      setReferences(`${entry?.original_name || entry?.filename || id} · 当前页面 ${v.current} 篇 · 回收站 ${v.trash} 篇 · 历史版本 ${v.history} 条 · 待解锁核对 ${v.unknown} 条`)
    } catch(e:any) { notify(e.message, true) }
  }
  const active = visible.filter(a => selected.has(a.id) && !a.external_url)
  /** 按当前类型请求报告，无参数，返回异步完成信号，错误显示在工作台通知中。 */
  const load = useCallback(async () => {
    setLoading(true)
    try {
      setReport(await attachmentsManageApi.audit(kind))
    } catch (e: any) {
      notify('加载附件清单失败：' + e.message, true)
    } finally {
      setLoading(false)
    }
  }, [kind, notify])

  useEffect(() => {
    if (open) void load()
    return () => task.current?.abort()
  }, [open, load])

  /** 逐项执行 action（原件操作），最终返回完成信号。取消保留完成项及已验证分片，失败清单可单独重试。 */
  const transfer = async (action: 'upload' | 'download' | 'release' | 'pin' | 'unpin') => {
    if (task.current) return
    const rows = active.filter(a => action === 'release' ? a.local_present && a.blob_synced && !a.offline_pinned
      : action === 'upload' ? a.local_present : action === 'download' ? !a.local_present : true)
    if (!rows.length) return notify('所选附件没有符合条件的项目', true)
    if (action === 'release' && !window.confirm(`核对云端原件后释放 ${rows.length} 个本机副本？再次打开时需要联网下载。`)) return
    const controller = new AbortController()
    task.current = controller
    const failures: string[] = []
    const pending = new Set(rows.map(a => a.id))
    setIssues([])
    try {
      for (const [i, row] of rows.entries()) {
        if (controller.signal.aborted) break
        setProgress(`${i + 1} / ${rows.length} · ${row.original_name || row.filename}`)
        try {
          if (action === 'pin' || action === 'unpin') await attachmentsManageApi.pin(row.id, action === 'pin')
          else await api(`/api/notes/attachments/${encodeURIComponent(row.id)}/transfer/${action}`, { method: 'POST', signal: controller.signal })
          pending.delete(row.id)
        } catch (e: any) {
          if (!controller.signal.aborted) failures.push(`${row.original_name || row.filename} · ${e.message}`)
        }
      }
    } finally {
      task.current = null
      setSelected(pending)
      setIssues(failures)
      setProgress('')
      await load()
    }
  }

  /** 核对本标签页已解锁的笔记，再逐篇提交当前及历史引用的隔离。无参数，返回异步完成信号。
   * 每个页面是一笔独立事务。取消仅停止后续页面，未解锁、已变化或缺少原件时保留失败清单。
   */
  const migrateUnlocked = async () => {
    if (task.current) return
    const ids = unlockCandidates()
    if (!ids.length) return notify('请先在本窗口解锁需要迁移的笔记', true)
    const controller = new AbortController()
    task.current = controller
    const jobs: Array<{id: string; preview: AttachmentIsolationPreview}> = []
    const failures: string[] = []
    setIssues([])
    try {
      for (const [index, id] of ids.entries()) {
        if (controller.signal.aborted) return
        setProgress(`核对保护范围 ${index+1} / ${ids.length}`)
        try {
          const preview = await attachmentsManageApi.previewIsolation(id)
          if (preview.files.length) jobs.push({id, preview})
        } catch (error) {
          failures.push(`第 ${index+1} 篇 · ${(error as Error).message}`)
        }
      }
      if (controller.signal.aborted) return
      if (!jobs.length) return notify('未找到可以迁移的本机附件')
      const files = jobs.flatMap(job => job.preview.files)
      const external = jobs.reduce((n, job) => n + job.preview.external_count, 0)
      if (!window.confirm(`对 ${jobs.length} 篇已解锁笔记中的 ${files.length} 份附件创建加密副本？将同时替换正文和历史引用。保留普通页面仍在使用的原件，${external} 个外链和旧备份不变。\n${files.slice(0,8).join('、')}${files.length > 8 ? '…' : ''}`)) return
      let migrated = 0
      for (const [index, job] of jobs.entries()) {
        if (controller.signal.aborted) break
        setProgress(`正在隔离 ${index+1} / ${jobs.length}`)
        try {
          migrated += (await attachmentsManageApi.isolate(job.id, job.preview.updated_at)).migrated
        } catch (error) {
          failures.push(`${job.preview.files[0]} · ${(error as Error).message}`)
        }
      }
      notify(`已隔离 ${migrated} 份附件`)
      await load()
    } finally {
      setIssues(failures)
      task.current = null
      setProgress('')
    }
  }

  /** 根据 id（附件标识）和 pinned（当前状态）切换本机固定，返回异步完成信号，失败保留原状态。 */
  const togglePin = async (id: string, pinned: boolean) => {
    try {
      await attachmentsManageApi.pin(id, !pinned)
      await load()
    } catch (e: any) {
      notify('更新离线固定状态失败：' + e.message, true)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="附件管理与保护检查" wide>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented<'all' | 'image' | 'audio' | 'video' | 'file'>
            value={kind}
            onChange={k => { setKind(k); setSelected(new Set()) }}
            options={[
              { value: 'all', label: '全部' },
              { value: 'image', label: '图片' },
              { value: 'audio', label: '音频' },
              { value: 'video', label: '视频' },
              { value: 'file', label: '文件' },
            ]}
          />
          {report && (
            <div className="flex items-center gap-2 text-[12px] text-muted">
              <HardDrive className="h-3.5 w-3.5" />
              <span>
                共 {report.total_count} 项 · 本机占用 {fmtBytes(report.total_local_bytes)} · 待同步 {report.pending_sync_count} 项（
                {fmtBytes(report.pending_sync_bytes)}）
              </span>
            </div>
          )}
        </div>

        {report?.plaintext_legacy_alerts && report.plaintext_legacy_alerts.length > 0 && (
          <Notice tone="warn" icon={AlertTriangle}>
            {report.plaintext_legacy_alerts.join('；')}
          </Notice>
        )}

        {report?.missing_local_files && report.missing_local_files.length > 0 && (
          <Notice tone="warn" icon={AlertTriangle}>
            检测到 {report.missing_local_files.length} 个本机缺失附件：{report.missing_local_files.slice(0, 5).join('、')}
          </Notice>
        )}

        <div className="flex flex-wrap items-center gap-2 text-xs">
          <select value={status} onChange={e => setStatus(e.target.value)} aria-label="同步与重复状态" className="ui-input">
            <option value="all">所有状态</option><option value="missing">本机缺失</option><option value="pending">待上传</option>
            <option value="cloud">云端已核验</option><option value="pinned">已固定</option><option value="duplicate">同范围重复</option>
          </select>
          <input type="number" min="0" step="any" value={minimum} placeholder="最小 MB" className="ui-input w-24" aria-label="最小文件大小 MB" onChange={e => setMinimum(e.target.value)} />
          <input type="date" value={since} className="ui-input" aria-label="起始日期" onChange={e => setSince(e.target.value)} />
          <input className="ui-input min-w-32 flex-1" type="search" value={filter} placeholder="搜索文件名或所属笔记" onChange={e => setFilter(e.target.value)} />
          <button className="ui-btn ui-btn-sm" onClick={() => setSelected(new Set(visible.filter(a => !a.external_url).map(a => a.id)))}>全选当前结果</button>
          <button className="ui-btn ui-btn-sm" onClick={() => setSelected(new Set())}>清空选择</button>
          <button type="button" className="ui-btn ui-btn-sm" disabled={!!progress} onClick={() => void migrateUnlocked()}>检查并迁移已解锁笔记</button>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span>已选 {active.length} 项 · {fmtBytes(active.reduce((n,a) => n+a.size_bytes,0))}</span>
          {progress ? <><span role="status" className="max-w-56 truncate">{progress}</span><button className="ui-btn ui-btn-sm" onClick={() => task.current?.abort()}>取消</button></> :
            (['upload','download','pin','unpin','release'] as const).map((action,i) =>
              <button key={action} className="ui-btn ui-btn-sm" disabled={!active.length || (!report?.sync_attachments && action !== 'pin' && action !== 'unpin')} onClick={() => void transfer(action)}>
                {['上传原件','下载缺失项','固定','取消固定','释放本机副本'][i]}
              </button>)}
        </div>
        {!report?.sync_attachments && <p className="text-xs text-muted">在同步设置中开启笔记原件同步后，可上传、下载或释放已核验的副本。</p>}
        {references && <div role="status" className="text-xs text-muted">{references} <button type="button" onClick={() => setReferences('')} className="underline">收起</button></div>}
        {issues.length > 0 && <Notice tone="warn" icon={AlertTriangle}>{issues.length} 项未完成，可重试。{issues.slice(0,3).join(' · ')}</Notice>}
        <div className="max-h-[50vh] space-y-1.5 overflow-y-auto">
          {loading && !report ? (
            <div className="flex items-center justify-center py-12 text-muted">
              <Loader2 className="h-5 w-5 animate-spin" />
            </div>
          ) : !visible.length ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-[13px] text-muted-soft">
              <Paperclip className="h-6 w-6 opacity-50" />
              <span>当前筛选下暂无受管附件</span>
            </div>
          ) : (
            visible.map((a) => (
              <div key={a.id} className="flex items-center justify-between gap-2 rounded-md border border-hairline-soft bg-surface/40 px-3 py-2 text-[12.5px]">
                <input type="checkbox" aria-label={`选择 ${a.original_name || a.filename}`} disabled={!!a.external_url || !!progress} checked={selected.has(a.id)} onChange={e => {
                  const next = new Set(selected)
                  if (e.target.checked) next.add(a.id)
                  else next.delete(a.id)
                  setSelected(next)
                }} />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate font-medium text-ink">{a.original_name || a.filename || a.external_url}</span>
                    {a.protection_scope.startsWith('protected:') ? (
                      <Pill tone="info">
                        <Lock className="mr-0.5 inline h-3 w-3" /> 受保护隔离
                      </Pill>
                    ) : (
                      <Pill tone="neutral">普通</Pill>
                    )}
                    {a.local_present && (
                      <Pill tone="ok">
                        <ShieldCheck className="mr-0.5 inline h-3 w-3" /> 本机就绪
                      </Pill>
                    )}
                  </div>
                  <div className="mt-0.5 truncate text-[11.5px] text-muted-soft">
                    {fmtBytes(a.size_bytes)} · {a.external_url ? '外部链接' : a.blob_synced ? '已校验云端副本' : a.local_present ? '未确认上传' : '待下载'}
                    {a.note_title ? ` · 所属：${a.note_title}` : ''}
                    {a.sha256 ? ` · SHA256:${a.sha256.slice(0, 10)}` : ''}
                  </div>
                </div>
                {!a.external_url && <button type="button" className="ui-btn ui-btn-sm" onClick={() => void inspect(a.id)}>查引用</button>}
                <button
                  type="button"
                  disabled={!!a.external_url || !!progress}
                  onClick={() => void togglePin(a.id, !!a.offline_pinned)}
                  className={`ui-btn ui-btn-sm ${a.offline_pinned ? 'ui-btn-primary' : 'ui-btn-ghost'}`}
                  title="离线固定在本机"
                >
                  <Pin className="h-3.5 w-3.5" />
                  {a.offline_pinned ? '已固定' : '固定'}
                </button>
              </div>
            ))
          )}
        </div>
      </div>
    </Dialog>
  )
}
