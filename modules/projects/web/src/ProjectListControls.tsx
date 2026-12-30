/** 列表视图与组合条件。只接收项目的展示字段与本模块的组目录，调整控件不触发仓库操作。 */
import { useId, useMemo, useState } from 'react'
import { useNarrowPanel } from './useNarrowPanel'
import { SearchField } from './runtime'
import type { ProjectSummary } from './api'
import { defaultView, filterCount, stages, releaseStates, platformOf, toggleValue, type Column, type Directory, type Flag, type Layout, type ListView } from './projectList'

const modes: [Layout, string][] = [['list', '列表'], ['compact', '紧凑'], ['cards', '卡片'], ['groups', '分组']]
const flags: [Flag, string][] = [['pinned', '置顶'], ['dirty', '未提交'], ['ahead', '待推送'], ['behind', '落后'], ['error', '检测异常'], ['deploy', '部署项目']]
const columns: [Column, string][] = [['stage', '阶段'], ['release', '发布记录'], ['group', '项目组'], ['tags', '标签'], ['task', '当前任务'], ['source', '分支与路径'], ['activity', '最近活动'], ['instances', '实例状态']]
const selectStyle = 'ui-select h-10 w-auto min-w-0 max-w-full text-[13px] lg:h-8'

/** 接收 active（boolean，开关状态），返回高亮样式字符串，无异常。 */
function chip(active: boolean) {
  return 'min-h-10 rounded-md border px-2.5 py-1 lg:min-h-0 text-[12px] ' + (active
    ? 'border-primary bg-primary-soft font-medium text-primary' : 'border-hairline text-muted hover:text-ink')
}

/**
 * 接收 list（完整项目列表）、groups（只读组目录）、view（视图配置）、change（提交局部配置的回调）
 * 及 total、visible（筛选后和展开后的条数）。返回列表工具栏。失效的选项仍可见且能主动清除。
 */
export function ProjectListControls({ list, archivedOnly, groups, view, change, total, visible }: {
  list: ProjectSummary[]
  archivedOnly?: boolean
  groups: Directory
  view: ListView
  change: (patch: Partial<ListView>) => void
  total: number
  visible: number
}) {
  const { hosts, tags, archived } = useMemo(() => {
    const platforms = new Set<string>()
    const labels = new Set<string>()
    let archived = 0
    for (const p of list) {
      const host = platformOf(p)
      if (host) platforms.add(host)
      for (const tag of p.tags || []) labels.add(tag)
      if (p.archived) archived++
    }
    return { hosts: [...platforms].sort(), tags: [...labels].sort(), archived }
  }, [list])
  const { ref, narrow } = useNarrowPanel(680)
  const [expanded, setExpanded] = useState(false)
  const controls = useId()
  const count = filterCount(view)
  const grouped = view.group !== '*' && view.group !== ''
  const reset = defaultView()
  return (
    <div ref={ref} className="min-w-0 space-y-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="项目视图" className="flex flex-wrap gap-1">
          {modes.map(([key, label]) => (
            <button type="button" key={key} aria-pressed={view.layout === key} className={chip(view.layout === key)}
              onClick={() => change({ layout: key })}>{label}</button>
          ))}
        </div>
        {/* 虚拟列表只挂载可见行。用完整匹配数标明本次结果，避免把尚未加载的分区当成搜索结束。 */}
        <span className="text-[12px] text-muted" role="status" data-project-count={total}>{visible === total ? total + ' 个项目' : '展开 ' + visible + ' / ' + total + ' 个项目'}</span>
        {narrow && <button className="ui-btn ml-auto min-h-10" type="button" aria-expanded={expanded}
          aria-controls={controls} onClick={() => setExpanded(value => !value)}>
          {expanded ? '收起筛选' : '筛选与字段'}{count ? ' · ' + count : ''}
        </button>}
        <div className={'flex min-w-0 max-w-full flex-wrap items-center gap-2 ' + (narrow ? 'w-full' : 'ml-auto')}>
          <select className={selectStyle} aria-label="排序方式" value={view.sort} onChange={e => change({ sort: e.target.value as ListView['sort'] })}>
            <option value="activity">最近活动</option><option value="recent">最近提交</option>
            <option value="name">名称</option><option value="dirty">改动数</option>
          </select>
          <div data-project-search className="min-w-0 max-w-full flex-1 basis-48 [&>*]:max-w-full"><SearchField value={view.query} onChange={query => change({ query })} placeholder="名称、标签、路径或分支" /></div>
        </div>
      </div>
      {/* 只收起控件，保留所有条件、选中项目和已保存列宽。切到宽屏后直接展开，不改写窄屏选择。 */}
      <div id={controls} hidden={narrow && !expanded} className="space-y-2.5">
        <div className="flex flex-wrap items-center gap-2">
          <select className={selectStyle} disabled={archivedOnly} aria-label="归档范围" value={view.archived ? 'archived' : 'live'}
            onChange={event => change({ archived: event.target.value === 'archived' })}>
            <option value="live">未归档 ({list.length - archived})</option><option value="archived">已归档 ({archived})</option>
          </select>
          <select className={selectStyle} aria-label="按项目阶段筛选" value={view.stage}
            onChange={event => change({ stage: event.target.value as ListView['stage'] })}>
            <option value="any">{view.archived ? '全部归档前阶段' : '全部阶段'}</option>
            {Object.entries(stages).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
          </select>
          <select className={selectStyle} aria-label="按发布记录筛选" value={view.release}
            title="匹配任一版本的计划或本机回执，不代表远端当前可用"
            onChange={event => change({ release: event.target.value as ListView['release'] })}>
            <option value="any">全部发布记录</option>
            {Object.entries(releaseStates).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
          </select>
          <select className={selectStyle} aria-label="筛选项目组" value={view.group} onChange={e => change({ group: e.target.value })}>
            <option value="*">全部分组</option>
            <option value="" disabled={!groups.loaded || !!groups.error}>未分组</option>
            {grouped && !groups.groups.has(view.group) && <option value={view.group} disabled>{groups.loaded ? '原分组已失效' : '待核对分组'}</option>}
            {[...groups.groups.keys()].map(id => <option key={id} value={id}>{groups.labels.get(id)}</option>)}
          </select>
          <select className={selectStyle} aria-label="项目来源" value={view.source} onChange={e => change({ source: e.target.value as ListView['source'] })}>
            <option value="any">全部来源</option><option value="empty">未绑定</option><option value="remote">仅远端</option>
            <option value="local">有本机路径</option><option value="git">本机 Git</option><option value="plain">非 Git 路径</option>
            <option value="unchecked">本机待检测</option>
          </select>
          <select className={selectStyle} aria-label="平台主机" value={view.platform} onChange={e => change({ platform: e.target.value })}>
            <option value="">全部平台</option>
            {view.platform && !hosts.includes(view.platform) && <option disabled value={view.platform}>{view.platform}（已失效）</option>}
            {hosts.map(host => <option key={host} value={host}>{host}</option>)}
          </select>
          <select className={selectStyle} aria-label="部署实例" value={view.run} onChange={e => change({ run: e.target.value as ListView['run'] })}>
            <option value="any">全部实例状态</option><option value="running">有运行实例</option><option value="bad">有异常实例</option>
            <option value="stopped">全部停止</option><option value="none">无实例</option><option value="unknown">有未知状态或未取得统计</option>
          </select>
          {!!tags.length && <select className={selectStyle} aria-label="添加标签条件" value="" onChange={e => change({ tags: [...view.tags, e.target.value] })}>
            <option value="" disabled>添加标签</option>
            {tags.map(tag => <option key={tag} disabled={view.tags.includes(tag)} value={tag}>{tag}</option>)}
          </select>}
          <button className="ui-btn ui-btn-ghost ui-btn-sm" type="button" onClick={() => change({
            query: '', source: reset.source, flags: [], stage: reset.stage, release: reset.release, run: reset.run, group: '*', platform: '', archived: false, tags: [], collapsed: [],
          })}>清除筛选</button>
        </div>
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="同时满足以下条件">
          {flags.map(([key, label]) => <button type="button" key={key} aria-pressed={view.flags.includes(key)}
            className={chip(view.flags.includes(key))} onClick={() => change({ flags: toggleValue(view.flags, key) })}>{label}</button>)}
          {view.tags.map(tag => <button type="button" key={'tag-' + tag} className={chip(true)} aria-label={'移除标签条件 ' + tag}
            onClick={() => change({ tags: toggleValue(view.tags, tag) })}>{tag} ×</button>)}
        </div>
        <details className="text-[12px] text-muted">
          <summary className="w-fit cursor-pointer">显示字段与名称宽度</summary>
          <div className="mt-2 flex flex-wrap items-center gap-3">
            {columns.map(([key, label]) => <label className="inline-flex items-center gap-1" key={key}>
              <input type="checkbox" checked={!view.hidden.includes(key)} onChange={() => change({ hidden: toggleValue(view.hidden, key) })} /> {label}
            </label>)}
            {view.layout !== 'cards' && <label className="inline-flex max-w-full flex-wrap items-center gap-2">名称宽度
              <input type="range" min="180" max="480" step="20" value={view.width} onChange={e => change({ width: Number(e.target.value) })} />
              {view.width}px
            </label>}
          </div>
        </details>
      </div>
    </div>
  )
}
