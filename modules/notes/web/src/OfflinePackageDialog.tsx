import { useState } from 'react'
import { AlertTriangle, CloudOff, Download, HardDrive, Loader2, RefreshCw, Trash2, Upload } from 'lucide-react'
import { Dialog, Notice, Segmented, useShell } from './runtime'
import { packageApi, type KBPackagePreview, type Note } from './api'
import {
  clearRebuildableOfflineCache,
  flushOfflineOps,
  listOfflineOps,
  loadOfflinePolicy,
  saveOfflinePolicy,
  warmOfflineCache,
  type OfflinePolicy,
  type OfflinePolicyMode,
} from './offlineStore'

/**
 * 离线缓存策略、待交队列与双格式迁移包弹窗（Phase 7）。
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
  const [ops, setOps] = useState(() => listOfflineOps())
  const [busy, setBusy] = useState(false)
  const [stripMarkers, setStripMarkers] = useState(true)
  const [importBundle, setImportBundle] = useState<unknown>(null)
  const [preview, setPreview] = useState<KBPackagePreview | null>(null)

  const setMode = (mode: OfflinePolicyMode) => {
    const next = { ...policy, mode }
    setPolicy(next)
    saveOfflinePolicy(next)
  }

  const doWarm = async () => {
    setBusy(true)
    try {
      const next = await warmOfflineCache(notes, policy)
      setPolicy(next)
      notify(`已完成离线缓存：${next.cachedCount} 篇普通笔记（加密笔记已自动排除）`)
    } finally {
      setBusy(false)
    }
  }

  const doFlush = async () => {
    setBusy(true)
    try {
      const r = await flushOfflineOps()
      setOps(listOfflineOps())
      notify(`离线补交完成：成功 ${r.succeeded} 项，剩余 ${r.remaining} 项`)
      if (r.succeeded > 0) onMutated?.()
    } finally {
      setBusy(false)
    }
  }

  const onSelectPackage = async (file: File) => {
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

  const doImport = async () => {
    if (!importBundle || !preview?.valid) return
    setBusy(true)
    try {
      const r = await packageApi.importKBPackage(importBundle)
      notify(`已导入知识库包：恢复 ${r.restored} 条记录`)
      setImportBundle(null)
      setPreview(null)
      onMutated?.()
      onClose()
    } catch (e: any) {
      notify('导入失败（原库已保护）：' + e.message, true)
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
              <div className="text-[12px] text-muted">
                当前已缓存 <strong className="text-ink">{policy.cachedCount}</strong> 篇（{(policy.cachedBytes / 1024).toFixed(1)} KB）
                {policy.lastSyncedAt > 0 && ` · 更新于 ${new Date(policy.lastSyncedAt).toLocaleString()}`}
                。受保护/加密笔记绝不明文落盘。
              </div>
              <div className="mt-2.5 flex items-center gap-2">
                <button type="button" disabled={busy} onClick={() => void doWarm()} className="ui-btn ui-btn-primary ui-btn-sm">
                  {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                  立即更新离线缓存
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setPolicy(clearRebuildableOfflineCache())
                    notify('已清理可重建离线缓存（未提交草稿与队列保留）')
                  }}
                  className="ui-btn ui-btn-ghost ui-btn-sm"
                >
                  <Trash2 className="h-3.5 w-3.5" /> 清理可重建缓存
                </button>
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
