import { Images } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { AssetsFrontendCapabilities, AssetSourceInfo } from './contract'

/** The API client loads with the first action (it is not part of the startup chunk). */
const api = () => import('./api')

// Loaded when a note first opens the picker, not with the entry chunk.
const SaveFromCollectModal = lazyComponent(() => import('./SaveFromCollectModal').then((m) => m.SaveFromCollectModal))
const AssetPickerModal = lazyComponent(() => import('./AssetPickerModal').then((m) => m.AssetPickerModal))
const ProjectAssetsCard = lazyComponent(() => import('./ProjectAssetsCard').then((m) => m.ProjectAssetsCard))

/** 项目详情插槽只用关联标识和标题，不保留对项目对象的引用。 */
type ProjectPanelPayload = { projectId: string; projectName: string }

type ListSources = AssetsFrontendCapabilities['assets.list_sources.v1']
type SaveFromCollect = AssetsFrontendCapabilities['assets.save_from_collect.v1']

const mdText = (s: string) => s.replace(/[[\]\\]/g, (c) => '\\' + c)

/** 接收 ctx（WorkbenchModuleContext），注册素材能力与项目卡片，返回清理函数，注册异常由宿主隔离。 */
export function setupAssets(ctx: WorkbenchModuleContext): CleanupFn {
  const cleanups: CleanupFn[] = [
    ctx.slots.contributePanel<ProjectPanelPayload>({
      id: 'assets.project-assets',
      contributorId: 'assets',
      target: 'projects.detail.panels',
      title: '素材',
      order: 20,
      render: ({ payload }) => <ProjectAssetsCard projectId={payload.projectId} projectName={payload.projectName} />,
    }),
    ctx.capabilities.provide<ListSources['req'], ListSources['res']>('assets.list_sources.v1', async () =>
      (await (await api()).assetsApi.listSources()).map(
        (s): AssetSourceInfo => ({
          id: s.id,
          name: s.name,
          kind: s.kind,
          provider: s.provider,
          read_only: s.read_only,
          upload_prefix: s.upload_prefix,
          bucket: s.bucket,
          endpoint: s.endpoint,
        }),
      ),
    ),
    ctx.capabilities.provide<SaveFromCollect['req'], SaveFromCollect['res']>('assets.save_from_collect.v1', ({ collect_item_id, title }) =>
      new Promise((resolve) => {
        let saved: SaveFromCollect['res']['saved'] = null
        ctx.ui.openModal({
          title: '转存到素材中心',
          chromeless: true,
          onClose: () => resolve({ saved }),
          render: ({ close }) => (
            <SaveFromCollectModal
              collectItemId={collect_item_id}
              title={title}
              onClose={close}
              onSaved={(a) => {
                saved = { id: a.id, title: a.title }
              }}
              onNotify={(msg: string, isError?: boolean) => ctx.ui.toast({ message: msg, tone: isError ? 'error' : 'info' })}
            />
          ),
        })
      }),
    ),
    ctx.slots.contributeSlash({
      id: 'assets.insert',
      contributorId: 'assets',
      target: 'notes.editor.slash',
      title: '素材中心',
      hint: '从素材中心挑选图片、视频或音频插入（支持 CDN 预设）',
      icon: Images,
      keywords: 'asset assets media sucai tuchuang oss 素材 素材中心 图床 图片 视频 音频',
      group: '媒体与引用',
      run: (ins, c) => {
        c.ui.openModal({
          title: '素材中心',
          chromeless: true,
          render: ({ close }) => (
            <AssetPickerModal
              open
              onClose={close}
              onPick={({ item, url }) => {
                close()
                if (item.kind === 'image') ins.insertMarkdown(`![${mdText(item.title)}](${url})`)
                else ins.insertMarkdown(`[${item.kind === 'video' ? '🎬 ' : item.kind === 'audio' ? '🎵 ' : '📎 '}${mdText(item.title)}](${url})`)
              }}
            />
          ),
        })
      },
    }),
  ]
  return () => cleanups.forEach((fn) => fn())
}
