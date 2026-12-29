import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, HardDrive, Loader2, Lock, Paperclip, Pin, ShieldCheck } from 'lucide-react'
import { Dialog, Notice, Pill, Segmented, useShell } from './runtime'
import { attachmentsManageApi, type AttachmentAuditReport } from './api'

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
  }, [open, load])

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
            onChange={setKind}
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

        <div className="max-h-[50vh] space-y-1.5 overflow-y-auto">
          {loading && !report ? (
            <div className="flex items-center justify-center py-12 text-muted">
              <Loader2 className="h-5 w-5 animate-spin" />
            </div>
          ) : !report?.items.length ? (
            <div className="flex flex-col items-center justify-center gap-2 py-12 text-[13px] text-muted-soft">
              <Paperclip className="h-6 w-6 opacity-50" />
              <span>当前筛选下暂无受管附件</span>
            </div>
          ) : (
            report.items.map((a) => (
              <div key={a.id} className="flex items-center justify-between gap-2 rounded-md border border-hairline-soft bg-surface/40 px-3 py-2 text-[12.5px]">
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
                    {fmtBytes(a.size_bytes)}
                    {a.note_title ? ` · 所属：${a.note_title}` : ''}
                    {a.sha256 ? ` · SHA256:${a.sha256.slice(0, 10)}` : ''}
                  </div>
                </div>
                <button
                  type="button"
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
