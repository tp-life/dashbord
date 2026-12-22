import { configurePluginHost, type PluginPageLayoutProps, type PluginShellApi } from '@workbench/shell'
import { api, formatTime } from '../api'
import { getShellMediaApi, getShellMediaSnapshot, subscribeShellMedia } from './audio'
import { shellBroker } from './broker'
import { useRegisterCommands, useShell } from './context'
import { LOCATION_EVENT, readHash, setKnownPluginPages, writeHash } from './hash'
import { hostConfirm, hostOpenPluginDrawer, hostToast, type HostToastOptions } from './hostUI'
import { ShellLayout, SidebarNav, type NavItem } from './Layout'
import { openLink, useLiveEvent, type UiLink } from './live'

/** A plugin page inside the panel chrome: the module sidebar carries the page's own sub-views. */
function PluginPageLayout({ nav, meta, children }: PluginPageLayoutProps) {
  return (
    <ShellLayout
      bleed
      hideSidebar={!nav}
      nav={nav ? <SidebarNav items={nav.items as NavItem[]} active={nav.active} onSelect={(id) => nav.onSelect(id)} /> : undefined}
      footer={nav ? meta : undefined}
      topbarExtra={!nav ? meta : undefined}
    >
      {children}
    </ShellLayout>
  )
}

/*
 * The frontend plugin / external connector runtime is the kernel's (@workbench/shell); this wires
 * it to the panel's own services. keyPrefix "dashbord" keeps every local storage key, Web Lock
 * name and window event the panel used before the runtime moved into the kernel.
 */
configurePluginHost({
  keyPrefix: 'dashbord',
  PageLayout: PluginPageLayout,
  api,
  formatTime,
  broker: shellBroker,
  media: { api: getShellMediaApi, snapshot: getShellMediaSnapshot, subscribe: subscribeShellMedia },
  confirm: hostConfirm,
  // Plugin-supplied links are passed through as before (the panel resolves a missing module).
  toast: (input) => hostToast(input as string | HostToastOptions),
  openPluginDrawer: hostOpenPluginDrawer,
  openLink: (l) => openLink(l as UiLink | undefined),
  route: { read: readHash, write: writeHash, event: LOCATION_EVENT, setKnownPluginPages },
  useLiveEvent,
  useRegisterCommands,
  // The panel's ShellApi is a superset; its UiLink only types `module` as required.
  useShell: useShell as unknown as () => PluginShellApi,
})
