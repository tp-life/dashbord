/*
 * Root-level host UI (toasts, confirm dialog, drawer) is the kernel's (@workbench/shell
 * HostUIProvider, kernel v0.4 C3; scene warnings come from shell/hostConfig.ts). Forwarder until C8.
 */
export {
  hostConfirm,
  hostOpenPluginDrawer,
  hostOpenReactDrawer,
  hostToast,
  type HostConfirmOptions,
  type HostConfirmResult,
  type HostDrawerState,
  type HostToastOptions,
  type ShellHostUIApi as HostUIApi,
} from '@workbench/shell'
