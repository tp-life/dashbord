import { useState } from 'react'
import { Trash2 } from 'lucide-react'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { assetsApi, type AssetCollection } from './api'
import { CollectionCover } from './SidebarLists'

/** Creates a collection, or edits one. */
export function CollectionDialog({
  initial,
  onClose,
  onSaved,
  onDelete,
}: {
  initial: AssetCollection | null
  onClose: () => void
  onSaved: (saved: AssetCollection, created: boolean) => void
  onDelete: (coll: AssetCollection) => void
}) {
  const [name, setName] = useState(initial?.name ?? '')
  const [description, setDescription] = useState(initial?.description ?? '')
  const [pinned, setPinned] = useState(initial?.pinned ?? false)
  const [archived, setArchived] = useState(initial?.archived ?? false)
  const [cover, setCover] = useState(initial?.cover_asset_id ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const save = async () => {
    if (!name.trim() || busy) return
    setBusy(true)
    setError('')
    try {
      const body = { name: name.trim(), description: description.trim(), pinned }
      const saved = initial
        ? await assetsApi.updateCollection(initial.id, { ...body, archived, cover_asset_id: cover })
        : await assetsApi.createCollection(body)
      onSaved(saved, !initial)
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setBusy(false)
    }
  }

  return (
    <Dialog
      onClose={onClose}
      title={initial ? '编辑素材集' : '新建素材集 / 项目包'}
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <div>
            {initial && (
              <button type="button" className="ui-btn text-rose-500" onClick={() => onDelete(initial)}>
                <Trash2 className="h-3.5 w-3.5" /> 删除
              </button>
            )}
          </div>
          <div className="flex gap-2">
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={!name.trim() || busy} onClick={() => void save()}>
              {initial ? '保存' : '创建'}
            </button>
          </div>
        </div>
      }
    >
      <Field label="名称 *">
        <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="如：2026-12 AI 工具测评视频素材包" />
      </Field>
      <Field label="说明（可选）">
        <textarea
          className="ui-input min-h-[60px]"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="记录本期视频的画幅要求、BGM 风格等"
        />
      </Field>
      <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface px-3">
        <SettingRow title="置顶" description="排在侧栏素材集的最前面">
          <Switch label="置顶" checked={pinned} onChange={setPinned} />
        </SettingRow>
        {initial && (
          <SettingRow title="归档" description="收进侧栏的「已归档」，加入素材时不再列出；里面的素材不受影响">
            <Switch label="归档" checked={archived} onChange={setArchived} />
          </SettingRow>
        )}
        {initial && (
          <SettingRow title="封面" description={cover ? '显示在侧栏和素材集标题旁' : '打开素材集，选中一项后点「设为封面」'}>
            {cover ? (
              <div className="flex items-center gap-2">
                <CollectionCover assetId={cover} className="h-9 w-14" />
                <button type="button" className="ui-btn text-xs" onClick={() => setCover('')}>
                  清除
                </button>
              </div>
            ) : (
              <span className="text-xs text-muted">未设置</span>
            )}
          </SettingRow>
        )}
      </div>
      {error && <div className="text-xs text-rose-500">{error}</div>}
    </Dialog>
  )
}
