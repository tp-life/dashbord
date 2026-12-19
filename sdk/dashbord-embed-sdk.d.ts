/*
 * Dashbord / Workbench Iframe Hybrid Bridge SDK — TypeScript Declarations (`/sdk/dashbord-embed-sdk.js`).
 *
 * Load `/sdk/dashbord-embed-sdk.js` inside an iframe-mode external connector (`ui.mode: "iframe"`,
 * `ui.iframe_base_path_aware: true`) and call `await window.DashbordEmbed.connect()`.
 */

export type EmbedTheme = 'light' | 'dark'
export type EmbedCleanupFn = () => void

export interface EmbedConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  confirmLabel?: string
  tone?: 'primary' | 'danger'
}

export interface EmbedConfirmResult {
  confirmed: boolean
  extraChecked: boolean
}

export interface EmbedToastOptions {
  message: string
  tone?: 'ok' | 'info' | 'warn' | 'error'
  duration?: number
}

export interface EmbedMediaTrack {
  id: string
  src?: string
  synthPreset?: 'rain' | 'brown' | 'white' | 'waves' | 'focus-tone'
  title: string
  subtitle?: string
  author?: string
  image?: string
  rememberPosition?: boolean
}

export interface EmbedNotifyInput {
  severity?: 'info' | 'ok' | 'warn' | 'error'
  title: string
  detail?: string
  tab?: string
  ref?: string
}

export interface DashbordEmbedConnectOptions {
  /** Automatically sync `document.documentElement.dataset.theme` and `:root` `--color-*` CSS variables (default: true). */
  autoTheme?: boolean
  /** Handshake timeout in ms before falling back to standalone mode (default: 3000). */
  timeoutMs?: number
  /** Target origin passed to `window.parent.postMessage` (default: '*'; authenticated via one-time channelNonce). */
  targetOrigin?: string
  /** Re-run handshake instead of reusing an active singleton connection. */
  forceReconnect?: boolean
}

export interface DashbordEmbedBridge {
  /** True when connected to a Dashbord / Workbench host frame; false when opened standalone in a browser tab. */
  readonly embedded: boolean
  readonly connectorId: string
  readonly connectorName: string
  readonly grantedPermissions: string[]

  getTheme(): EmbedTheme
  getTokens(): Record<string, string>
  onThemeChange(cb: (theme: EmbedTheme) => void): EmbedCleanupFn

  getRoute(): string
  pushRoute(subRoute: string): void
  onRouteChange(cb: (subRoute: string) => void): EmbedCleanupFn

  ui: {
    confirm(opts: EmbedConfirmOptions): Promise<EmbedConfirmResult>
    toast(input: string | EmbedToastOptions): Promise<void>
  }

  media: {
    playMain(track: EmbedMediaTrack, opts?: { startAt?: number }): Promise<void>
    pauseMain(): Promise<void>
    playAmbient(track: EmbedMediaTrack): Promise<void>
    stopAmbient(): Promise<void>
    playSfx(preset?: 'chime' | 'done'): Promise<void>
  }

  notify(input: EmbedNotifyInput | string, detail?: string): Promise<void>

  capabilities: {
    call<Res = unknown, Req = unknown>(
      capabilityId: string,
      input?: Req,
      opts?: { timeoutMs?: number },
    ): Promise<Res>
  }

  /** Alias for `capabilities.call` kept for `@workbench/sdk` compatibility. */
  callCapability<Res = unknown, Req = unknown>(capabilityId: string, input?: Req): Promise<Res>

  destroy(): void
}

export interface DashbordEmbedStatic {
  readonly version: string
  isEmbedded(): boolean
  connect(opts?: DashbordEmbedConnectOptions): Promise<DashbordEmbedBridge>
}

declare global {
  interface Window {
    DashbordEmbed?: DashbordEmbedStatic
    WorkbenchEmbed?: DashbordEmbedStatic
  }
}
