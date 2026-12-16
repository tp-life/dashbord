import { useCallback, useEffect, useState } from 'react'
import {
  AlertTriangle,
  BarChart3,
  Check,
  Cloud,
  CopyCheck,
  Film,
  File as FileIcon,
  HardDrive,
  Image as ImageIcon,
  Loader2,
  Merge,
  Music,
  RefreshCw,
} from 'lucide-react'
import { formatBytes } from '../../api'
import type { ConfirmState } from '../../components/ConfirmModal'
import { Dialog } from '../../ui/forms'
import { Notice, Segmented } from '../../ui/kit'
import {
  assetsApi,
  KIND_LABEL,
  type AssetDuplicateGroup,
  type AssetKind,
  type AssetStorageAnalytics,
} from './api'

interface Props {
  open: boolean
  onClose: () => void
  onChanged: () => void
  onNotify: (msg: string, isError?: boolean) => void
  onSelectAsset?: (id: string) => void
  onConfirm: (state: ConfirmState) => void
}

const KIND_BAR_COLOR: Record<AssetKind, string> = {
  image: 'bg-sky-500',
  video: 'bg-violet-500',
  audio: 'bg-emerald-500',
  file: 'bg-amber-500',
}

export function InsightsModal({ open, onClose, onChanged, onNotify, onSelectAsset, onConfirm }: Props) {
  const [tab, setTab] = useState<'storage' | 'duplicates'>('storage')
  const [loading, setLoading] = useState(false)
  const [stats, setStats] = useState<AssetStorageAnalytics | null>(null)
  const [groups, setGroups] = useState<AssetDuplicateGroup[]>([])
  const [keepByHash, setKeepByHash] = useState<Record<string, string>>({})
  const [delRemoteByHash, setDelRemoteByHash] = useState<Record<string, boolean>>({})
  const [mergingHash, setMergingHash] = useState<string | null>(null)
  const [backfilling, setBackfilling] = useState<string | null>(null)

  const load = useCallback(async () => {
    if (!open) return
    setLoading(true)
    try {
      const [st, dup] = await Promise.all([assetsApi.storageAnalytics(), assetsApi.duplicateGroups()])
      setStats(st)
      setGroups(dup.groups || [])
      setKeepByHash((prev) => {
        const next = { ...prev }
        for (const g of dup.groups || []) {
          if (!next[g.sha256] && g.items.length > 0) {
            // Default to item with most tags, then earliest created
            const best = [...g.items].sort((a, b) => (b.tag_ids?.length || 0) - (a.tag_ids?.length || 0))[0]
            next[g.sha256] = best.id
          }
        }
        return next
      })
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setLoading(false)
    }
  }, [open, onNotify])

  useEffect(() => {
    if (open) void load()
  }, [open, load])

  const handleBackfill = async (sourceId?: string) => {
    setBackfilling(sourceId || 'all')
    try {
      const res = await assetsApi.backfillSHA256({ source_id: sourceId, limit: 40 })
      onNotify(`SHA-256 指纹补全完成：更新 ${res.updated} · 跳过(大文件) ${res.skipped}${res.failed ? ` · 失败 ${res.failed}` : ''}`)
      onChanged()
      void load()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setBackfilling(null)
    }
  }

  const handleMerge = (g: AssetDuplicateGroup) => {
    const keep = g.items.find((x) => x.id === keepByHash[g.sha256]) || g.items[0]
    if (!keep) return
    const remove = g.items.filter((x) => x.id !== keep.id)
    if (remove.length === 0) return
    const ids = remove.map((x) => x.id)
    if (!delRemoteByHash[g.sha256]) {
      void merge(g, keep.id, ids, false)
      return
    }
    onConfirm({
      title: `合并并删除 ${remove.length} 个重复文件`,
      description: `保留「${keep.title}」，其余 ${remove.length} 项的标签、素材集和打点合并过去，OSS 里的原文件永久删除，不可恢复。删除前会先核对保留的文件完好。`,
      impactTitle: '将删除的文件',
      impactItems: remove.map((x) => `${x.source_name || ''} ${x.object_key}`.trim()),
      confirmLabel: '合并并删除',
      danger: true,
      scene: 'assets_delete_remote',
      onConfirm: () => void merge(g, keep.id, ids, true),
    })
  }

  const merge = async (g: AssetDuplicateGroup, keepId: string, removeIds: string[], deleteRemote: boolean) => {
    setMergingHash(g.sha256)
    try {
      const res = await assetsApi.mergeDuplicates({
        keep_id: keepId,
        remove_ids: removeIds,
        delete_remote: deleteRemote,
      })
      onNotify(
        `已归并 ${res.merged} 个重复条目（标签、素材集与打点已合并保留${res.remote_deleted ? `，并删除 ${res.remote_deleted} 个远端冗余对象` : ''}）`,
      )
      if (res.failed.length > 0) {
        const first = res.failed[0]
        onNotify(`${res.failed.length} 项没有删除远端文件。「${first.title}」：${first.error}`, true)
      }
      onChanged()
      void load()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setMergingHash(null)
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      wide
      title="素材资产洞察与去重"
      description="多桶存储占用统计、缺失指纹/远端巡检，以及基于 SHA-256 的安全合并去重向导。"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <button type="button" className="ui-btn text-xs" disabled={loading} onClick={() => void load()}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新统计
          </button>
          <button type="button" className="ui-btn" onClick={onClose}>
            关闭
          </button>
        </div>
      }
    >
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-2">
          <Segmented
            value={tab}
            onChange={(v) => setTab(v as 'storage' | 'duplicates')}
            options={[
              { value: 'storage', label: '多桶存储看板' },
              {
                value: 'duplicates',
                label: `重复素材去重${stats?.duplicate_groups ? ` (${stats.duplicate_groups})` : ''}`,
              },
            ]}
          />
          {stats && stats.total_missing_sha256 > 0 && (
            <button
              type="button"
              className="ui-btn text-xs"
              disabled={Boolean(backfilling)}
              onClick={() => void handleBackfill()}
            >
              {backfilling === 'all' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CopyCheck className="h-3.5 w-3.5" />}
              补全缺失 SHA-256 ({stats.total_missing_sha256})
            </button>
          )}
        </div>

        {loading && !stats ? (
          <div className="flex items-center justify-center gap-2 py-12 text-xs text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 统计分析中…
          </div>
        ) : tab === 'storage' && stats ? (
          <div className="space-y-4">
            {/* Summary cards */}
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
              <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="text-[11px] text-muted">纳管素材总量</div>
                <div className="mt-1 text-lg font-semibold text-ink">{stats.total_assets}</div>
                <div className="text-[11px] text-muted">{formatBytes(stats.total_bytes)}</div>
              </div>
              <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="text-[11px] text-muted">待打标整理</div>
                <div className="mt-1 text-lg font-semibold text-ink">{stats.total_untagged}</div>
                <div className="text-[11px] text-muted">
                  占比 {stats.total_assets ? Math.round((stats.total_untagged / stats.total_assets) * 100) : 0}%
                </div>
              </div>
              <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="text-[11px] text-muted">精确重复组</div>
                <div className="mt-1 text-lg font-semibold text-primary">{stats.duplicate_groups}</div>
                <div className="text-[11px] text-muted">可回收 {formatBytes(stats.reclaimable_bytes)}</div>
              </div>
              <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="text-[11px] text-muted">远端缺失 / 无指纹</div>
                <div className="mt-1 text-lg font-semibold text-amber-600">{stats.total_remote_missing}</div>
                <div className="text-[11px] text-muted">缺失 SHA-256：{stats.total_missing_sha256}</div>
              </div>
            </div>

            {/* Kind breakdown bar */}
            {stats.total_bytes > 0 && (
              <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="flex items-center justify-between text-xs font-medium text-ink">
                  <span className="flex items-center gap-1.5">
                    <BarChart3 className="h-3.5 w-3.5 text-primary" /> 按类型存储占比
                  </span>
                  <span className="text-muted">{formatBytes(stats.total_bytes)}</span>
                </div>
                <div className="flex h-2.5 w-full overflow-hidden rounded-full bg-surface-strong">
                  {(['video', 'image', 'audio', 'file'] as AssetKind[]).map((k) => {
                    const bytes = stats.by_kind_bytes[k] || 0
                    const pct = (bytes / stats.total_bytes) * 100
                    if (pct <= 0) return null
                    return (
                      <div
                        key={k}
                        className={KIND_BAR_COLOR[k]}
                        style={{ width: `${Math.max(1, pct)}%` }}
                        title={`${KIND_LABEL[k]}：${formatBytes(bytes)} (${Math.round(pct)}%)`}
                      />
                    )
                  })}
                </div>
                <div className="flex flex-wrap gap-3 text-[11px] text-muted">
                  {(['video', 'image', 'audio', 'file'] as AssetKind[]).map((k) => (
                    <span key={k} className="flex items-center gap-1.5">
                      <span className={`h-2 w-2 rounded-full ${KIND_BAR_COLOR[k]}`} />
                      {KIND_LABEL[k]}：{stats.by_kind_count[k] || 0} 份 · {formatBytes(stats.by_kind_bytes[k] || 0)}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {/* Per-source breakdown */}
            <div className="space-y-2">
              <div className="text-xs font-medium text-ink">各存储源明细 ({stats.sources.length})</div>
              {stats.sources.length === 0 ? (
                <div className="rounded-lg border border-hairline-soft bg-surface p-4 text-center text-xs text-muted">暂无存储源</div>
              ) : (
                <div className="max-h-72 space-y-2 overflow-y-auto">
                  {stats.sources.map((s) => (
                    <div key={s.source_id} className="rounded-lg border border-hairline-soft bg-surface p-3 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2 font-medium text-ink">
                          {s.source_kind === 's3' ? (
                            <Cloud className="h-3.5 w-3.5 shrink-0 text-primary" />
                          ) : (
                            <HardDrive className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                          )}
                          <span className="truncate">{s.source_name}</span>
                          {s.bucket && <span className="font-mono text-[10.5px] text-muted">({s.bucket})</span>}
                          {s.read_only && <span className="rounded bg-surface-strong px-1 text-[10px] text-muted">只读</span>}
                        </div>
                        <div className="flex shrink-0 items-center gap-2">
                          <span className="font-medium text-ink">
                            {s.asset_count} 份 · {formatBytes(s.total_bytes)}
                          </span>
                          {s.missing_sha256 > 0 && (
                            <button
                              type="button"
                              className="ui-btn px-2 py-0.5 text-[11px]"
                              disabled={Boolean(backfilling)}
                              onClick={() => void handleBackfill(s.source_id)}
                            >
                              {backfilling === s.source_id ? <Loader2 className="h-3 w-3 animate-spin" /> : '补指纹'} ({s.missing_sha256})
                            </button>
                          )}
                        </div>
                      </div>
                      <div className="mt-1.5 flex flex-wrap gap-3 text-[11px] text-muted">
                        <span>图 {s.by_kind_count.image || 0}</span>
                        <span>视 {s.by_kind_count.video || 0}</span>
                        <span>音 {s.by_kind_count.audio || 0}</span>
                        <span>文件 {s.by_kind_count.file || 0}</span>
                        <span>· 未打标 {s.untagged_count}</span>
                        {s.remote_missing > 0 && (
                          <span className="flex items-center gap-0.5 text-amber-600">
                            <AlertTriangle className="h-3 w-3" /> 缺失 {s.remote_missing}
                          </span>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="space-y-3">
            {groups.length === 0 ? (
              <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface py-10 text-center text-xs text-muted">
                <div>未发现精确重复的素材。</div>
                {stats && stats.total_missing_sha256 > 0 && (
                  <div>当前有 {stats.total_missing_sha256} 份存量扫描素材尚未计算 SHA-256，点击上方「补全缺失 SHA-256」即可纳入查重。</div>
                )}
              </div>
            ) : (
              <>
                <Notice tone="info">
                  合并去重会自动把重复项的<strong>标签、所属素材集、时间码打点与非空备注/版权说明</strong>全部合并到你选择保留的主素材中，绝不丢失整理成果。
                </Notice>
                <div className="max-h-[420px] space-y-3 overflow-y-auto">
                  {groups.map((g) => {
                    const keepId = keepByHash[g.sha256] || g.items[0]?.id
                    const removeItems = g.items.filter((x) => x.id !== keepId)
                    const canDeleteRemote = removeItems.length > 0 && removeItems.every((x) => x.source_kind === 's3' && !x.read_only)
                    const busy = mergingHash === g.sha256
                    return (
                      <div key={g.sha256} className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3 text-xs">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span
                              className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${
                                g.cross_source ? 'bg-violet-500/15 text-violet-600' : 'bg-amber-500/15 text-amber-600'
                              }`}
                            >
                              {g.cross_source ? '跨桶重复' : '同桶重复'}
                            </span>
                            <span className="font-medium text-ink">
                              {g.count} 份相同 · 单份 {formatBytes(g.size_bytes)} · 可省 {formatBytes(g.reclaimable_bytes)}
                            </span>
                            <span className="font-mono text-[10px] text-muted">{g.sha256.slice(0, 12)}</span>
                          </div>
                          <div className="flex items-center gap-2">
                            <label
                              className={`flex items-center gap-1 text-[11px] ${canDeleteRemote ? 'text-body' : 'cursor-not-allowed text-muted/60'}`}
                              title={canDeleteRemote ? '合并后同时删除重复项对应的 OSS 远端文件' : '包含只读桶或本机卷文件，仅支持移入回收站，不会删除磁盘原文件'}
                            >
                              <input
                                type="checkbox"
                                disabled={!canDeleteRemote}
                                checked={canDeleteRemote && Boolean(delRemoteByHash[g.sha256])}
                                onChange={(e) => setDelRemoteByHash((prev) => ({ ...prev, [g.sha256]: e.target.checked }))}
                              />
                              同步删 OSS 重复文件
                            </label>
                            <button
                              type="button"
                              className="ui-btn ui-btn-primary text-xs"
                              disabled={busy}
                              onClick={() => handleMerge(g)}
                            >
                              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Merge className="h-3.5 w-3.5" />}
                              保留选中项并合并
                            </button>
                          </div>
                        </div>

                        <div className="space-y-1">
                          {g.items.map((it) => {
                            const isKeep = keepId === it.id
                            return (
                              <div
                                key={it.id}
                                onClick={() => setKeepByHash((prev) => ({ ...prev, [g.sha256]: it.id }))}
                                className={`flex cursor-pointer items-center gap-2.5 rounded-md border px-2.5 py-1.5 transition ${
                                  isKeep ? 'border-primary bg-primary-soft/30' : 'border-hairline-soft bg-page hover:border-hairline-strong'
                                }`}
                              >
                                <span
                                  className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-full border ${
                                    isKeep ? 'border-primary bg-primary text-white' : 'border-hairline-strong'
                                  }`}
                                >
                                  {isKeep && <Check className="h-3 w-3" />}
                                </span>
                                <div className="h-8 w-12 shrink-0 overflow-hidden rounded bg-surface-strong">
                                  {it.thumb_url ? (
                                    <img src={it.thumb_url} alt={it.title} className="h-full w-full object-cover" />
                                  ) : (
                                    <div className="flex h-full w-full items-center justify-center text-muted">
                                      {it.kind === 'video' ? (
                                        <Film className="h-3.5 w-3.5" />
                                      ) : it.kind === 'audio' ? (
                                        <Music className="h-3.5 w-3.5" />
                                      ) : it.kind === 'image' ? (
                                        <ImageIcon className="h-3.5 w-3.5" />
                                      ) : (
                                        <FileIcon className="h-3.5 w-3.5" />
                                      )}
                                    </div>
                                  )}
                                </div>
                                <div className="min-w-0 flex-1">
                                  <div className="flex items-center gap-2">
                                    <span className="truncate font-medium text-ink">{it.title}</span>
                                    <span className="shrink-0 rounded bg-surface-strong px-1.5 py-0 text-[10px] text-muted">
                                      {it.source_name || it.source_id}
                                    </span>
                                    {isKeep && <span className="shrink-0 text-[10px] font-medium text-primary">保留主项</span>}
                                  </div>
                                  <div className="truncate font-mono text-[10.5px] text-muted">
                                    {it.object_key} · {it.tag_ids?.length || 0} 标签
                                  </div>
                                </div>
                                {onSelectAsset && (
                                  <button
                                    type="button"
                                    className="shrink-0 text-[11px] text-muted hover:text-primary"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      onSelectAsset(it.id)
                                      onClose()
                                    }}
                                  >
                                    查看
                                  </button>
                                )}
                              </div>
                            )
                          })}
                        </div>
                      </div>
                    )
                  })}
                </div>
              </>
            )}
          </div>
        )}
      </div>
    </Dialog>
  )
}
