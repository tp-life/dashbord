/** 通过宿主公开插槽装配可选导航。每个贡献者独立发布、卸载和重试，项目页面只读取当前挂载的快照。 */
import { Fragment, memo, Suspense, useCallback, useLayoutEffect, useMemo, useState, type ReactNode } from 'react'
import type { PanelSlotContribution } from '@workbench/sdk'
import { useSlotPanels } from '@workbench/shell'
import type { NavItem } from './runtime'
import type { ProjectsNavItem, ProjectsNavPayload, ProjectsNavSection } from './contract'
import { DetailBoundary } from './DeferredSection'
import { sectionPublisher } from './navigationProtocol'

type HostPayload = Omit<ProjectsNavPayload, 'publish'>
type Entry = PanelSlotContribution<ProjectsNavPayload>
type Publication = { render: Entry['render']; section: ProjectsNavSection }
type SectionProps = {
  entry: Entry
  entryKey: string
  payload: HostPayload
  onPublish: (key: string, render: Entry['render'], value: ProjectsNavSection | null) => void
}

/** 接收 SectionProps（贡献标识、渲染入口、导航上下文与发布回调），返回单个贡献组件。
 * 先建立独立发布通道再挂载子组件，确保子组件首次布局时发布的结果可用。异常、卸载和同名替换都会注销旧通道。 */
const SectionHost = memo(function SectionHost({ entry, entryKey, payload, onPublish }: SectionProps) {
  const Render = entry.render
  const [channel, setChannel] = useState<{ render: Entry['render'] } & ReturnType<typeof sectionPublisher>>()
  useLayoutEffect(() => {
    const publisher = sectionPublisher(section => onPublish(entryKey, Render, section))
    setChannel({ render: Render, ...publisher })
    return publisher.dispose
  }, [entryKey, Render, onPublish])
  // 仅在真实上下文改变时生成新参数，避免贡献发布后触发自身无休止地重新渲染。
  const input = useMemo<ProjectsNavPayload | null>(() => {
    if (!channel || channel.render !== Render) return null
    // 不同贡献各自得到独立的标识与名称副本，任一扩展都不能改写其他扩展接收的目录。
    return {
      ...payload, projects: payload.projects.map(project => ({ ...project })), publish: channel.publish,
      navigate: (key, options) => { if (channel.mounted()) payload.navigate(key, options) },
      openProject: (id, ref) => { if (channel.mounted()) payload.openProject(id, ref) },
    }
  }, [channel, Render, payload])
  return input ? <Render payload={input} ctx={undefined as any} /> : null
})

/** 接收 payload（项目导航公开上下文）、scope（本次工作区标识）和 locked（访问是否失效）。
 * 返回常驻插槽节点及宿主顺序的分区。未授权时立即隐藏所有旧回调，重新挂载前不会把旧统计交给列表。 */
export function useNavSections(payload: HostPayload, scope: string | null, locked: boolean): { host: ReactNode; sections: ProjectsNavSection[] } {
  const entries = useSlotPanels<ProjectsNavPayload>('projects.nav.sections')
  const [published, setPublished] = useState(() => new Map<string, Publication>())
  /** 接收 key（工作区内贡献键）、render（发布来源）和 section（快照或注销标记），无返回值。
   * 同名替换后旧组件的注销不能移除新组件的结果。已失效的页面和命令不保留在映射中。 */
  const onPublish = useCallback((key: string, render: Entry['render'], section: ProjectsNavSection | null) => {
    setPublished(previous => {
      if (!section && previous.get(key)?.render !== render) return previous
      const next = new Map(previous)
      if (section) next.set(key, { render, section })
      else next.delete(key)
      return next
    })
  }, [])
  // 按实际的插槽拓扑和已发布内容缓存。快捷键、弹窗等局部状态变化不重新投影整个项目目录。
  const keyed = useMemo(() => locked ? [] : entries.map(entry => ({
    entry, key: JSON.stringify([scope, entry.contributorId, entry.id]),
  })), [locked, entries, scope])
  const sections = useMemo(() => {
    const result: ProjectsNavSection[] = []
    for (const { entry, key } of keyed) {
      const item = published.get(key)
      if (item && item.render === entry.render) result.push(item.section)
    }
    return result
  }, [keyed, published])
  // 错误边界包住持有发布通道的实例。重试只重新挂载故障分区，其他贡献与已打开的项目保持原状态。
  const host = <Fragment key="projects.nav.sections">
    {keyed.map(({ entry, key }) => (
      <DetailBoundary key={key} message="一个项目导航扩展未能加载，其他项目功能仍可使用。">
        <Suspense fallback={null}>
          <SectionHost entry={entry} entryKey={key} payload={payload} onPublish={onPublish} />
        </Suspense>
      </DetailBoundary>
    ))}
  </Fragment>
  return { host, sections }
}

/** 接收 section（当前页面的提供方）和 pageKey（路由键），返回扩展页。页面工厂在独立组件中调用，异常由外层边界处理。 */
export function SectionPage({ section, pageKey }: { section: ProjectsNavSection; pageKey: string }) {
  return <div className="contents" data-project-key-scope="external" data-project-extension-page={pageKey}>{section.page(pageKey)}</div>
}

/** 接收 item（已核对的分区入口），返回宿主导航项。扩展图标仅作装饰，图标异常和加载延迟都不能隐藏入口文字。 */
export function sectionNavItem(item: ProjectsNavItem): NavItem {
  const Icon = item.icon
  /** 接收 className（可选样式），返回图标或空节点。故障只清除图标，保留可访问的页面名。 */
  function OptionalIcon({ className }: { className?: string }) {
    return Icon ? <DetailBoundary message={null}><Suspense fallback={null}><Icon className={className} /></Suspense></DetailBoundary> : null
  }
  return {
    id: item.id, label: item.label, icon: Icon ? OptionalIcon as NavItem['icon'] : undefined,
    section: item.section, badge: item.badge, alert: item.alert, pulse: item.pulse, dot: item.dot,
  }
}
