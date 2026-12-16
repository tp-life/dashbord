import { useEffect, useState } from 'react'
import { Images, Loader2 } from 'lucide-react'
import { Dialog, Field } from '../../ui/forms'
import { assetsApi, LICENSE_META, type AssetCollection, type AssetLicense, type AssetSource, type AssetTag, type AssetView } from './api'

interface Props {
  collectItemId: string | null
  title: string
  onClose: () => void
  onSaved: (asset: AssetView) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function SaveFromCollectModal({ collectItemId, title, onClose, onSaved, onNotify }: Props) {
  const [sources, setSources] = useState<AssetSource[]>([])
  const [tags, setTags] = useState<AssetTag[]>([])
  const [collections, setCollections] = useState<AssetCollection[]>([])
  const [sourceId, setSourceId] = useState('')
  const [prefix, setPrefix] = useState('')
  const [collectionId, setCollectionId] = useState('')
  const [licenseType, setLicenseType] = useState<AssetLicense>('unknown')
  const [pickedTags, setPickedTags] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!collectItemId) return
    setLoading(true)
    setPickedTags([])
    setCollectionId('')
    setPrefix('')
    Promise.all([assetsApi.listSources(), assetsApi.listTags(), assetsApi.listCollections()])
      .then(([srcs, tgs, colls]) => {
        const writable = srcs.filter((s) => !s.read_only)
        setSources(writable)
        setTags(tgs)
        setCollections(colls)
        const def = writable.find((s) => s.is_default) || writable[0]
        setSourceId(def?.id || '')
      })
      .catch((e) => onNotify(e instanceof Error ? e.message : String(e), true))
      .finally(() => setLoading(false))
  }, [collectItemId, onNotify])

  const handleSubmit = async () => {
    if (!collectItemId || !sourceId) return
    setSaving(true)
    try {
      const saved = await assetsApi.importFromCollect(collectItemId, {
        source_id: sourceId,
        prefix: prefix.trim() || undefined,
        tag_ids: pickedTags.length ? pickedTags : undefined,
        collection_id: collectionId || undefined,
        license_type: licenseType,
      })
      onSaved(saved)
      onClose()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open={Boolean(collectItemId)}
      onClose={onClose}
      title="转存到素材中心"
      description={title ? `条目：${title}` : '将收藏的文件或媒体链接转存到素材中心 OSS/本机卷中。'}
      footer={
        <div className="flex justify-end gap-2">
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button
            type="button"
            className="ui-btn ui-btn-primary"
            disabled={saving || loading || !sourceId}
            onClick={() => void handleSubmit()}
          >
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Images className="h-3.5 w-3.5" />}
            {saving ? '转存中…' : '确认转存'}
          </button>
        </div>
      }
    >
      {loading ? (
        <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 加载存储源中…
        </div>
      ) : sources.length === 0 ? (
        <div className="py-4 text-xs text-tone-warn">素材中心还没有可写的存储源，请先前往「素材中心」添加一个非只读的 OSS 桶或本机目录。</div>
      ) : (
        <div className="space-y-3">
          <Field label="目标存储源 *">
            <select className="ui-input text-xs" value={sourceId} onChange={(e) => setSourceId(e.target.value)}>
              {sources.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name} ({s.kind === 's3' ? s.bucket || s.provider : '本机卷'})
                </option>
              ))}
            </select>
          </Field>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="存放前缀（可选）">
              <input
                className="ui-input font-mono text-xs"
                value={prefix}
                onChange={(e) => setPrefix(e.target.value)}
                placeholder="留空使用存储源默认前缀"
              />
            </Field>
            <Field label="版权 / 授权状态">
              <select className="ui-input text-xs" value={licenseType} onChange={(e) => setLicenseType(e.target.value as AssetLicense)}>
                {(Object.keys(LICENSE_META) as AssetLicense[]).map((k) => (
                  <option key={k} value={k}>
                    {LICENSE_META[k].label}
                  </option>
                ))}
              </select>
            </Field>
          </div>

          {collections.length > 0 && (
            <Field label="同时加入素材集（可选）">
              <select className="ui-input text-xs" value={collectionId} onChange={(e) => setCollectionId(e.target.value)}>
                <option value="">不加入</option>
                {collections.filter((c) => !c.archived).map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
            </Field>
          )}

          {tags.length > 0 && (
            <Field label="顺手打标签（可选）">
              <div className="flex flex-wrap gap-1.5">
                {tags.map((t) => {
                  const on = pickedTags.includes(t.id)
                  return (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => setPickedTags((prev) => (on ? prev.filter((x) => x !== t.id) : [...prev, t.id]))}
                      className={`rounded-full border px-2.5 py-0.5 text-[11px] ${
                        on ? 'border-primary bg-primary text-white' : 'border-hairline-soft bg-surface text-body'
                      }`}
                    >
                      #{t.name}
                    </button>
                  )
                })}
              </div>
            </Field>
          )}
        </div>
      )}
    </Dialog>
  )
}
