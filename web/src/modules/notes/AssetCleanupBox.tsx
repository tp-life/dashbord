import { useState } from 'react'
import { Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { cleanupApi, formatFileSize, type CleanupReport } from './api'

/** 设置 › 笔记: finds attachments nothing refers to and sets them aside for 30 days. */
export function AssetCleanupBox() {
  const { notify, confirm } = useShell()
  const [rep, setRep] = useState<CleanupReport | null>(null)
  const [busy, setBusy] = useState(false)
  const run = async (fn: () => Promise<string | void>) => {
    setBusy(true)
    try {
      const msg = await fn()
      setRep(await cleanupApi.scan())
      if (msg) notify(msg)
    } catch (e: any) {
      notify('操作失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const size = (b: number) => formatFileSize(b) || '0 B'
  return (
    <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3 text-[12px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="font-medium text-ink">未引用的本机附件</div>
          <div className="mt-0.5 text-muted">
            {rep
              ? `共 ${rep.total} 个附件（${size(rep.total_bytes)}），其中 ${rep.unused.length} 个没有被引用（${size(rep.unused_bytes)}）`
              : '检查笔记、历史版本、收藏和日程等都没有引用的图片与文件（只在本机，不同步）'}
          </div>
        </div>
        <div className="flex gap-1.5">
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void run(async () => {})}>
            {busy && <Loader2 className="h-3 w-3 animate-spin" />}
            {rep ? '重新扫描' : '扫描'}
          </button>
          {rep && rep.unused.length > 0 && (
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              disabled={busy || rep.blocked.length > 0}
              onClick={() =>
                confirm({
                  title: `清理 ${rep.unused.length} 个未引用的附件？`,
                  description: `文件先移到隔离区保留 ${rep.keep_days} 天，期间可以恢复，打开原地址也会自动恢复，到期后删除。`,
                  confirmLabel: '清理',
                  danger: true,
                  onConfirm: () =>
                    run(async () => {
                      const r = await cleanupApi.clean()
                      return `已移到隔离区 ${r.moved} 个附件（${size(r.bytes)}）`
                    }),
                })
              }
            >
              清理
            </button>
          )}
        </div>
      </div>
      {rep && rep.blocked.length > 0 && (
        <div className="rounded-md border border-hairline-soft p-2 text-muted">
          以下加密笔记引用了哪些附件还不清楚，解锁一次后重新扫描才能清理：
          <div className="mt-1 flex flex-wrap gap-x-3 gap-y-1">
            {rep.blocked.map((b) => (
              <a key={b.id} href={`#notes/${b.id}`} target="_blank" rel="noreferrer" className="text-primary hover:underline">
                {b.title || '无标题'}
                {b.revisions_only ? '（旧的历史版本，也可先清理历史版本）' : ''}
              </a>
            ))}
          </div>
        </div>
      )}
      {rep && rep.unused.length > 0 && (
        <ul className="max-h-40 space-y-0.5 overflow-y-auto text-muted">
          {rep.unused.slice(0, 100).map((f) => (
            <li key={f.name} className="flex justify-between gap-3">
              <a href={`/api/notes/assets/${f.name}`} target="_blank" rel="noreferrer" className="text-primary hover:underline truncate font-mono text-[11px]">
                {f.name}
              </a>
              <span className="shrink-0">{size(f.size)}</span>
            </li>
          ))}
          {rep.unused.length > 100 && <li>还有 {rep.unused.length - 100} 个</li>}
        </ul>
      )}
      {rep && rep.quarantined.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-2 text-muted">
          <span>
            隔离区有 {rep.quarantined.length} 个附件（{size(rep.quarantined.reduce((a, f) => a + f.size, 0))}），移入 {rep.keep_days} 天后删除
          </span>
          <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void run(async () => `已恢复 ${(await cleanupApi.restore()).restored} 个附件`)}>
            全部恢复
          </button>
        </div>
      )}
    </div>
  )
}
