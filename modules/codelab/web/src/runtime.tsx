import type { ComponentType } from 'react'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The 源码 (codelab) module's view of the shell (module contract v2, docs/plans/shell-convergence.md
 * C4): shell services come from @workbench/shell / @workbench/ui under the names the module's code
 * uses. Code highlighting, Mermaid figures and practice cards are integrations the distribution
 * supplies with configureCodelabIntegrations.
 */

export {
  Card,
  Dialog,
  EmptyState,
  Field,
  MOD_LABEL,
  MeterBar,
  Notice,
  Page,
  PageHeader,
  PaneSaveBar,
  Pill,
  SettingRow,
  Switch,
  Tag,
  Widget,
} from '@workbench/ui'
export {
  AIStatusCard,
  CodeEditor,
  Markdown,
  emitSettingsChanged,
  moduleSettingsTab,
  useFeatures,
  useLiveEvent,
  useShellChrome as useShell,
} from '@workbench/shell'

export type TokenKind = string
export type TokenKinds = Record<string, any>

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

// ---------------------------------------------------------------- integrations

export interface CodelabIntegrations {
  /** Highlighted HTML lines of a code snippet (highlight.js; loaded with the repo reader). */
  highlightLines?: (code: string, lang?: string) => any[]
  languageOfPath?: (path: string) => string
  /** 生成卡片 (practice). */
  GenerateCardsModal?: ComponentType<any>
  /** Renders a Mermaid diagram (the distribution's diagram renderer; the source is shown when absent). */
  MermaidFigure?: ComponentType<{ code: string; title?: string }>
}

const integ: CodelabIntegrations = {}

export function configureCodelabIntegrations(patch: CodelabIntegrations) {
  Object.assign(integ, patch)
}

export function highlightLines(code: string, lang?: string): any[] {
  if (integ.highlightLines) return integ.highlightLines(code, lang)
  return code.split('\n').map((line) => [{ text: line, kind: 'plain' }])
}

export function languageOfPath(path: string): string {
  if (integ.languageOfPath) return integ.languageOfPath(path)
  const ext = (path.split('.').pop() || '').toLowerCase()
  if (ext === 'go') return 'go'
  if (ext === 'ts' || ext === 'tsx') return 'typescript'
  if (ext === 'js' || ext === 'jsx') return 'javascript'
  if (ext === 'py') return 'python'
  if (ext === 'rs') return 'rust'
  return 'text'
}

export function MermaidFigure(props: { code: string; title?: string }) {
  const C = integ.MermaidFigure
  if (C) return <C {...props} />
  return <pre className="ui-card overflow-x-auto p-3 font-mono text-[12px] text-muted">{props.code}</pre>
}

export function GenerateCardsModal(props: any) {
  const C = integ.GenerateCardsModal
  return C ? <C {...props} /> : null
}
