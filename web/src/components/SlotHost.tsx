import { useState } from 'react'
import { Bookmark, FileText, Loader2, NotebookPen, Puzzle, Sparkles } from 'lucide-react'
import { PluginMount } from '../plugins/PluginMount'
import { usePlugins } from '../plugins/store'
import { useShell } from '../shell/context'
import { useSlotActions, useSlotCards } from '../shell/broker'

function resolveSlotIcon(name?: string) {
  switch ((name || '').toLowerCase()) {
    case 'notebook-pen':
    case 'notes':
      return NotebookPen
    case 'bookmark':
    case 'collect':
      return Bookmark
    case 'sparkles':
    case 'ai':
      return Sparkles
    case 'file-text':
      return FileText
    default:
      return Puzzle
  }
}

/**
 * Level 1 Typed Action Slot Renderer:
 * Renders cross-module & plugin-contributed actions using Dashbord's native `.ui-icon-btn` / `.ui-btn`
 * components (zero arbitrary DOM injection in toolbars) and wakes `onSlot:<slot>` lazy plugins on mount.
 */
export function SlotActionBar<TPayload = Record<string, unknown>>({
  slot,
  payload,
  iconOnly = false,
  className = '',
}: {
  slot: string
  payload?: TPayload
  iconOnly?: boolean
  className?: string
}) {
  const actions = useSlotActions(slot, payload)
  const { notify } = useShell()
  const [busyKey, setBusyKey] = useState<string | null>(null)

  if (actions.length === 0) return null

  return (
    <span className={`inline-flex items-center gap-1 ${className}`}>
      {actions.map((act) => {
        const key = `${act.contributorId}:${act.id}`
        const Icon = resolveSlotIcon(act.icon)
        const busy = busyKey === key
        const run = async () => {
          if (busy) return
          setBusyKey(key)
          try {
            await act.run(payload as TPayload)
          } catch (e: any) {
            notify(`执行扩展动作「${act.label}」失败：${e?.message || String(e)}`, true)
          } finally {
            setBusyKey((cur) => (cur === key ? null : cur))
          }
        }

        if (iconOnly) {
          return (
            <button
              key={key}
              type="button"
              disabled={busy}
              onClick={run}
              title={act.title || `${act.label}（由 ${act.contributorId} 注入）`}
              aria-label={act.label}
              className="ui-icon-btn"
            >
              {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Icon className="h-4 w-4" />}
            </button>
          )
        }

        return (
          <button
            key={key}
            type="button"
            disabled={busy}
            onClick={run}
            title={act.title || `由 ${act.contributorId} 注入到 ${slot}`}
            className="ui-btn ui-btn-sm"
          >
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Icon className="h-3.5 w-3.5" />}
            <span>{act.label}</span>
          </button>
        )
      })}
    </span>
  )
}

/**
 * Level 2 Sandbox Card Slot Renderer:
 * Renders inspector/sidebar cards contributed by plugins inside an isolated ShadowRoot + ErrorBoundary.
 */
export function SlotCardHost<TPayload = Record<string, unknown>>({
  slot,
  payload,
  className = '',
}: {
  slot: string
  payload?: TPayload
  className?: string
}) {
  const cards = useSlotCards(slot, payload)
  const { plugins } = usePlugins()

  if (cards.length === 0) return null

  return (
    <div className={`space-y-3 ${className}`}>
      {cards.map((card) => {
        const p = plugins.find((x) => x.id === card.pluginId)
        if (!p || !p.enabled) return null
        return (
          <section
            key={`${card.contributorId}:${card.id}`}
            className="overflow-hidden rounded-xl border border-hairline bg-canvas p-3 shadow-xs [contain:layout_paint]"
          >
            <div className="mb-2 flex items-center justify-between gap-2">
              <span className="truncate text-[12px] font-semibold text-ink">{card.title}</span>
              <span className="shrink-0 rounded bg-surface-sunken px-1.5 py-px text-[10.5px] text-muted">{p.name}</span>
            </div>
            <PluginMount plugin={p} mount={card.mount} data={payload} label={card.title} />
          </section>
        )
      })}
    </div>
  )
}
