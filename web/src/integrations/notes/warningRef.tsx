import { mergeAttributes, Node } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { useCallback, useEffect, useState } from 'react'
import { AlertOctagon, AlertTriangle, CheckCircle2, Flame, Info, Pencil, Trash2 } from 'lucide-react'
import { Pill } from '@workbench/ui'
import { useLiveEvent } from '@workbench/shell'
import type { UIKitTone as Tone } from '@workbench/ui'
import { LEVEL_META, warningsApi, type Warning, type WarningLevel } from '@workbench-modules/warnings/api'
import { WarningActionModal, WarningEditorModal } from '@workbench-modules/warnings/WarningsUI'

const WARNING_HTML_RE = /^<div\s+data-warning="([A-Za-z0-9_-]{8,64})"\s*><\/div>$/

const LEVEL_TONE: Record<WarningLevel, Tone> = {
  critical: 'error',
  warning: 'warn',
  notice: 'neutral',
}

const LEVEL_BAR: Record<WarningLevel, string> = {
  critical: 'before:bg-tone-error-bright',
  warning: 'before:bg-tone-warn-bright',
  notice: 'before:bg-hairline-strong',
}

export function WarningBlockCard({ warningId, onRemove }: { warningId: string; onRemove?: () => void }) {
  const [warning, setWarning] = useState<Warning | null | 'missing'>(null)
  const [editing, setEditing] = useState(false)
  const [action, setAction] = useState<'relapse' | 'resolve' | null>(null)

  const load = useCallback(() => {
    if (!warningId) return
    warningsApi
      .get(warningId)
      .then(setWarning)
      .catch(() => setWarning('missing'))
  }, [warningId])

  useEffect(() => {
    load()
  }, [load])
  useLiveEvent((m) => {
    if (m.type === 'warnings.changed' || m.type === 'reset') load()
  })

  if (warning === null) {
    return <div className="ui-skeleton my-2 h-14 rounded-xl" />
  }
  if (warning === 'missing') {
    return (
      <div className="my-2 flex items-center justify-between gap-2 rounded-xl border border-dashed border-hairline bg-surface px-4 py-3 text-[13px] text-muted">
        <span>此警示已删除</span>
        {onRemove && (
          <button type="button" onClick={onRemove} className="ui-btn ui-btn-sm">
            <Trash2 className="h-3 w-3" /> 移除块
          </button>
        )}
      </div>
    )
  }

  const lm = LEVEL_META[warning.level]
  const Icon = warning.level === 'critical' ? AlertOctagon : warning.level === 'warning' ? AlertTriangle : Info

  return (
    <>
      <div
        className={`relative my-2 overflow-hidden rounded-xl border border-hairline bg-canvas py-3 pl-5 pr-4 shadow-xs before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${LEVEL_BAR[warning.level]}`}
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex min-w-0 items-start gap-2.5">
            <Icon className={`mt-0.5 h-4 w-4 shrink-0 ${warning.level === 'critical' ? 'text-tone-error' : warning.level === 'warning' ? 'text-tone-warn' : 'text-muted'}`} />
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <Pill tone={LEVEL_TONE[warning.level]}>{lm.label}</Pill>
                {warning.status === 'resolved' ? (
                  <span className="text-[12px] font-medium text-tone-ok">
                    已解除{warning.resolved_at ? ` · ${warning.resolved_at.slice(0, 10)}` : ''}
                  </span>
                ) : warning.status === 'paused' ? (
                  <span className="text-[12px] text-muted">已暂停</span>
                ) : (
                  <span className="text-[12px] text-muted">
                    坚持 {warning.streak_days} 天未犯{warning.relapse_count > 0 ? ` · 再犯 ${warning.relapse_count} 次` : ''}
                  </span>
                )}
              </div>
              <div className="mt-1 text-[14px] font-medium text-ink">{warning.text}</div>
              {warning.status === 'resolved' && warning.reflection && (
                <div className="mt-1 text-[12px] text-muted">反思：{warning.reflection}</div>
              )}
            </div>
          </div>
          {onRemove && (
            <div className="flex shrink-0 items-center gap-1">
              <button type="button" onClick={() => setEditing(true)} aria-label="编辑警示" title="编辑警示" className="ui-icon-btn h-7 w-7">
                <Pencil className="h-3.5 w-3.5" />
              </button>
              {warning.status === 'active' && (
                <>
                  <button
                    type="button"
                    onClick={() => setAction('relapse')}
                    aria-label="我又犯了"
                    title="我又犯了"
                    className="ui-icon-btn h-7 w-7 text-tone-error"
                  >
                    <Flame className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => setAction('resolve')}
                    aria-label="解除警示"
                    title="解除警示"
                    className="ui-icon-btn h-7 w-7 text-tone-ok"
                  >
                    <CheckCircle2 className="h-3.5 w-3.5" />
                  </button>
                </>
              )}
            </div>
          )}
        </div>
      </div>
      {editing && <WarningEditorModal initial={warning} onClose={() => setEditing(false)} onSaved={load} />}
      {action && <WarningActionModal warning={warning} mode={action} onClose={() => setAction(null)} onDone={load} />}
    </>
  )
}

function WarningNodeView({ node, deleteNode }: NodeViewProps) {
  const id = String(node.attrs.warningId || '')
  return (
    <NodeViewWrapper contentEditable={false} data-warning-block={id}>
      <WarningBlockCard warningId={id} onRemove={deleteNode} />
    </NodeViewWrapper>
  )
}

export const WarningBlock = Node.create({
  name: 'warningBlock',
  group: 'block',
  atom: true,
  draggable: true,

  addAttributes() {
    return {
      warningId: {
        default: '',
        parseHTML: (el) => el.getAttribute('data-warning') || '',
        renderHTML: (attrs) => ({ 'data-warning': attrs.warningId || '' }),
      },
    }
  },

  parseHTML() {
    return [{ tag: 'div[data-warning]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['div', mergeAttributes(HTMLAttributes)]
  },

  markdownTokenName: 'html',
  parseMarkdown(token: any, helpers: any) {
    const raw = (token?.text || token?.raw || '').trim()
    const m = WARNING_HTML_RE.exec(raw)
    if (!m) return []
    return helpers.createNode('warningBlock', { warningId: m[1] })
  },
  renderMarkdown(node: any) {
    const id = node?.attrs?.warningId || ''
    return `<div data-warning="${id}"></div>\n\n`
  },

  addNodeView() {
    return ReactNodeViewRenderer(WarningNodeView)
  },
})
