/** 项目页面的快捷键和宿主命令只复用公开导航及当前表单。快捷键不构造写请求，不转发模拟按键或点击。 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Keyboard } from 'lucide-react'
import type { ProjectSummary } from './api'
import { Dialog, readHash, type CommandItem } from './runtime'
import { conflictingKeys, shortcutAction, shortcutKey, switchMatches, switchWindow, type Shortcut } from './projectShortcuts'
import { useResourceSuspension } from './useResourceVisibility'
import { ProjectShortcutSettings, useShortcutSettings } from './ProjectShortcutSettings'

const overlays = 'dialog[open],[role="dialog"],[role="alertdialog"],[aria-modal="true"],[role="menu"],[role="listbox"]'
const inputs = 'input,textarea,select,[contenteditable],[role="textbox"],[role="combobox"],[role="searchbox"],[role="spinbutton"],[role="slider"],[role="radiogroup"],[role="tablist"],[role="toolbar"],[role="tree"],[role="grid"],[role="application"],.xterm,.monaco-editor,.cm-editor,[data-project-key-scope]'

/** 无参数，返回宿主或项目是否有可见浮层。保留过渡期间的焦点所有权，隐藏的后台面板不影响当前页，无异常。 */
function panelOpen() {
  return Array.from(document.querySelectorAll(overlays)).some(node => node.getClientRects().length > 0)
}

/** 接收 root（激活项目页）和 step（方向），返回是否找到列表。项目目录和分段看板按完整结果定位，普通列表只移动到可见按钮。 */
function moveItem(root: HTMLElement, step: number): boolean {
  const list = root.querySelector<HTMLElement>('[data-project-results]')
  if (list?.getClientRects().length && list.getAttribute('aria-busy') !== 'true') {
    list.dispatchEvent(new CustomEvent('projects:move-focus', { detail: step }))
    return true
  }
  const board = root.querySelector<HTMLElement>('[data-task-board]')
  if (board?.getClientRects().length) {
    board.dispatchEvent(new CustomEvent('projects:board-focus', { detail: { step } }))
    return true
  }
  const items = Array.from(root.querySelectorAll<HTMLElement>('[data-project-key-item]')).filter(node => node.getClientRects().length)
  const current = items.findIndex(node => node === document.activeElement)
  const index = current < 0 ? (step > 0 ? 0 : items.length - 1) : current + step
  items[index]?.focus()
  return items.length > 0
}

/** 接收 projects（完整未归档目录）、open（导航回调）和 close（关闭回调），返回快速切换面板。输入法确认不触发导航。 */
function ProjectSwitcher({ projects, open, close }: {
  projects: ProjectSummary[] | null
  open: (id: string) => void
  close: () => void
}) {
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState('')
  const matches = useMemo(() => switchMatches(projects ?? [], query), [projects, query])
  // 目录刷新导致已选项目消失时，不把原来的 Enter 意图转交给现在排在首位的项目。
  const index = selected ? matches.findIndex(item => item.id === selected) : 0
  const current = matches[index]
  const { start, end } = switchWindow(matches.length, index)
  // 默认高亮也属于用户看到的选择。首次展示后立即固定标识，避免同步重排把回车转给另一项目。
  useLayoutEffect(() => {
    if (!selected && current) setSelected(current.id)
  }, [selected, current])
  const active = useRef<HTMLButtonElement>(null)
  /** 无参数或返回值。选择或排序改变后让选项保持可见，不抢输入焦点，也不因后台目录更新主动打开项目。 */
  useEffect(() => {
    if (selected) active.current?.scrollIntoView({ block: 'nearest' })
  }, [selected, index])
  return (
    <Dialog title="快速切换项目" onClose={close}>
      <input className="ui-input w-full" autoFocus aria-controls="projects-switch-results"
        aria-activedescendant={current ? 'projects-switch-' + index : undefined} role="combobox" aria-expanded="true"
        aria-label="按项目名称、短名或标签搜索" placeholder="名称、短名或标签"
        value={query} onChange={event => { setQuery(event.target.value); setSelected('') }}
        onKeyDown={event => {
          if (!matches.length || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
              event.altKey || event.metaKey || event.ctrlKey || event.shiftKey) return
          if (event.key === 'Enter' && current && !event.repeat && !document.hidden) {
            event.preventDefault()
            open(current.id)
          } else if (['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown'].includes(event.key)) {
            event.preventDefault()
            const distance = event.key.startsWith('Page') ? 60 : 1
            const next = index < 0 ? 0 : index + (event.key.endsWith('Down') ? distance : -distance)
            setSelected(matches[Math.max(0, Math.min(matches.length - 1, next))].id)
          }
        }} />
      <p role="status" className="my-2 text-[12px] text-muted">{!projects ? '正在读取项目目录…' : !matches.length ? '没有匹配的未归档项目' : !current ? '原项目已移除，请重新选择' :
        `${index + 1} / ${matches.length} · ${current.name} · ↑ ↓ 选择，Enter 打开`}</p>
      <div className="max-h-[45vh] overflow-auto">
        {start > 0 && <button type="button" className="ui-btn min-h-11 w-full"
          onClick={() => setSelected(matches[start - 1].id)}>上一页项目</button>}
        <div id="projects-switch-results" role="listbox" aria-label="在用项目">
          {matches.slice(start, end).map((item, row) => (
            <button type="button" key={item.id} ref={item === current ? active : undefined} aria-current={item === current}
              role="option" aria-selected={item === current} id={'projects-switch-' + (start + row)}
              aria-setsize={matches.length} aria-posinset={start + row + 1}
              className={'flex min-h-11 w-full items-center justify-between gap-2 rounded px-3 py-2 text-left text-sm hover:bg-surface ' + (item === current ? 'bg-surface text-primary' : '')}
              onClick={() => open(item.id)}>
              <span className="truncate">{item.name}</span><span className="truncate text-xs text-muted">{item.slug || item.id}</span>
            </button>
          ))}
        </div>
        {end < matches.length && <button type="button" className="ui-btn min-h-11 w-full"
          onClick={() => setSelected(matches[end].id)}>下一页项目</button>}
      </div>
    </Dialog>
  )
}

/** 项目正文独占单键作用域。scope 在离开模块、缺少访问权或进入其他模块提供的页面时为空。 */
type Navigation = {
  scope: string
  hidden: ReadonlySet<string>
  current?: string
  projects: ProjectSummary[] | null
  open: (id: string, ref?: string) => void
  allTasks: () => void
}

/** 接收工作区标识、当前项目、目录及导航方法，返回正文引用、命令和面板。配置不可用仍能通过宿主或页脚重新打开帮助。 */
export function useProjectShortcuts({ scope, hidden, current, projects, open, allTasks }: Navigation) {
  const root = useRef<HTMLDivElement>(null)
  const pendingCommand = useRef<(() => void) | undefined>(undefined)
  const [panel, setPanel] = useState<'help' | 'switch'>()
  const settings = useShortcutSettings(scope)
  const cancelFocus = useRef<(() => void) | undefined>(undefined)
  // 失联、休眠和历史恢复不能补执行之前的命令。已打开的设置表单允许保留，保存仍按原版本核对。
  useResourceSuspension(() => {
    cancelFocus.current?.()
    pendingCommand.current?.()
    setPanel(previous => previous === 'switch' ? undefined : previous)
  })
  /** 工作区改变时连同临时搜索和待聚焦请求一起销毁，禁止上次授权的动作落到新用户页面。 */
  useEffect(() => {
    setPanel(undefined)
    return () => { cancelFocus.current?.(); pendingCommand.current?.() }
  }, [scope])

  /** 无参数，无返回值。优先沿用当前任务框和已选里程碑，其他页面只导航到任务表单，等待异步页面挂载。 */
  const newTask = useCallback(() => {
    const container = root.current
    if (!container) return
    cancelFocus.current?.()
    const existing = container.querySelector<HTMLInputElement>('[data-project-quick]')
    if (existing && !existing.disabled && existing.dataset.projectQuick === (current ?? 'all') && existing.getClientRects().length) {
      existing.focus()
      return
    }
    // 限定目标身份并在用户继续操作时立刻放弃。超时后保留已打开页面，不在迟到的请求结束时夺取焦点。
    const observer = new MutationObserver(() => {
      const field = container.querySelector<HTMLInputElement>('[data-project-quick]')
      if (!field || field.dataset.projectQuick !== (current ?? 'all') || !field.getClientRects().length || field.disabled) return
      stop()
      if (!document.hidden && !panelOpen() && container.isConnected) field.focus()
    })
    const timer = window.setTimeout(stop, 5000)
    /** 无参数、无返回值。关闭所有临时监听和定时器，多次取消安全。 */
    function stop() {
      observer.disconnect()
      clearTimeout(timer)
      window.removeEventListener('pointerdown', stop, true)
      window.removeEventListener('keydown', stop, true)
      window.removeEventListener('hashchange', onRoute)
      cancelFocus.current = undefined
    }
    /** 无参数和返回值。只跟随本次指定的项目或全部任务，浏览器前进后退时不跨页追踪。 */
    function onRoute() {
      const route = readHash()
      if (route.module !== 'projects' || route.tab !== (current ?? 'tasks')) stop()
    }
    cancelFocus.current = stop
    // 窄屏抽屉可能先挂载禁用输入框，随后只改变属性。监听可用性变化，不轮询整个看板。
    observer.observe(container, { childList: true, subtree: true, attributes: true, attributeFilter: ['disabled', 'hidden', 'data-project-quick'] })
    window.addEventListener('pointerdown', stop, true)
    window.addEventListener('keydown', stop, true)
    window.addEventListener('hashchange', onRoute)
    if (current) open(current, 'tab:plan')
    else allTasks()
  }, [current, open, allTasks])

  /** 接收 action（固定动作），返回是否由项目消费。只允许明确列出的页签，不能把偏好正文当作命令或任意引用。 */
  const invoke = useCallback((action: Shortcut): boolean => {
    const container = root.current
    if (!scope || !container || document.hidden || !container.getClientRects().length) return false
    switch (action) {
      case 'help': case 'switch': setPanel(action); return true
      case 'search': {
        const input = container.querySelector<HTMLInputElement>('[data-project-search] input')
        if (input?.getClientRects().length && !input.disabled) input.focus()
        else setPanel('switch')
        return true
      }
      case 'task': newTask(); return true
      case 'changes': case 'branches': case 'scripts':
        if (!current || hidden.has(action)) return false
        open(current, 'tab:' + action)
        return true
      case 'next': case 'previous': return moveItem(container, action === 'next' ? 1 : -1)
      default: return false
    }
  }, [scope, current, open, newTask, hidden])

  /** 只在当前作用域有效且已取得偏好时监听冒泡事件。控件先处理自己的事件，失焦、修改键及组合输入均不截获。 */
  useEffect(() => {
    const items = settings.set?.items
    if (!scope || !items || panel) return
    /** 接收 event（键盘事件），无返回值。仅成功分派时阻止默认行为，其他区域和未绑定键沿用原行为。 */
    const onKey = (event: KeyboardEvent) => {
      const key = shortcutKey(event)
      const target = event.target
      // 影子树里的输入框在窗口监听器看来只是宿主元素。沿事件原始路径检查控件，避免输入时触发导航。
      if (!key || !(target instanceof Element) || !root.current?.getClientRects().length || document.hidden ||
          (target !== document.body && !root.current.contains(target)) ||
          event.composedPath().some(node => node instanceof Element && node.matches(inputs + ',' + overlays)) || panelOpen()) return
      const action = shortcutAction(items, key)
      if (action && invoke(action)) event.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [scope, settings.set, panel, invoke])

  // 宿主命令面板关闭时会恢复原来的焦点。等它释放焦点后再执行命令，避免搜索框刚获焦就失焦。
  /** 当前项目、工作区或命令处理器发生变化时取消旧命令，防止在新页面上执行。 */
  useEffect(() => () => pendingCommand.current?.(), [invoke])
  /** 接收 action（项目动作），无返回值。最多等半秒，期间有用户操作、路由切换或其他弹窗时放弃此次命令。 */
  const fromPalette = useCallback((action: Shortcut) => {
    pendingCommand.current?.()
    if (document.hidden) return
    const deadline = performance.now() + 500
    let frame = requestAnimationFrame(ready)
    /** 无参数和返回值。释放帧回调和捕获监听，重复清理安全。 */
    function cancel() {
      cancelAnimationFrame(frame)
      window.removeEventListener('pointerdown', cancel, true)
      window.removeEventListener('keydown', cancel, true)
      window.removeEventListener('hashchange', cancel)
      pendingCommand.current = undefined
    }
    /** 无参数和返回值。只等待宿主退出动画，另有弹窗时不穿透到页面。 */
    function ready() {
      if (document.hidden || performance.now() > deadline) return cancel()
      if (panelOpen()) {
        frame = requestAnimationFrame(ready)
        return
      }
      cancel()
      invoke(action)
    }
    pendingCommand.current = cancel
    window.addEventListener('pointerdown', cancel, true)
    window.addEventListener('keydown', cancel, true)
    window.addEventListener('hashchange', cancel)
  }, [invoke])

  /** 名称使用本地白名单。停用单键不隐藏宿主命令，用户始终有重新启用的入口。 */
  const commands = useMemo<CommandItem[]>(() => {
    if (!scope) return []
    const actions: [Shortcut, string][] = [['help', '项目快捷键设置'], ['switch', '快速切换项目'], ['search', '项目页内搜索'], ['task', '快速新建任务']]
    if (current) actions.push(['changes', '查看当前项目改动'], ['branches', '查看当前项目分支'], ['scripts', '选择当前项目运行配置'])
    return actions.filter(([action]) => !hidden.has(action)).map(([action, title]) => ({
      id: 'projects.shortcut.' + action, category: '项目', title, icon: Keyboard, module: 'projects',
      run: () => fromPalette(action),
    }))
  }, [scope, current, fromPalette, hidden])

  /** 无参数或返回值，关闭最上层项目面板，不影响宿主设置或导航。 */
  function close() { setPanel(undefined) }
  const help = scope ? () => setPanel('help') : undefined
  const conflict = settings.set && conflictingKeys(settings.set.items).size > 0
  return { root, commands, help, overlay: scope && <>
    {(conflict || settings.failed || settings.set?.pending) && <div role="status" className="mb-3 text-[13px] text-tone-warn">
      {conflict ? '重复的快捷键已暂停。' : settings.failed ? '快捷键暂时不可用。' : '快捷键同步待登记。'}
      <button className="ui-btn ui-btn-sm" onClick={help}>快捷键设置</button>
    </div>}
    {panel === 'help' && <ProjectShortcutSettings key={scope} {...settings} close={close} />}
    {panel === 'switch' && <ProjectSwitcher key={scope} projects={projects} close={close} open={id => { close(); open(id) }} />}
  </> }
}
