// Types shared with the host shell (copied from the flagship web/src/types.ts and shell).

export interface CommandItem {
  id: string
  category?: string
  title: string
  sub?: string
  keywords?: string[]
  icon?: any
  module?: string
  run: () => void
}

export interface EnvVar {
  key: string
  value: string
}

export type NavItem<T extends string = string> = { id: T; label: string; icon?: any; badge?: any; section?: string; [key: string]: any }

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'
