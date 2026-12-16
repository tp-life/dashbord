import { useCallback, useEffect, useState } from 'react'
import { ArrowUpRight, FolderOpen, Images, Link2, Plus, Unlink } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { openLink, useLiveEvent } from '../../shell/live'
import { Card } from '../../ui/kit'
import { assetsApi, type AssetCollection } from './api'
import { NameDialog } from './NameDialog'

/**
 * Displays asset collections (项目素材包) weakly linked to this project via `project_id`.
 * Automatically renders nothing when the `assets` feature switch is disabled.
 */
export function ProjectAssetsCard({ projectId, projectName }: { projectId: string; projectName: string }) {
  const assetsEnabled = useFeatures().enabled('assets')
  const { notify } = useShell()
  const [linked, setLinked] = useState<AssetCollection[]>([])
  const [allColls, setAllColls] = useState<AssetCollection[]>([])
  const [linking, setLinking] = useState(false)
  const [naming, setNaming] = useState(false)

  const load = useCallback(async () => {
    if (!assetsEnabled || !projectId) return
    try {
      const [mine, all] = await Promise.all([
        assetsApi.listCollections(projectId),
        assetsApi.listCollections(),
      ])
      setLinked(mine)
      setAllColls(all.filter((c) => !c.archived && c.project_id !== projectId))
    } catch {
      // ignore if assets is unavailable
    }
  }, [assetsEnabled, projectId])

  useEffect(() => {
    void load()
  }, [load])

  useLiveEvent((ev) => {
    if (assetsEnabled && ev.type === 'assets.changed') void load()
  })

  if (!assetsEnabled) return null

  const createPack = async (name: string) => {
    const created = await assetsApi.createCollection({ name, project_id: projectId })
    notify(`已创建并关联素材包「${created.name}」`)
    void load()
  }

  const linkExisting = async (coll: AssetCollection) => {
    try {
      await assetsApi.updateCollection(coll.id, { project_id: projectId })
      notify(`已关联素材集「${coll.name}」`)
      setLinking(false)
      void load()
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  const unlinkPack = async (coll: AssetCollection) => {
    try {
      await assetsApi.updateCollection(coll.id, { project_id: '' })
      notify(`已取消关联「${coll.name}」`)
      void load()
    } catch (e) {
      notify(e instanceof Error ? e.message : String(e), true)
    }
  }

  return (
    <Card
      title="关联素材包"
      actions={
        <div className="flex items-center gap-1.5">
          {allColls.length > 0 && (
            <button type="button" className="ui-btn ui-btn-sm text-xs" onClick={() => setLinking((v) => !v)}>
              <Link2 className="h-3 w-3" /> 关联已有
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-sm text-xs" onClick={() => setNaming(true)}>
            <Plus className="h-3 w-3" /> 新建素材包
          </button>
        </div>
      }
    >
      {naming && (
        <NameDialog
          title="新建素材包"
          label="素材包名称"
          initial={`${projectName} 素材包`}
          confirmLabel="新建并关联"
          onSubmit={createPack}
          onClose={() => setNaming(false)}
        />
      )}
      {linking && allColls.length > 0 && (
        <div className="mb-3 flex flex-wrap items-center gap-1.5 rounded-lg border border-hairline-soft bg-surface p-2 text-xs">
          <span className="text-muted">选择要关联的素材集：</span>
          {allColls.map((c) => (
            <button
              key={c.id}
              type="button"
              onClick={() => void linkExisting(c)}
              className="rounded-md border border-hairline-soft bg-page px-2 py-0.5 text-ink hover:border-primary hover:text-primary"
            >
              {c.name} ({c.item_count ?? 0})
            </button>
          ))}
        </div>
      )}

      {linked.length === 0 ? (
        <div className="flex items-center justify-between text-[12.5px] text-muted">
          <span className="flex items-center gap-1.5">
            <Images className="h-4 w-4 opacity-60" /> 尚未关联素材中心项目包（用于存放封面、B-roll、BGM 等）
          </span>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
          {linked.map((c) => (
            <div
              key={c.id}
              className="group flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-xs hover:border-primary/60"
            >
              <button
                type="button"
                onClick={() => openLink({ module: 'assets', tab: `collection/${c.id}` })}
                className="flex min-w-0 flex-1 items-center gap-2 text-left"
              >
                <FolderOpen className="h-4 w-4 shrink-0 text-primary" />
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium text-ink group-hover:text-primary">{c.name}</div>
                  <div className="truncate text-[11px] text-muted">
                    {c.item_count ?? 0} 份素材{c.description ? ` · ${c.description}` : ''}
                  </div>
                </div>
                <ArrowUpRight className="h-3.5 w-3.5 shrink-0 text-muted group-hover:text-primary" />
              </button>
              <button
                type="button"
                title="取消关联"
                onClick={() => void unlinkPack(c)}
                className="rounded p-1 text-muted opacity-0 transition hover:bg-surface-strong hover:text-tone-err group-hover:opacity-100"
              >
                <Unlink className="h-3 w-3" />
              </button>
            </div>
          ))}
        </div>
      )}
    </Card>
  )
}
