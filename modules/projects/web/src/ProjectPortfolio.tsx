/** 项目组合按现有组归属汇总，不加载单项配置。仅在该区域进入视口附近时挂载，分组请求失败不会阻塞其他卡片。 */
import { useMemo } from 'react'
import type { ProjectSummary } from './api'
import { useProjectGroups } from './ProjectGroups'
import { portfolio } from './projectList'
import { Card } from './runtime'

/** 接收 projects（活动项目）、onReload（目录重读）与 onGroup（按组进入列表），返回组数量及核实入口。读取错误独立展示，不推定归属。 */
export function ProjectPortfolio({ projects, onReload, onGroup }: {
  projects: ProjectSummary[]
  onReload: () => Promise<void>
  onGroup: (id: string) => void
}) {
  const directory = useProjectGroups(onReload)
  const { total, unknown, groups } = useMemo(() => portfolio(projects, directory),
    [projects, directory.loaded, directory.error, directory.members, directory.groups, directory.labels])
  /** 无参数，返回重新取得项目与归属的任务。任一失败由相应来源独立提示，不尝试修改归属。 */
  async function retry() {
    await Promise.all([onReload(), directory.load()])
  }
  return (
    <Card title={`项目组合 · ${total}`} flush
      actions={<button type="button" className="ui-btn ui-btn-sm" onClick={() => onGroup('*')}>全部分组</button>}>
      {!directory.loaded && !directory.error && <p className="px-4 py-2 text-[13px] text-muted">正在读取分组…</p>}
      {(directory.error || (directory.loaded && unknown > 0)) && (
        <p role="status" className="flex flex-wrap items-center gap-2 px-4 py-2 text-[12px] text-tone-warn">
          {directory.error ? '分组暂时无法读取' : `${unknown} 个项目的归属待核实`}
          <button type="button" className="ui-btn ui-btn-sm" onClick={retry}>重试</button>
        </p>
      )}
      {groups.slice(0, 6).map(group => (
        <button type="button" key={group.id} data-project-key-item onClick={() => onGroup(group.id)}
          className="flex min-h-11 w-full items-center gap-3 border-t border-hairline-soft px-4 text-left text-[13px] hover:bg-surface">
          <span className="min-w-0 flex-1 truncate font-medium text-ink">{group.name}</span>
          <span className="text-muted">{group.count} 个项目</span>
        </button>
      ))}
    </Card>
  )
}
