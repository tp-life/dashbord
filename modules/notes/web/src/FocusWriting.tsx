/** 专注写作视图。排版和写作辅助按项同步，工作区布局、当前选区与视口只在本次会话中保存。 */
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type RefObject } from 'react'
import { AlignVerticalJustifyCenter, Focus, Settings2, X } from 'lucide-react'
import { useEscape } from '@workbench/ui'
import { api, useLiveEvent, useShell } from './runtime'
import './focusWriting.css'

const defaults = { width: 760, size: 17, leading: 180, typewriter: 0, paragraph: 0, stats: 0 }
type Options = typeof defaults
type Key = keyof Options
/** 优先聚焦 page（HTMLElement，当前页面）中的编辑区，阅读模式回到退出入口。返回 void，节点未加载时忽略。 */
function focusBody(page: HTMLElement) {
  const target = page.querySelector<HTMLElement>('.ProseMirror, .note-source') ?? page.querySelector<HTMLElement>('[data-exit-writing]')
  target?.focus({ preventScroll: true })
}

const endpoint = '/api/notes/settings/focus'

/**
 * 读取并逐项保存便携偏好。active（boolean）标识当前窗格是否专注。
 * 返回排版值及修改函数。网络失败不影响正文编辑，保留本次调整并提示。
 */
export function useWritingOptions(active: boolean) {
  const { notify } = useShell()
  const [options, setOptions] = useState(defaults)
  const generation = useRef(0)
  const pending = useRef(new Map<Key, number>())
  const writing = useRef(false)
  const refreshPending = useRef(false)
  const failed = useRef(new Map<Key, number>())
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  /** 无参数，返回 void。仅应用最新一次读取，防止保存中产生的旧事件把滑块拨回去。 */
  const reload = useCallback(() => {
    if (!active) return
    if (writing.current || pending.current.size) {
      refreshPending.current = true
      return
    }
    refreshPending.current = false
    const request = ++generation.current
    void api<Partial<Options>>(endpoint).then(
      (values) => {
        if (request !== generation.current) return
        // 未能写入的本地调整仍在本次会话生效，其他设置继续接收同步更新。
        setOptions({ ...defaults, ...values, ...Object.fromEntries(failed.current) })
      },
      () => {
        if (request === generation.current) notify('专注设置暂时无法读取，仍可继续写作', true)
      },
    )
  }, [active, notify])

  const currentReload = useRef(reload)
  useLayoutEffect(() => {
    currentReload.current = reload
    return () => { currentReload.current = () => {} }
  }, [reload])

  /** 无参数，返回 Promise<void>。同键连续拖动只提交末值，逐次等待以避免请求乱序。 */
  const flush = useCallback(async () => {
    if (writing.current) return
    writing.current = true
    try {
      for (const [key, value] of pending.current) {
        pending.current.delete(key)
        try {
          await api(endpoint, { method: 'PUT', keepalive: true, body: JSON.stringify({ key, value }) })
          failed.current.delete(key)
        } catch {
          failed.current.set(key, value)
          notify('专注设置保存失败，本次调整仅在当前页面生效', true)
        }
      }
    } finally {
      writing.current = false
      // 保存期间可能同时收到另一台设备改动的字段，仅补读一次，避免相互覆盖或漏刷新。
      if (refreshPending.current) currentReload.current()
    }
  }, [notify])

  useEffect(() => {
    reload()
    // 页内离开由清理函数提交；整页刷新还需要监听 pagehide，避免滑块最后一次调整被定时器丢弃。
    window.addEventListener('pagehide', flush)
    return () => {
      window.removeEventListener('pagehide', flush)
      generation.current++
      clearTimeout(timer.current)
      void flush()
    }
  }, [reload, flush])
  useLiveEvent((message) => {
    if (message.type === 'notes.changed' || message.type === 'reset') reload()
  })

  /** 将 key（Key，选项名）调整到 value（number，整数值）。无返回值，保存错误由提交队列处理。 */
  function change(key: Key, value: number) {
    generation.current++
    setOptions((prev) => ({ ...prev, [key]: value }))
    pending.current.set(key, value)
    clearTimeout(timer.current)
    timer.current = setTimeout(flush, 250)
  }
  return { options, change }
}

type WritingOptions = ReturnType<typeof useWritingOptions>

/** 把 options（Options，便携偏好）映射到当前页面的样式变量。返回 CSSProperties，不改全局样式，无异常。 */
export function writingStyle(options: Options): CSSProperties {
  return {
    '--writing-width': options.width + 'px',
    '--writing-size': options.size + 'px',
    '--writing-leading': options.leading / 100,
  } as CSSProperties
}

/**
 * 用原有编辑器覆盖工作台，保留撤销栈和所有其他窗格的草稿。
 * available（boolean）为当前页面是否可见且已解锁。返回根节点引用、专注状态及切换函数。
 * 页面被锁定或卸载时立即释放背景，宿主没有主滚动区时跳过位置恢复，不抛异常。
 */
export function useWritingSession(available: boolean) {
  const root = useRef<HTMLDivElement>(null)
  const [enabled, setEnabled] = useState(false)
  const active = available && enabled
  const saved = useRef<{ main: HTMLElement | null; top: number; anchor?: Element; offset: number; target: HTMLElement | null } | null>(null)

  /** 无参数，无返回值。布局变化前记录可见段落及普通模式的滚动位置，空页面使用顶部，无异常。 */
  function enter() {
    const page = root.current
    if (!page) return
    const main = page.closest('main')
    const top = main?.scrollTop ?? 0
    const box = page.getBoundingClientRect()
    const point = document.elementFromPoint(box.left + box.width / 2, window.innerHeight * 0.4)
    const anchor = top > 0 && page.contains(point) ? point?.closest('.note-prose > *') ?? undefined : undefined
    const target = page.querySelector<HTMLElement>('.note-title:focus, .note-source:focus, .ProseMirror:focus')
    saved.current = { main, top, anchor, offset: anchor?.getBoundingClientRect().top ?? 0, target }
    setEnabled(true)
  }

  /** 无参数，无返回值。退出由布局副作用恢复当前窗格的焦点与原位置，无异常。 */
  function exit() {
    setEnabled(false)
  }

  // 使用内核弹层栈，搜索、快捷键帮助及写作菜单优先消费 Esc。
  useEscape(active, exit)
  useLayoutEffect(() => {
    const page = root.current
    const state = saved.current
    if (!active || !page) {
      if (!available) setEnabled(false)
      if (state && page) {
        page.scrollTop = 0
        // 进入后可能从标题移到正文。优先保留此时的编辑焦点，只有点过弹层才需要回退。
        const target = page.querySelector<HTMLElement>('.note-title:focus, .note-source:focus, .ProseMirror:focus')
          ?? (state.target?.isConnected ? state.target : page.querySelector<HTMLElement>('[data-enter-writing]'))
        target?.focus({ preventScroll: true })
        if (state.main) state.main.scrollTop = state.top
      }
      saved.current = null
      return
    }

    // 仅隔离到应用容器为止，保留挂在 body 的格式菜单、对话框和通知。隐藏不卸载，避免触发离页保存。
    const muted: HTMLElement[] = []
    for (let node: HTMLElement = page; node.parentElement?.parentElement && node.parentElement.parentElement !== document.body; node = node.parentElement) {
      for (const sibling of node.parentElement.children) {
        if (sibling === node || !(sibling instanceof HTMLElement) || sibling.inert) continue
        sibling.inert = true
        sibling.setAttribute('data-writing-muted', '')
        muted.push(sibling)
      }
    }
    if (state?.anchor?.isConnected) page.scrollTop = state.anchor.getBoundingClientRect().top - state.offset
    if (!state?.target) {
      focusBody(page)
    }

    /** 无参数，无返回值。软键盘会缩小视觉视口，跟随其边界使退出入口和保存告警可见。 */
    function resize() {
      const viewport = window.visualViewport
      if (!viewport || !page) return
      page.style.setProperty('--writing-height', viewport.height + 'px')
      page.style.setProperty('--writing-top', viewport.offsetTop + 'px')
    }
    resize()
    window.visualViewport?.addEventListener('resize', resize)
    window.visualViewport?.addEventListener('scroll', resize)
    return () => {
      window.visualViewport?.removeEventListener('resize', resize)
      window.visualViewport?.removeEventListener('scroll', resize)
      page.style.removeProperty('--writing-height')
      page.style.removeProperty('--writing-top')
      for (const element of muted) {
        element.inert = false
        element.removeAttribute('data-writing-muted')
      }
    }
  }, [active, available])
  return { root, active, enter, exit }
}

const sliders = [
  ['width', '正文宽度', 480, 1120, 20, 'px'],
  ['size', '字号', 14, 26, 1, 'px'],
  ['leading', '行高', 140, 240, 5, '%'],
] as const
const aids = [['typewriter', '打字机居中', AlignVerticalJustifyCenter], ['paragraph', '段落聚焦', Focus]] as const

/**
 * 展示精简工具栏与排版面板。props 包含 WritingOptions、editing（boolean，块编辑模式）、
 * locked（boolean，受保护笔记）和 root（RefObject，当前窗格）。返回工具按钮，无异常。
 */
export function WritingControls({ options, change, editing, locked, root }: WritingOptions & {
  editing: boolean; locked: boolean; root: RefObject<HTMLDivElement | null>
}) {
  const [open, setOpen] = useState(false)
  const panel = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  /** 无参数，无返回值。键盘关闭时将焦点交还触发按钮，按钮已卸载则忽略。 */
  function close() {
    setOpen(false)
    trigger.current?.focus({ preventScroll: true })
  }
  useEscape(open, close)
  useEffect(() => {
    if (!open) return
    /** 处理 event（PointerEvent，外部按下），无返回值。保留正文点击的原生光标行为，无异常。 */
    function outside(event: PointerEvent) {
      if (!panel.current?.contains(event.target as Node)) setOpen(false)
    }
    document.addEventListener('pointerdown', outside, true)
    return () => document.removeEventListener('pointerdown', outside, true)
  }, [open])

  return (
    <>
      {editing && <div className="writing-reveal items-center gap-1">
        {aids.map(([key, label, Icon]) => (
          <button key={key} type="button" aria-label={label} title={label} aria-pressed={!!options[key]}
            className="ui-icon-btn aria-pressed:bg-primary-soft aria-pressed:text-primary-ink"
            onMouseDown={(event) => event.preventDefault()} onClick={() => change(key, +!options[key])}>
            <Icon className="h-4 w-4" />
          </button>
        ))}
      </div>}
      <div ref={panel}>
        <button type="button" ref={trigger} className="ui-icon-btn" aria-label="专注设置" title="专注设置"
          aria-expanded={open} aria-haspopup="dialog" onClick={() => setOpen(!open)}>
          <Settings2 className="h-4 w-4" />
        </button>
        {open && (
          <div role="dialog" aria-label="专注设置" className="ui-pop absolute right-3 top-full max-h-[min(70dvh,calc(var(--writing-height,100dvh)-6rem))] w-[min(304px,calc(100vw-1.5rem))] space-y-4 overflow-y-auto rounded-xl border border-hairline bg-canvas p-4 text-[13px] text-body shadow-xl">
            <div className="flex items-center justify-between font-medium text-ink">
              专注设置
              <button type="button" className="ui-icon-btn" aria-label="关闭专注设置" onClick={close}><X className="h-4 w-4" /></button>
            </div>
            {sliders.map(([key, label, min, max, step, unit]) => (
              <label key={key} className="block">
                <span className="flex justify-between">{label}<span className="tabular-nums text-muted">{options[key]} {unit}</span></span>
                <input aria-label={label} type="range" min={min} max={max} step={step} value={options[key]} className="mt-2 block w-full accent-primary"
                  onChange={(event) => change(key, event.currentTarget.valueAsNumber)} />
              </label>
            ))}
            <div className="space-y-3 border-t border-hairline pt-3">
              {editing && aids.map(([key, label]) => (
                <label key={key} className="flex items-center justify-between">{label}
                  <input type="checkbox" checked={!!options[key]} className="accent-primary" onChange={(event) => change(key, +event.currentTarget.checked)} />
                </label>
              ))}
              {!locked && <label className="flex items-center justify-between">字数与阅读时间
                <input type="checkbox" checked={!!options.stats} className="accent-primary" onChange={(event) => change('stats', +event.currentTarget.checked)} />
              </label>}
            </div>
            <button type="button" className="ui-btn ui-btn-sm w-full" onClick={() => {
              setOpen(false)
              if (root.current) focusBody(root.current)
            }}>返回正文</button>
          </div>
        )}
      </div>
    </>
  )
}
