import { useEffect, useState } from 'react'
import { AlertTriangle, CloudOff, Download, HardDrive, Loader2, RefreshCw, Trash2, Upload } from 'lucide-react'
import { Dialog, Notice, Segmented, useShell } from './runtime'
import { packageApi, type KBPackagePreview, type Note } from './api'
import {
  clearRebuildableOfflineCache,
  flushOfflineOps,
  listOfflineOps,
  loadOfflinePolicy,
  offlineCatalog,
  offlineCoverage,
  type OfflineOp,
  warmOfflineCache,
  type OfflinePolicy,
  type OfflinePolicyMode,
} from './offlineStore'
import { queueChanged } from './offlineQueue'
import { verifyOfflineScope } from './offlineIdentity'

/**
 * 离线缓存策略、待交队列与双格式迁移包弹窗。open 控制显示，notes 为已加载目录，onClose / onMutated 用于关闭和刷新。
 * 返回弹窗视图，网络、配额和文件错误通过工作台提示。
 */
export function OfflinePackageDialog({
  open,
  notes,
  onClose,
  onMutated,
}: {
  open: boolean
  notes: Note[]
  onClose: () => void
  onMutated?: () => void
}) {
  const { notify } = useShell()
  const [tab, setTab] = useState<'offline' | 'package'>('offline')
  const [policy, setPolicy] = useState<OfflinePolicy>(() => loadOfflinePolicy())
  const [ops, setOps] = useState<OfflineOp[]>([])
  const [catalog, setCatalog] = useState<Note[]>(notes)
  useEffect(() => {
    if (!open) return
    let live = true
    /** 刷新离线回执，无参数无返回值。异步任务在弹窗关闭后不再改写视图。 */
    const refresh = () => {
      void listOfflineOps().then(rows => { if (live) setOps(rows) }, e => notify(e.message, true))
    }
    refresh()
    void offlineCoverage().then(p => { if (live) setPolicy(p) }, e => notify(e.message, true))
    void verifyOfflineScope().then(offlineCatalog).then(rows => { if (live) setCatalog(rows) }).catch(() => {})
    window.addEventListener(queueChanged, refresh)
    return () => { live = false; window.removeEventListener(queueChanged, refresh) }
  }, [open,notify])
  const [busy, setBusy] = useState(false)
  const [stripMarkers, setStripMarkers] = useState(true)
  const [importBundle, setImportBundle] = useState<unknown>(null)
  const [preview, setPreview] = useState<KBPackagePreview | null>(null)

  /** mode 为用户选择的范围，返回空值。待预热成功再发布新策略，以免失败时误报覆盖。 */
  const setMode = (mode: OfflinePolicyMode) => {
    const next = { ...policy, mode }
    setPolicy(next)
  }

  /** 清除可重建的页面，无参数，返回操作完成信号；存储故障仅提示，不删除队列。 */
  const clearCache = async () => {
    setBusy(true)
    try {
      setPolicy(await clearRebuildableOfflineCache())
      notify('已清理可重建缓存，未交操作及依赖页保留')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 按已选范围准备离线副本，无参数，返回完成信号；失败时保留上次完整成功时间。 */
  const doWarm = async () => {
    setBusy(true)
    try {
      const next = await warmOfflineCache(policy)
      setPolicy(next)
      notify(`已完成离线缓存：${next.cachedCount} 篇普通笔记（加密笔记已自动排除）`)
    } catch (e: any) {
      notify('准备离线缓存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 手工补交当前工作区操作，无参数，返回完成信号。身份及传输错误通过通知反馈。 */
  const doFlush = async () => {
    setBusy(true)
    try {
      const r = await flushOfflineOps()
      setOps(await listOfflineOps())
      notify(`离线补交完成：成功 ${r.succeeded} 项，剩余 ${r.remaining} 项`)
      if (r.succeeded > 0) onMutated?.()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 从用户选择的 file（文件）读取清单并请求预检。返回完成信号，错误清空之前的预览。 */
  const onSelectPackage = async (file: File) => {
    setPreview(null)
    setImportBundle(null)
    setBusy(true)
    try {
      const text = await file.text()
      const parsed = JSON.parse(text)
      setImportBundle(parsed)
      const p = await packageApi.previewKBPackage(parsed)
      setPreview(p)
    } catch (e: any) {
      setImportBundle(null)
      setPreview(null)
      notify('解析知识库包失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  /** 仅应用通过预检的当前包。无参数，返回完成信号，失败保留当前选择便于核对。 */
  const doImport = async () => {
    if (!importBundle || !preview?.valid || !preview.review_token) return
    setBusy(true)
    try {
      const r = await packageApi.importKBPackage(importBundle, preview.review_token)
      notify(`已恢复 ${r.restored} 条记录${r.warnings?.length ? ' · ' + r.warnings.join(' · ') : ''}`, !!r.warnings?.length)
      setImportBundle(null)
      setPreview(null)
      onMutated?.()
      onClose()
    } catch (e: any) {
      notify('导入失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} onClose={onClose} title="离线缓存与知识库迁移" wide>
      <div className="space-y-3">
        <Segmented<'offline' | 'package'>
          value={tab}
          onChange={setTab}
          options={[
            { value: 'offline', label: '离线缓存与补交队列' },
            { value: 'package', label: '双格式导出与迁移包' },
          ]}
        />

        {tab === 'offline' ? (
          <div className="space-y-3">
            <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
                  <HardDrive className="h-4 w-4 text-muted" /> 本机离线缓存策略
                </span>
                <Segmented<OfflinePolicyMode>
                  value={policy.mode}
                  onChange={setMode}
                  options={[
                    { value: 'on_demand', label: '按需近期' },
                    { value: 'folders', label: '指定目录' },
                    { value: 'full', label: '完整普通库' },
                  ]}
                />
              </div>
              {policy.mode === 'folders' && (
                <fieldset className="my-2 max-h-40 overflow-auto text-xs">
                  <legend>勾选目录或页面，包含全部下级页面</legend>
                  {catalog.filter(n => !n.locked && !n.deleted_at).map(n => (
                    <label key={n.id} className="flex cursor-pointer items-center gap-2 py-1">
                      <input type="checkbox" checked={policy.folderIds.includes(n.id)} onChange={e => {
                        const folderIds = e.target.checked ? [...policy.folderIds,n.id] : policy.folderIds.filter(id => id !== n.id)
                        setPolicy({ ...policy, folderIds })
                      }} />
                      {n.icon} {n.title || '无标题'}
                    </label>
                  ))}
                </fieldset>
              )}
              <div className="text-[12px] text-muted">
                当前已缓存 <strong className="text-ink">{policy.cachedCount}</strong> 篇（{(policy.cachedBytes / 1024).toFixed(1)} KB）
                {policy.lastSyncedAt > 0 && ` · 更新于 ${new Date(policy.lastSyncedAt).toLocaleString()}`}
                · 上次范围 {policy.targetCount} 篇 · 附件缺口 {policy.missingAssets} 个
                <p>只保存普通页。清除浏览器站点数据会同时丢失未补交的内容，请先联网补交。</p>
                {policy.lastSyncedAt > 0 && <p>{policy.shellReady ? '已核验离线启动资源' : '启动资源未就绪，请确认已使用 HTTPS 或 localhost 打开正式构建，再刷新更新缓存。'}</p>}
              </div>
              <div className="mt-2.5 flex items-center gap-2">
                <button type="button" disabled={busy} onClick={() => void doWarm()} className="ui-btn ui-btn-primary ui-btn-sm">
                  {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                  立即更新离线缓存
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void clearCache()}
                  className="ui-btn ui-btn-ghost ui-btn-sm"
                >
                  <Trash2 className="h-3.5 w-3.5" /> 清理可重建缓存
                </button>
                <a href="/?notes-offline=1#notes" className="ui-btn ui-btn-sm">进入离线笔记</a>
              </div>
            </div>

            <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
                  <CloudOff className="h-4 w-4 text-muted" /> 待补交离线操作（{ops.length} 项）
                </span>
                <button type="button" disabled={busy || ops.length === 0} onClick={() => void doFlush()} className="ui-btn ui-btn-sm">
                  立即补交
                </button>
              </div>
              {ops.length === 0 ? (
                <div className="text-[12px] text-muted-soft">当前没有待补交的离线操作</div>
              ) : (
                <div className="space-y-1">
                  {ops.map((o) => (
                    <div key={o.opId} className="flex items-center justify-between rounded bg-canvas px-2.5 py-1.5 text-[12px]">
                      <span className="truncate text-ink">
                        {o.kind} · {o.opId.slice(0, 8)}
                      </span>
                      <span className="text-muted-soft">{o.lastError || `等待联网（重试 ${o.retries}）`}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
                <div className="text-[13px] font-medium text-ink">标准 Markdown 压缩包</div>
                <p className="mt-1 text-[12px] text-muted">
                  按目录树导出标准 `.md` 与普通本地附件，默认跳过加密笔记。
                </p>
                <label className="mt-2 inline-flex cursor-pointer items-center gap-1.5 text-[12px] text-muted">
                  <input type="checkbox" checked={stripMarkers} onChange={(e) => setStripMarkers(e.target.checked)} />
                  移除内部段落锚点注释
                </label>
                <div className="mt-2.5">
                  <button type="button" onClick={() => packageApi.downloadStandardMarkdown(stripMarkers)} className="ui-btn ui-btn-sm">
                    <Download className="h-3.5 w-3.5" /> 导出标准 Markdown
                  </button>
                </div>
              </div>

              <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
                <div className="text-[13px] font-medium text-ink">完整知识库迁移包</div>
                <p className="mt-1 text-[12px] text-muted">
                  完整导出页面树、标签、置顶、视图、进度、收件箱、锚点、修订、本地附件原件与密文（不含本机密钥与草稿）。
                </p>
                <div className="mt-3">
                  <button type="button" onClick={() => packageApi.downloadKBPackage(false)} className="ui-btn ui-btn-primary ui-btn-sm">
                    <Download className="h-3.5 w-3.5" /> 导出完整知识库包
                  </button>
                </div>
              </div>
            </div>

            <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <span className="text-[13px] font-medium text-ink">导入完整知识库包（先预检校验，失败不覆盖原库）</span>
                <label className="ui-btn ui-btn-sm cursor-pointer">
                  <Upload className="h-3.5 w-3.5" /> 选择迁移包 JSON
                  <input
                    type="file"
                    accept="application/json,.json"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0]
                      if (f) void onSelectPackage(f)
                    }}
                  />
                </label>
              </div>
              <div className="mb-2 text-xs text-muted">覆盖非空知识库前自动保留一份本机加密副本。<a className="underline" href="/api/notes/export/before-import" download>下载上次导入前的副本</a></div>
              {preview && (
                <div className="space-y-2 rounded-md border border-hairline-soft bg-canvas p-2.5 text-[12px]">
                  <div className="text-ink">
                    预检结果：{preview.valid ? '✅ 校验通过' : '❌ 校验失败'} · 笔记 {preview.note_count} 篇 · 修订 {preview.revision_count} 条 ·
                    收件箱 {preview.capture_count} 条 · 视图 {preview.view_count} 个 · 附件原件 {preview.asset_blob_count} 个
                  </div>
                  {preview.errors && preview.errors.length > 0 && (
                    <Notice tone="error" icon={AlertTriangle}>
                      {preview.errors.join('；')}
                    </Notice>
                  )}
                  {preview.warnings && preview.warnings.length > 0 && (
                    <Notice tone="warn" icon={AlertTriangle}>
                      {preview.warnings.join('；')}
                    </Notice>
                  )}
                  {preview.valid && (
                    <button type="button" disabled={busy} onClick={() => void doImport()} className="ui-btn ui-btn-primary ui-btn-sm">
                      确认导入知识库包
                    </button>
                  )}
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
