import type { ReactNode } from 'react'
import type { ConfirmState } from '../components/ConfirmModal'
import type { MountFn } from '@workbench/shell'
import type { PluginInfo } from '@workbench/shell'
import type { NotifyOptions } from './context'
import type { UiLink } from './live'

/*
 * Top-level Host UI Delegation (`ctx.ui`):
 * Allows both builtin modules (`useShell().ui`) and isolated ShadowRoot / ESM plugins (`ctx.ui`)
 * to summon root-level confirm dialogs, right-side slide-over drawers (escaping overflow:hidden
 * and local stacking contexts), and unified corner toasts.
 */

export interface HostConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  extraCheck?: {
    label: string
    hint?: string
    riskHint?: string
    defaultChecked?: boolean
    danger?: boolean
  }
  confirmLabel?: string
  tone?: 'primary' | 'danger'
  scene?: string
}

export interface HostConfirmResult {
  confirmed: boolean
  extraChecked: boolean
}

export interface HostToastOptions {
  message: string
  tone?: 'ok' | 'info' | 'warn' | 'error'
  link?: UiLink
  actionLabel?: string
  duration?: number
}

export interface HostDrawerState {
  id: string
  title: string
  subtitle?: string
  width: number
  render?: (props: { close: () => void }) => ReactNode
  pluginMount?: {
    plugin: PluginInfo
    mount: MountFn<{ close: () => void }>
  }
  onClose?: () => void
}

export interface HostUIApi {
  confirm: (opts: HostConfirmOptions) => Promise<HostConfirmResult>
  openDrawer: (opts: {
    title: string
    subtitle?: string
    width?: number
    onClose?: () => void
    render: (props: { close: () => void }) => ReactNode
  }) => () => void
  toast: (opts: string | HostToastOptions) => void
}

interface ShellUIDelegate {
  setConfirm: (state: ConfirmState | null) => void
  setDrawer: (updater: HostDrawerState | null | ((prev: HostDrawerState | null) => HostDrawerState | null)) => void
  notify: (msg: string, opts?: boolean | NotifyOptions) => void
}

let activeDelegate: ShellUIDelegate | null = null
let drawerSeq = 1

export function registerShellUIDelegate(delegate: ShellUIDelegate | null) {
  activeDelegate = delegate
}

function clampDrawerWidth(width?: number): number {
  if (typeof width !== 'number' || !Number.isFinite(width)) return 440
  return Math.min(720, Math.max(320, Math.round(width)))
}

export function hostConfirm(opts: HostConfirmOptions): Promise<HostConfirmResult> {
  if (!activeDelegate) {
    return Promise.resolve({ confirmed: false, extraChecked: false })
  }
  const delegate = activeDelegate
  return new Promise<HostConfirmResult>((resolve) => {
    let settled = false
    const finish = (res: HostConfirmResult) => {
      if (settled) return
      settled = true
      resolve(res)
    }
    const extra = opts.extraCheck
    delegate.setConfirm({
      title: opts.title,
      description: opts.description,
      impactItems: opts.impacts,
      impactTitle: opts.impactTitle,
      confirmLabel: opts.confirmLabel,
      danger: opts.tone !== 'primary',
      scene: opts.scene,
      options: extra
        ? [
            {
              id: 'extra',
              label: extra.label,
              hint: extra.hint || extra.riskHint,
              defaultChecked: extra.defaultChecked,
              danger: extra.danger ?? opts.tone !== 'primary',
            },
          ]
        : undefined,
      onConfirm: (checked) => {
        finish({ confirmed: true, extraChecked: Boolean(checked.extra) })
      },
      onCancel: () => {
        finish({ confirmed: false, extraChecked: false })
      },
    })
  })
}

export function hostOpenReactDrawer(opts: {
  title: string
  subtitle?: string
  width?: number
  onClose?: () => void
  render: (props: { close: () => void }) => ReactNode
}): () => void {
  if (!activeDelegate) return () => {}
  const delegate = activeDelegate
  const id = `drawer-${drawerSeq++}`
  let closed = false
  const close = () => {
    if (closed) return
    closed = true
    delegate.setDrawer((prev) => (prev && prev.id === id ? null : prev))
    opts.onClose?.()
  }
  delegate.setDrawer({
    id,
    title: opts.title,
    subtitle: opts.subtitle,
    width: clampDrawerWidth(opts.width),
    render: opts.render,
    onClose: () => {
      if (closed) return
      closed = true
      opts.onClose?.()
    },
  })
  return close
}

export function hostOpenPluginDrawer(
  plugin: PluginInfo,
  opts: {
    title: string
    subtitle?: string
    width?: number
    onClose?: () => void
    mount: MountFn<{ close: () => void }>
  },
): () => void {
  if (!activeDelegate) return () => {}
  const delegate = activeDelegate
  const id = `plugin-drawer-${plugin.id}-${drawerSeq++}`
  let closed = false
  const close = () => {
    if (closed) return
    closed = true
    delegate.setDrawer((prev) => (prev && prev.id === id ? null : prev))
    opts.onClose?.()
  }
  delegate.setDrawer({
    id,
    title: opts.title,
    subtitle: opts.subtitle || plugin.name,
    width: clampDrawerWidth(opts.width),
    pluginMount: { plugin, mount: opts.mount },
    onClose: () => {
      if (closed) return
      closed = true
      opts.onClose?.()
    },
  })
  return close
}

export function hostToast(input: string | HostToastOptions) {
  if (!activeDelegate) return
  if (typeof input === 'string') {
    activeDelegate.notify(input)
    return
  }
  activeDelegate.notify(input.message, {
    isError: input.tone === 'error',
    link: input.link,
    actionLabel: input.actionLabel,
    duration: input.duration,
  })
}
