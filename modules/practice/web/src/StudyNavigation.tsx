// 桌面侧栏和手机更多共用同一导航投影。隐藏只影响浏览列表，命令、旧书签和搜索仍通过宿主批准的入口进入页面。
import { StudyGuide } from './StudyGuide'
import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { ArrowDown, ArrowUp, ChevronDown, ChevronRight, Eye, EyeOff, Pin, PinOff, Search, Settings2 } from 'lucide-react'
import { api, Dialog, SidebarNav, useShell, type NavItem } from './runtime'
import { errText, newID } from './shared'

/** 按稳定分组号存储，标题和翻译不进入跨端数据。置顶区是入口的另一种展示位置，同一页不会重复出现。 */
export const groups = { pinned: '置顶', workspace: '工作台', knowledge: '知识', training: '训练', specialty: '专项学习', intelligence: '智能', management: '管理' } as const
type Group = keyof typeof groups
const sections = Object.keys(groups) as Group[]
export type Fields = Record<string, { base: string; value: string }>
type Snapshot = { fields: Fields; specialty?: boolean; disabled?: Record<string, boolean> }
type Values = Record<string, string>
const path = '/api/practice/navigation'

/** useStudyNavigation 接收活动状态及实时修订号，返回当前偏好和保存方法。刷新失败保留上次成功值，首访无法读取时仍可按默认分组访问全部页面。 */
export function useStudyNavigation(enabled: boolean, revision: number) {
  const [data, setData] = useState<Snapshot>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [retry, setRetry] = useState(0)
  const serial = useRef(0)
  const writing = useRef(false)

  // 每次读取只允许最新一份回执生效。保存前开始的请求可能在提交后才到达，不能用它将界面退回旧版本。
  useEffect(() => {
    const ticket = ++serial.current
    if (!enabled) { setData(undefined); setError(''); return }
    if (busy) return
    api<Snapshot>(path).then(next => {
      if (ticket === serial.current) { setData(next); setError('') }
    }).catch(() => {
      if (ticket === serial.current) setError('暂时无法读取导航偏好')
    })
    return () => { serial.current++ }
  }, [enabled, revision, retry, busy])

  /** save 接收编辑起点、变化值和稳定操作号，异步返回是否成功。发生竞争时保留草稿，并允许重新读取最新状态。 */
  async function save(original: Fields, values: Values, id: string) {
    if (writing.current || !enabled || !data) return false
    const changes: Fields = {}
    for (const [key, value] of Object.entries(values)) {
      if ((original[key]?.value ?? '') !== value) changes[key] = { base: original[key]?.base ?? '', value }
    }
    if (!Object.keys(changes).length) return true
    serial.current++
    writing.current = true
    setBusy(true)
    setError('')
    try {
      const result = await api<Snapshot>(path, { method: 'POST', body: JSON.stringify({ id, changes }) })
      setData(old => ({ ...old, fields: result.fields }))
      return true
    } catch (e) {
      setError(errText(e, '学习导航未保存'))
      return false
    } finally {
      writing.current = false
      setBusy(false)
    }
  }
  return { data, save, error, busy, refresh: () => setRetry(n => n + 1) }
}

export type Navigation = ReturnType<typeof useStudyNavigation>
export type Entry<T extends string> = NavItem<T> & { group: Exclude<Group, 'pinned'>; aliases?: string }

/** arrange 接收已启用入口、分组号、偏好和是否处于整理模式，返回按用户顺序排列的入口。未登记过顺序的新增项按目录次序追加，不会因缺少旧项而消失。 */
function arrange<T extends string>(items: Entry<T>[], group: Group, values: Values, editing: boolean) {
  const list = items.filter(item => {
    const placement = values['entry.' + item.id]
    if (placement === 'pinned') return group === 'pinned'
    return group === item.group && (editing || placement !== 'hidden')
  })
  const order = values['order.' + group]?.split(',') ?? []
  /** rank 接收入口号，返回已知位置；新入口放到末尾，无异常。 */
  function rank(id: string) {
    const index = order.indexOf(id)
    return index < 0 ? order.length : index
  }
  return list.sort((a, b) => rank(a.id) - rank(b.id))
}

/** valuesOf 接收服务端字段映射，返回独立的编辑副本。版本仍保留在原对象，不会随实时刷新重置草稿，无异常。 */
function valuesOf(fields: Fields): Values {
  return Object.fromEntries(Object.entries(fields).map(([key, field]) => [key, field.value]))
}

/** NavigationEditor 接收可用入口、导航状态和退出回调，返回分组整理表单。保存失败保留原草稿，可按新版本重新开始。 */
function NavigationEditor<T extends string>({ items, navigation, close }: { items: Entry<T>[]; navigation: Navigation; close: () => void }) {
  const [original, setOriginal] = useState(navigation.data?.fields ?? {})
  const [values, setValues] = useState(() => valuesOf(original))
  const [id, setID] = useState(newID)
  const [error, setError] = useState('')
  const disabled = navigation.busy

  /** change 接收新的编辑值，更新草稿，无返回值。只有内容改变才更换操作号，网络回执丢失时可以原号重试。 */
  function change(next: Values) {
    setValues(next)
    setID(newID())
    setError('')
  }

  /** move 接收分组、当前显示清单和两个位置，交换对应入口，无返回值。保留设备上已禁用或移入置顶区的旧入口在原顺序中的槽位。 */
  function move(group: Group, list: Entry<T>[], from: number, to: number) {
    if (!list[from] || !list[to]) return
    const key = 'order.' + group
    const order = Array.from(new Set([...(values[key]?.split(',').filter(Boolean) ?? []), ...list.map(item => item.id)]))
    const a = order.indexOf(list[from].id), b = order.indexOf(list[to].id)
    ;[order[a], order[b]] = [order[b], order[a]]
    change({ ...values, [key]: order.join(',') })
  }

  /** submit 无参数，异步提交整份修改，无返回值。失败时保持弹窗，防止丢失用户编辑。 */
  async function submit() {
    if (await navigation.save(original, values, id)) close()
    else setError('未保存。可重试，或放弃本次调整并载入最新导航。')
  }

  // 今日页与侧栏使用同一套修订协议，但两处的恢复默认必须限定在各自范围内。
  return <div className="space-y-3">
    <p className="text-xs leading-5 text-muted">置顶会将入口移到最上方。隐藏后仍可用搜索、命令面板或书签打开。手机底栏保持不变。</p>
    {sections.map(group => {
      const list = arrange(items, group, values, true)
      if (!list.length) return null
      return <section key={group} aria-label={groups[group]}>
        <h3 className="py-1 text-xs font-semibold text-muted">{groups[group]}</h3>
        {list.map((item, i) => {
          const key = 'entry.' + item.id
          const pinned = values[key] === 'pinned', hidden = values[key] === 'hidden'
          const actions = [
            [pinned ? '取消置顶' : '置顶', pinned ? PinOff : Pin, () => change({ ...values, [key]: pinned ? '' : 'pinned' }), false],
            [hidden ? '显示' : '隐藏', hidden ? EyeOff : Eye, () => change({ ...values, [key]: hidden ? '' : 'hidden' }), false],
            ['上移', ArrowUp, () => move(group, list, i, i - 1), i === 0],
            ['下移', ArrowDown, () => move(group, list, i, i + 1), i === list.length - 1],
          ] as const
          return <div key={item.id} className="flex items-center border-b border-hairline text-sm">
            <span className={hidden ? 'min-w-0 flex-1 text-muted line-through' : 'min-w-0 flex-1'}>{item.label}</span>
            {actions.map(([title, Icon, run, limit]) => <button key={title} aria-label={title + item.label} title={title}
              className="ui-icon-btn h-11 w-10 shrink-0 disabled:opacity-30 sm:h-9 sm:w-9" disabled={disabled || limit} onClick={run}>
              <Icon className="h-4 w-4" />
            </button>)}
          </div>
        })}
      </section>
    })}
    <div className="sticky bottom-0 space-y-2 border-t border-hairline bg-surface py-2">
      {error && <div role="alert" className="text-xs text-tone-error">{navigation.error || error}
        <button className="ui-btn" disabled={disabled} onClick={() => {
          const latest = navigation.data?.fields ?? {}
          setOriginal(latest)
          change(valuesOf(latest))
        }}>放弃调整，载入最新</button></div>}
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn mr-auto" disabled={disabled} onClick={() => change(Object.fromEntries(Object.keys(original).filter(key => !key.startsWith('today.')).map(key => [key, ''])))}>恢复默认</button>
        <button className="ui-btn" disabled={disabled} onClick={close}>取消</button>
        <button className="ui-btn ui-btn-primary" disabled={disabled} onClick={submit}>保存导航</button>
      </div>
    </div>
  </div>
}

/** StudyNavigation 接收已启用入口、当前页、跳转回调、偏好控制器和可选手机快捷项，返回可搜索导航。手机弹层内直接切换编辑界面，避免嵌套弹窗抢夺焦点。 */
export function StudyNavigation<T extends string>({ items, active, select, navigation, shortcuts }: {
  items: Entry<T>[]; active: T; select: (id: T) => void; navigation: Navigation; shortcuts?: readonly string[]
}) {
  const { closeSidebar } = useShell()
  const [query, setQuery] = useState('')
  const search = useRef<HTMLInputElement>(null)
  const results = useRef<HTMLDivElement>(null)
  const [editing, setEditing] = useState(false)
  const [temporary, setTemporary] = useState<Values>({})
  const [failure, setFailure] = useState('')
  const { data, busy } = navigation
  const values = data ? valuesOf(data.fields) : temporary
  const keyword = query.trim().toLowerCase()
  const matches = items.filter(item => [item.label, item.id, groups[item.group], item.aliases].join(' ').toLowerCase().includes(keyword))
  const editor = editing && <NavigationEditor items={items} navigation={navigation} close={() => setEditing(false)} />
  if (shortcuts && editing) return editor

  /** fold 接收字段号和目标状态，异步保存分组展开偏好，无返回值。无法读取基线时只做临时展开，避免离线操作覆盖远端已有选择。 */
  async function fold(key: string, open: boolean) {
    const value = open ? 'open' : 'closed'
    if (!data) { setTemporary({ ...temporary, [key]: value }); return }
    setFailure('')
    if (!await navigation.save(data.fields, { [key]: value }, newID())) setFailure('未保存分组状态，请重新操作。')
  }

  /** moveResult 接收当前导航内的键盘事件 e（KeyboardEvent），在搜索框和结果间移动焦点，无返回值。
   * 中文输入法选词或快捷键组合时不接管方向键。只处理当前面板的可见结果，缺少匹配时保留输入框原生行为。
   */
  function moveResult(e: KeyboardEvent<HTMLDivElement>) {
    if (!keyword || e.defaultPrevented || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 ||
        e.altKey || e.metaKey || e.ctrlKey || e.shiftKey) return
    const buttons = Array.from(results.current?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') ?? [])
    const index = buttons.findIndex(b => b === e.target)
    if (index < 0 && e.target !== search.current) return
    // 先回到搜索框，再交还原生清除和关闭浮层的语义，避免按一次就退出手机的更多面板。
    if (e.key === 'Escape' && index >= 0) {
      e.preventDefault()
      e.stopPropagation()
      search.current?.focus()
      return
    }
    if (!buttons.length || (e.key !== 'ArrowDown' && e.key !== 'ArrowUp')) return
    e.preventDefault()
    e.stopPropagation()
    // 搜索框按上键从最后一项开始。结果按原生按钮处理 Enter，避免一次回车重复导航。
    const next = e.key === 'ArrowDown' ? index + 1 : index < 0 ? buttons.length - 1 : index - 1
    const destination = buttons[next] ?? search.current
    destination?.focus({ preventScroll: true })
    destination?.scrollIntoView({ block: 'nearest' })
  }

  /** renderList 接收当前分组或搜索结果，返回可切页的列表。搜索不会写入隐藏状态或折叠偏好，隐藏项标识只在搜索中出现。 */
  function renderList(list: Entry<T>[]) {
    if (shortcuts) return <div className="grid grid-cols-2 gap-2">{list.map(item =>
      <button className="ui-btn min-h-11" key={item.id} onClick={() => select(item.id)}>{item.label}{values['entry.' + item.id] === 'hidden' && '（隐藏）'}</button>)}</div>
    return <nav aria-label={keyword ? '搜索结果' : '分组入口'}>{list.map(item => {
      const Icon = item.icon
      const current = item.id === active
      return <button key={item.id} aria-current={current ? 'page' : undefined}
        className={'flex min-h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] ' + (current ? 'bg-primary-soft font-semibold text-primary' : 'hover:bg-canvas')}
        onClick={() => { select(item.id); setQuery(''); closeSidebar() }}>
        {Icon && <Icon className="h-4 w-4 shrink-0" strokeWidth={1.8} />}
        <span className="min-w-0 flex-1 truncate">{item.label}</span>
        {values['entry.' + item.id] === 'hidden' && <span className="text-xs text-muted">隐藏</span>}
      </button>
    })}</nav>
  }

  const available = items.filter(item => !shortcuts?.includes(item.id))
  return <div className="space-y-2" onKeyDown={moveResult} data-study-nav={shortcuts ? 'more' : 'sidebar'}>
    <div className="flex items-center gap-1">
      <label className="relative min-w-0 flex-1">
        <Search className="pointer-events-none absolute left-2 top-1/2 h-4 w-4 -translate-y-1/2 text-muted" />
        <input ref={search} type="search" className="ui-input w-full pl-8 text-sm" aria-label="搜索学习入口" aria-keyshortcuts="ArrowDown ArrowUp" placeholder="搜索学习入口" value={query} onChange={e => setQuery(e.target.value)} />
      </label>
      <button className="ui-icon-btn h-9 w-9 shrink-0" title="整理导航" aria-label="整理导航" disabled={!data || busy} onClick={() => setEditing(true)}><Settings2 className="h-4 w-4" /></button>
    </div>
    {!keyword && !['today', 'lab', 'english'].includes(active) && <StudyGuide current={active} />}
    {(failure || navigation.error) && <div role="status" className="text-xs text-muted">{navigation.error || failure}
      <button className="ml-1 text-primary" onClick={() => { setFailure(''); navigation.refresh() }}>重新读取</button></div>}
    {keyword ? <div ref={results}>
      <p role="status" className="px-2 py-1 text-xs text-muted">{matches.length ? matches.length + ' 个入口 · ↑ ↓ 选择，回车打开' : '没有匹配的入口'}</p>
      {matches.length > 0 && renderList(matches)}
    </div> :
      sections.map(group => {
        const list = arrange(available, group, values, false)
        if (!list.length) return null
        const key = 'fold.' + group
        const current = list.some(item => item.id === active)
        const open = values[key] ? values[key] === 'open' : current || group === 'workspace' || group === 'training' || group === 'pinned' || (group === 'specialty' && !!data?.specialty)
        const Icon = open ? ChevronDown : ChevronRight
        return <section key={group} aria-label={groups[group]}>
          <button className="flex min-h-8 w-full items-center gap-1 rounded-md px-1 text-xs font-semibold text-muted hover:text-ink"
            aria-expanded={open} disabled={busy} onClick={() => fold(key, !open)}>
            <Icon className="h-3.5 w-3.5" />{groups[group]}{current && !open && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
          </button>
          {open && renderList(list)}
        </section>
      })}
    {!keyword && !available.some(item => values['entry.' + item.id] !== 'hidden') && <p className="text-xs text-muted">入口已隐藏，可以搜索或整理导航。</p>}
    {/* 宿主通过一个 SidebarNav 注册标题栏页面菜单。按组重复挂载会只保留最后一组，搜索时也不能覆盖其他页面的注册。 */}
    {!shortcuts && <div hidden><SidebarNav items={sections.flatMap(group => arrange(items, group, values, false)).concat(
      items.filter(item => active === item.id && values['entry.' + item.id] === 'hidden')
    )} active={active} onSelect={select} /></div>}
    {!shortcuts && <Dialog title="整理学习导航" open={editing} onClose={() => setEditing(false)}>{editor}</Dialog>}
  </div>
}
