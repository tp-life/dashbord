/** 列表、卡片和分组共享项目行及焦点恢复逻辑。位置只关联当前模块会话，不进入持久化偏好。 */
import { useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { CheckSquare, ChevronDown, ChevronRight, GitBranch, Pin, Square } from 'lucide-react'
import { Pill, Tag } from './runtime'
import { relTime, type ProjectSummary } from './api'
import type { ProjectRunStats } from './contract'
import { ProjectAvatar, projectTone, TONE_STRIPE } from './visual'
import { ProjectWindow } from './ProjectWindow'
import { projectWindows, type WindowEntry, changes, groupOf, lastActivity, returnTarget, toggleValue, stageLabel, releaseOf, releaseStates, type Releases,
  type Directory, type ListSection, type ListSession, type ListView, type ProjectActivity } from './projectList'

import { positionTop, restorePosition } from './restorePosition'

/** 接收 p（项目）、view（显示配置）、task（可选进行中任务）、releases（发布索引）、group（组标签）、stats（可选实例汇总）、
 * selecting、checked（选择状态）及 activate（触发回调），返回单个项目按钮。未知数据明确标记，不推算为正常。
 */
function ProjectRow({ p, view, task, releases, group, stats, selecting, checked, activate }: {
  p: ProjectSummary
  view: ListView
  task?: ProjectActivity
  releases: Releases
  group?: string
  stats?: ProjectRunStats
  selecting: boolean
  checked: boolean
  activate: (node: HTMLButtonElement) => void
}) {
  const compact = view.layout === 'compact'
  const card = view.layout === 'cards'
  const git = p.local_dir ? p.git : undefined
  const dirty = changes(p)
  const states = releaseOf(p, releases)
  // 多版本同时命中时优先展示用户正在筛选的证据，其他状态仍可在提示中核对。
  const labels = Object.entries(releaseStates).filter(([key]) => states.some(value => value === key))
    .sort(([a], [b]) => Number(b === view.release) - Number(a === view.release)).map(([, label]) => label)
  const activity = lastActivity(p, task)
  const remote = p.github_repo || p.repo_remote
  const source = p.local_dir || remote || '未绑定'
  const tone = !p.local_dir && !remote ? (stats?.bad ? 'error' : 'neutral') : projectTone(p, stats)
  const sourceLabel = git?.branch || (p.local_dir ? !git ? '待检测' : git.is_repo ? '未检出分支' : '本机路径' : remote ? '仅远端' : '未绑定')
  const style = card ? 'ui-card flex-col items-stretch gap-3 p-4' :
    'flex-wrap items-center gap-x-4 gap-y-1.5 border-b border-hairline-soft px-3.5 last:border-b-0 ' + (compact ? 'py-1.5' : 'py-3')
  return (
    <button type="button" data-project-row={p.id} aria-pressed={selecting ? checked : undefined}
      onClick={event => activate(event.currentTarget)}
      className={'relative flex w-full min-w-0 text-left hover:bg-surface focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary before:absolute before:inset-y-1.5 before:left-0 before:w-[3px] before:rounded-r-full ' +
        TONE_STRIPE[tone] + ' ' + style + (checked ? ' bg-primary-soft/20' : '')}>
      <span className="flex min-w-0 max-w-full items-center gap-2" style={card ? undefined : { flex: '1 1 ' + view.width + 'px' }}>
        {selecting && (checked ? <CheckSquare className="h-4 w-4 shrink-0 text-primary" /> : <Square className="h-4 w-4 shrink-0 text-muted" />)}
        <ProjectAvatar project={p} size={compact ? 24 : card ? 38 : 34} dim={p.archived} />
        <span className="min-w-0 flex-1">
          <span className="flex min-w-0 flex-wrap items-center gap-1.5">
            {p.pinned && <Pin className="h-3.5 w-3.5 shrink-0 text-tone-warn" aria-label="已置顶" />}
            <span className="min-w-0 max-w-full truncate text-[14px] font-medium text-ink" title={p.name}>{p.name}</span>
            {p.archived && <Tag>已归档</Tag>}
            {!view.hidden.includes('stage') && <Tag>{stageLabel(p.stage)}</Tag>}
            {p.kind === 'deploy' && <Tag>{p.service_type || '部署'}</Tag>}
          </span>
          {!view.hidden.includes('source') && !compact && <span className="block truncate text-xs text-muted" title={source}>{source}</span>}
        </span>
      </span>
      {card && p.description && <span className="line-clamp-2 break-words text-[13px] text-muted">{p.description}</span>}
      <span className={'min-w-0 max-w-full text-xs text-muted ' + (card ? 'grow' : 'flex-1 basis-40')}>
        {!view.hidden.includes('task') && task && <span className="block truncate text-body" title={task.title}>进行中 · {task.title}</span>}
        {git?.error ? <span className="block truncate text-tone-error" title={git.error}>{git.error}</span> :
          !view.hidden.includes('source') && (
            <span className="flex min-w-0 items-center gap-1">
              {!!git?.branch && <GitBranch className="h-3 w-3 shrink-0" />}
              <span className="truncate" title={source}>{compact && !git?.branch && source !== '未绑定' ? source : sourceLabel}</span>
            </span>
          )}
        {!compact && git?.head_msg && <span className="block truncate" title={git.head_msg}>{git.head_msg}</span>}
        <span className="flex flex-wrap items-center gap-1">
          {group && view.layout !== 'groups' && !view.hidden.includes('group') && <span className="max-w-full truncate">{group}</span>}
          {!view.hidden.includes('tags') && p.tags?.map(tag => <Tag key={tag}>{tag}</Tag>)}
        </span>
      </span>
      <span className="flex max-w-full flex-wrap items-center gap-1.5 text-xs text-muted">
        {!!git?.conflicted && <Pill tone="error" dot>{git.conflicted} 冲突</Pill>}
        {dirty > 0 && <Pill tone="warn" dot>{dirty} 改动</Pill>}
        {!!git?.ahead && <Pill tone="warn">↑{git.ahead}</Pill>}
        {!!git?.behind && <Pill tone="info">↓{git.behind}</Pill>}
        {git?.is_repo && !git.error && !dirty && !git.ahead && !git.behind && <Pill tone="ok" dot>干净</Pill>}
        {!view.hidden.includes('release') && (states[0] !== 'none' || view.release === 'none') && (
          <span className={states.includes('pending') ? 'text-tone-warn' : undefined}
            title={'本机记录，可能来自不同版本 · ' + labels.join('、')}>
            {labels[0]}{labels.length > 1 ? ' +' + (labels.length - 1) : ''}
          </span>
        )}
        {!view.hidden.includes('instances') && (stats
          ? stats.total > 0 ? <Pill tone={stats.bad ? 'error' : stats.running === stats.total ? 'ok' : 'neutral'} dot>
              {stats.running}/{stats.total} 运行{stats.bad ? ' · ' + stats.bad + ' 异常' : ''}{stats.unknown ? ' · ' + stats.unknown + ' 未知' : ''}
            </Pill> : p.kind === 'deploy' && <span>无实例</span>
          : p.kind === 'deploy' && <span>实例未确认</span>)}
        {!view.hidden.includes('activity') && activity > 0 && <time title={'最近活动 · ' + new Date(activity).toLocaleString()}
          dateTime={new Date(activity).toISOString()}>{relTime(new Date(activity).toISOString())}</time>}
      </span>
    </button>
  )
}

/** 接收可见分区、行、会话、视图、分组、任务、实例、选择集和交互回调。返回结果区，定位失效时聚焦邻项或空状态。
 * pending 表示等待组或排序摘要，不能提前把焦点移给错误的项目。用户主动交互会放弃未完成的自动定位。
 */
export function ProjectListRows({ sections, shown, session, view, groups, stats, tasks, releases, pending, selecting, picked, change, toggle, open }: {
  sections: ListSection[]
  shown: ProjectSummary[]
  session: ListSession
  view: ListView
  groups: Directory
  stats: ReadonlyMap<string, ProjectRunStats>
  tasks: ReadonlyMap<string, ProjectActivity>
  releases: Releases
  pending: boolean
  selecting: boolean
  picked: ReadonlySet<string>
  change: (patch: Partial<ListView>) => void
  toggle: (id: string) => void
  open: (id: string) => void
}) {
  const root = useRef<HTMLDivElement>(null)
  const [seek, setSeek] = useState<string>()
  const windows = useMemo(() => projectWindows(sections, view.layout), [sections, view.layout])
  // 定位按完整展开结果查找，目标片段先挂载再在布局阶段聚焦。折叠与过滤都不能通过方向键绕过。
  const target = seek || (!pending && session.anchor ? returnTarget(shown, session.anchor) : undefined)
  /** 项目单键与方向键共用按项目身份定位的机制。只接收模块内部的方向信号，不模拟键盘事件或点击。 */
  useLayoutEffect(() => {
    const node = root.current
    if (!node) return
    /** 接收 event（自定义方向事件），无返回值。首次移动从首末项开始，不越过筛选或折叠分组。 */
    function seekItem(event: Event) {
      const step = (event as CustomEvent<number>).detail
      if (pending || (step !== 1 && step !== -1)) return
      const id = document.activeElement instanceof HTMLButtonElement ? document.activeElement.dataset.projectRow : undefined
      const current = shown.findIndex(p => p.id === id)
      const index = current < 0 ? (step === 1 ? 0 : shown.length - 1) : current + step
      if (shown[index]) setSeek(shown[index].id)
    }
    node.addEventListener('projects:move-focus', seekItem)
    return () => node.removeEventListener('projects:move-focus', seekItem)
  }, [shown, pending])
  /** 接收 event（键盘事件），无返回值。跨越尚未挂载的片段时按身份导航，避免把当前 DOM 末项当作全表末项。 */
  function moveFocus(event: KeyboardEvent<HTMLDivElement>) {
    if (pending || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
      !(event.target instanceof HTMLButtonElement) || !event.target.dataset.projectRow ||
      event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return
    const id = event.target.dataset.projectRow
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
    const current = shown.findIndex(p => p.id === id)
    const index = event.key === 'Home' ? 0 : event.key === 'End' ? shown.length - 1 : current + (event.key === 'ArrowDown' ? 1 : -1)
    event.preventDefault()
    if (shown[index]) setSeek(shown[index].id)
  }
  useLayoutEffect(() => {
    if (!pending || !session.anchor) return
    /** 无参数、无返回值。等待摘要时用户已经滚动、点击或按键，则取消迟到的自动滚动。 */
    function cancel() {
      session.anchor = undefined
    }
    const events = ['pointerdown', 'keydown', 'wheel', 'touchstart']
    for (const name of events) window.addEventListener(name, cancel, { passive: true })
    return () => {
      for (const name of events) window.removeEventListener(name, cancel)
    }
  }, [pending, session])
  useLayoutEffect(() => {
    const anchor = session.anchor
    if (!root.current || (!seek && (!anchor || pending))) return
    session.anchor = undefined
    const node = Array.from(root.current.querySelectorAll<HTMLButtonElement>('button[data-project-row]')).find(button => button.dataset.projectRow === target)
    if (seek) {
      setSeek(undefined)
      if (node) node.focus()
      else root.current.focus()
    } else if (node && anchor) restorePosition(node, anchor.top)
    else root.current.focus()
  }, [pending, session, shown, seek, target])

  /** 接收 p（触发项目）和 node（原生行按钮），无返回值。只保存相邻身份与纵坐标，离开时不保存完整列表。 */
  function activate(p: ProjectSummary, node: HTMLButtonElement) {
    if (selecting) return toggle(p.id)
    const index = shown.indexOf(p)
    session.anchor = { id: p.id, index, before: shown[index - 1]?.id, after: shown[index + 1]?.id, top: positionTop(node) }
    open(p.id)
  }

  /** 接收 entry（当前可见的项目或组标题），返回按钮。只在片段可见或被导航命中时创建行组件。 */
  function render(entry: WindowEntry) {
    const { section, project: p } = entry
    if (!p) return (
      <button key={'group:' + section.id} type="button" className="flex w-full items-center gap-2 bg-surface px-4 py-2.5 text-left text-[13px] font-medium"
        aria-expanded={!section.closed} onClick={() => change({ collapsed: toggleValue(view.collapsed, section.id) })}>
        {section.closed ? <ChevronRight className="h-4 w-4" /> : <ChevronDown className="h-4 w-4" />}
        <span className="truncate">{section.title}</span><span className="text-muted">{section.rows.length}</span>
      </button>
    )
    const key = groupOf(p, groups)
    return <ProjectRow key={'project:' + p.id} p={p} view={view} stats={stats.get(p.id)} task={tasks.get(p.id)} releases={releases}
      group={key ? groups.labels.get(key) : undefined} selecting={selecting} checked={picked.has(p.id)}
      activate={node => activate(p, node)} />
  }

  return (
    <div ref={root} data-project-results aria-busy={pending} tabIndex={-1} aria-label="项目结果" role="region" onKeyDown={moveFocus} className="space-y-3">
      {!sections.length && <p role="status" className="ui-card p-6 text-center text-[13px] text-muted">
        {pending ? '正在核对列表…' : groups.error && view.group !== '*' ? '暂时无法核对分组，请重试或清除筛选。' : '没有符合条件的项目'}
      </p>}
      {!!windows.length && <div className={view.layout === 'cards' ? 'space-y-3' : 'ui-card overflow-hidden'}>
        {windows.map((entries, index) => (
          <ProjectWindow key={view.layout + ':' + index} entries={entries} layout={view.layout} first={index === 0}
            force={windows.length < 4 || !!target && entries.some(item => item.project?.id === target)} render={render} />
        ))}
      </div>}
    </div>
  )
}
