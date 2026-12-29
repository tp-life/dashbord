import { useEffect, useRef } from 'react'
import { shellApi, useShellChrome, useSlotPanels, type ShellApiInit } from '@workbench/shell'
import type { CodelabDiagramPayload } from './contract'

/*
 * The 源码 (codelab) module's view of the shell (module contract v2, docs/plans/shell-convergence.md
 * C4): shell services come from @workbench/shell / @workbench/ui under the names the module's code
 * uses. Highlighting loads with the repo reader (setHighlighter); Mermaid figures come from
 * codelab.diagram.renderers and 生成卡片 from 学习's practice.generate_cards.v1.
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

// ---------------------------------------------------------------- highlighting, diagrams, cards

type Highlighter = { highlightLines: (code: string, lang: string) => any[]; languageOfPath: (path: string) => string }
let hl: Highlighter | null = null

/** Installs highlight.js highlighting (setup loads it with the repo reader). */
export function setHighlighter(h: Highlighter) {
  hl = h
}

export function highlightLines(code: string, lang?: string): any[] {
  if (hl) return hl.highlightLines(code, lang || '')
  return code.split('\n').map((line) => [{ text: line, kind: 'plain' }])
}

export function languageOfPath(path: string): string {
  if (hl) return hl.languageOfPath(path)
  const ext = (path.split('.').pop() || '').toLowerCase()
  if (ext === 'go') return 'go'
  if (ext === 'ts' || ext === 'tsx') return 'typescript'
  if (ext === 'js' || ext === 'jsx') return 'javascript'
  if (ext === 'py') return 'python'
  if (ext === 'rs') return 'rust'
  return 'text'
}

/** A Mermaid diagram through codelab.diagram.renderers (笔记's renderer); its source without one. */
export function MermaidFigure(props: CodelabDiagramPayload) {
  const [panel] = useSlotPanels<CodelabDiagramPayload>('codelab.diagram.renderers', props)
  if (panel) {
    const Render = panel.render
    return <Render payload={props} ctx={undefined as any} />
  }
  return <pre className="ui-card overflow-x-auto p-3 font-mono text-[12px] text-muted">{props.code}</pre>
}

/** 本地制卡请求限定当前入口可提供的来源，旧版回执缺少保存标记时不能认定已保存。 */
type GenerateCards = {
  req: { title: string; text: string; source_kind: 'codelab'; source_id?: string; source_url?: string }
  res: { saved?: boolean }
}

/** 生成卡片 through 学习's practice.generate_cards.v1 (its dialog); onClose runs when it closes. */
export function GenerateCardsModal({ open, onClose, title, text, sourceKind, sourceId, sourceUrl }: {
  open: boolean
  onClose: () => void
  title: string
  text: string
  sourceKind: GenerateCards['req']['source_kind']
  sourceId?: string
  sourceUrl?: string
}) {
  const { notify } = useShellChrome()
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useEffect(() => {
    if (!open) return
    let live = true
    void import('./setup').then(({ getCodelabContext }) => {
      const ctx = getCodelabContext()
      const call = ctx
        ? ctx.capabilities.call<GenerateCards['req'], GenerateCards['res']>('practice.generate_cards.v1', { title, text, source_kind: sourceKind, source_id: sourceId, source_url: sourceUrl })
        : Promise.reject(new Error('no context'))
      call
        .catch(() => notify('学习模块未启用，无法生成卡片', true))
        .finally(() => {
          if (live) closeRef.current()
        })
    })
    return () => {
      live = false
    }
    // Opens once per open; the text is read when it opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  return null
}
