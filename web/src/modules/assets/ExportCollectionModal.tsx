import { useEffect, useState } from 'react'
import { CheckCircle2, Download, FileText, FolderOutput, Loader2, XCircle } from 'lucide-react'
import { Dialog, Field, Switch } from '../../ui/forms'
import { Notice } from '../../ui/kit'
import { PathPickButton } from '../../ui/PathPickButton'
import { assetsApi, type AssetCollection } from './api'

interface Props {
  collection: AssetCollection | null
  localAllowed: boolean
  onClose: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

const LAST_DIR_KEY = 'dashbord_assets_last_export_dir'

export function ExportCollectionModal({ collection, localAllowed, onClose, onNotify }: Props) {
  const [targetDir, setTargetDir] = useState('')
  const [layout, setLayout] = useState<'by_kind' | 'flat_numbered'>('by_kind')
  const [localMode, setLocalMode] = useState<'symlink' | 'copy'>('symlink')
  const [includeManifest, setIncludeManifest] = useState(true)
  const [running, setRunning] = useState(false)
  const [result, setResult] = useState<{
    target_dir: string
    exported: number
    linked: number
    skipped: number
    failed: number
    manifest_path?: string
    items: { asset_id: string; title: string; rel_path: string; status: string; error?: string }[]
  } | null>(null)

  useEffect(() => {
    if (!collection) return
    setResult(null)
    try {
      const saved = localStorage.getItem(LAST_DIR_KEY)
      if (saved) {
        const cleanBase = saved.replace(/[\\/]+$/, '')
        const slug = collection.name.replace(/[^\p{L}\p{N}_-]+/gu, '_').slice(0, 40) || 'pack'
        setTargetDir(`${cleanBase}/${slug}`)
      } else {
        const slug = collection.name.replace(/[^\p{L}\p{N}_-]+/gu, '_').slice(0, 40) || 'pack'
        setTargetDir(`~/Videos/dashbord-assets/${slug}`)
      }
    } catch {
      setTargetDir('~/Videos/dashbord-assets/pack')
    }
  }, [collection])

  const handleExport = async () => {
    if (!collection) return
    if (!targetDir.trim()) {
      onNotify('请填写导出目标目录', true)
      return
    }
    setRunning(true)
    setResult(null)
    try {
      const res = await assetsApi.exportCollectionLocal(collection.id, {
        target_dir: targetDir.trim(),
        layout,
        local_mode: localMode,
        include_manifest: includeManifest,
      })
      setResult(res)
      try {
        const parent = targetDir.trim().replace(/[\\/][^\\/]+[\\/]?$/, '')
        if (parent) localStorage.setItem(LAST_DIR_KEY, parent)
      } catch {
        // ignore
      }
      if (res.failed === 0) {
        onNotify(`已导出到 ${res.target_dir}（下载 ${res.exported} · 软链 ${res.linked} · 跳过 ${res.skipped}）`)
      } else {
        onNotify(`导出完成，但有 ${res.failed} 项失败`, true)
      }
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setRunning(false)
    }
  }

  const handleDownloadManifest = () => {
    if (!collection) return
    const url = `/api/assets/collections/${encodeURIComponent(collection.id)}/manifest?layout=${encodeURIComponent(layout)}&download=1`
    window.open(url, '_blank', 'noopener')
  }

  return (
    <Dialog
      open={Boolean(collection)}
      onClose={onClose}
      wide
      title={`落地到剪辑目录 · ${collection?.name || ''}`}
      description="将素材集中的 OSS 文件并发下载、本机卷文件自动软链接，并生成带标签/打点/版权署名的 MANIFEST.md。"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <button type="button" className="ui-btn text-xs" onClick={handleDownloadManifest}>
            <FileText className="h-3.5 w-3.5" /> 仅下载 MANIFEST.md
          </button>
          <div className="flex items-center gap-2">
            <button type="button" className="ui-btn" onClick={onClose}>
              关闭
            </button>
            {localAllowed && (
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={running || !targetDir.trim()}
                onClick={() => void handleExport()}
              >
                {running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderOutput className="h-3.5 w-3.5" />}
                {running ? '导出中…' : '开始落地导出'}
              </button>
            )}
          </div>
        </div>
      }
    >
      <div className="space-y-4">
        {!localAllowed && (
          <Notice tone="warn">
            当前为服务器部署模式，无法直接写入你的本机剪辑目录。你可以点击左下角下载 MANIFEST.md 清单，或在桌面端使用一键落地。
          </Notice>
        )}

        {localAllowed && (
          <>
            <Field label="本机目标目录 *">
              <div className="flex items-center gap-1.5">
                <input
                  className="ui-input flex-1 font-mono text-xs"
                  value={targetDir}
                  onChange={(e) => setTargetDir(e.target.value)}
                  placeholder="~/Videos/2026-12-AI测评/assets"
                />
                <PathPickButton
                  directory
                  current={targetDir}
                  title="选择导出目标目录"
                  onPick={(p) => setTargetDir(p)}
                />
              </div>
              <div className="mt-1 text-[11px] text-muted">
                支持 <code className="font-mono">~/</code> 自动展开；目录不存在时会自动创建，同名同大小文件将自动跳过避免重复下载。
              </div>
            </Field>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Field label="目录组织方式">
                <select className="ui-input text-xs" value={layout} onChange={(e) => setLayout(e.target.value as 'by_kind' | 'flat_numbered')}>
                  <option value="by_kind">按素材类型分目录（01_video / 02_audio / 03_image）</option>
                  <option value="flat_numbered">按素材集顺序编号平铺（01_xxx.mp4）</option>
                </select>
              </Field>
              <Field label="本机素材卷处理策略">
                <select className="ui-input text-xs" value={localMode} onChange={(e) => setLocalMode(e.target.value as 'symlink' | 'copy')}>
                  <option value="symlink">创建软链接（秒级完成，零额外磁盘占用）</option>
                  <option value="copy">复制一份独立原文件（适合拷贝到移动硬盘）</option>
                </select>
              </Field>
            </div>

            <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3 py-2">
              <div>
                <div className="text-xs font-medium text-ink">同时生成 MANIFEST.md 对照清单</div>
                <div className="text-[11px] text-muted">汇总文件路径、标签、时间码打点表与版权署名，方便剪映/DaVinci 旁对照</div>
              </div>
              <Switch label="生成 MANIFEST.md" checked={includeManifest} onChange={setIncludeManifest} />
            </div>
          </>
        )}

        {result && (
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3 text-xs">
            <div className="flex flex-wrap items-center gap-3 font-medium text-ink">
              <span className="flex items-center gap-1 text-emerald-600">
                <Download className="h-3.5 w-3.5" /> 下载 {result.exported}
              </span>
              <span className="text-primary">软链 {result.linked}</span>
              <span className="text-muted">跳过 {result.skipped}</span>
              {result.failed > 0 && <span className="text-tone-err">失败 {result.failed}</span>}
            </div>
            <div className="font-mono text-[11px] text-muted">目录：{result.target_dir}</div>
            {result.manifest_path && <div className="font-mono text-[11px] text-muted">清单：{result.manifest_path}</div>}
            {result.items.length > 0 && (
              <div className="max-h-44 space-y-1 overflow-y-auto pt-1">
                {result.items.map((it) => (
                  <div key={it.asset_id} className="flex items-center justify-between gap-2 text-[11px]">
                    <span className="flex min-w-0 items-center gap-1.5 truncate">
                      {it.status === 'failed' ? (
                        <XCircle className="h-3.5 w-3.5 shrink-0 text-tone-err" />
                      ) : (
                        <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                      )}
                      <span className="truncate font-mono text-ink">{it.rel_path}</span>
                    </span>
                    <span className={`shrink-0 ${it.status === 'failed' ? 'text-tone-err' : 'text-muted'}`}>
                      {it.status === 'exported'
                        ? '已导出'
                        : it.status === 'linked'
                          ? '已软链'
                          : it.status === 'skipped'
                            ? '已存在跳过'
                            : it.error || '失败'}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  )
}
