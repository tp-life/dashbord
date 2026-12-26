import { useState } from 'react'
import { Check, ChevronDown, ChevronLeft, ChevronRight, ChevronUp, MessageSquareText, X } from 'lucide-react'
import type { CodelabRoute } from './api'

/** Compact guided-tour bar displayed above the code editor when following a reading route. */
export function RouteStepBar({
  route,
  stepIndex,
  done,
  onPrev,
  onNext,
  onToggleDone,
  onAskAI,
  onClose,
}: {
  route: CodelabRoute
  stepIndex: number
  done: boolean
  onPrev: () => void
  onNext: () => void
  onToggleDone: () => void
  onAskAI: () => void
  onClose: () => void
}) {
  const [expanded, setExpanded] = useState(true)
  const step = route.steps[stepIndex]
  if (!step) return null

  const total = route.steps.length
  const hasPrev = stepIndex > 0
  const hasNext = stepIndex < total - 1
  const title = step.title || step.symbol || step.file.split('/').pop() || `步骤 ${stepIndex + 1}`

  return (
    <div className="shrink-0 border-b border-accent/25 bg-accent/[0.04] px-3 py-2 text-[12px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <button
            type="button"
            disabled={!hasPrev}
            onClick={onPrev}
            title="上一步"
            className="ui-btn ui-btn-sm ui-btn-ghost px-1.5 disabled:opacity-35"
          >
            <ChevronLeft className="h-3.5 w-3.5" />
          </button>
          <span className="shrink-0 rounded bg-accent/15 px-1.5 py-0.5 font-mono text-[11px] font-medium text-accent">
            {stepIndex + 1}/{total}
          </span>
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="flex min-w-0 items-center gap-1 truncate font-medium text-ink hover:text-accent"
          >
            <span className="truncate">{title}</span>
            {expanded ? <ChevronUp className="h-3.5 w-3.5 shrink-0 text-muted" /> : <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" />}
          </button>
          <button
            type="button"
            disabled={!hasNext}
            onClick={onNext}
            title="下一步"
            className="ui-btn ui-btn-sm ui-btn-ghost px-1.5 disabled:opacity-35"
          >
            <ChevronRight className="h-3.5 w-3.5" />
          </button>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            onClick={onToggleDone}
            className={`ui-btn ui-btn-sm ${done ? 'border-ok/40 bg-ok/10 text-ok' : ''}`}
          >
            <Check className="h-3 w-3" /> {done ? '已完成' : '标记完成'}
          </button>
          <button type="button" onClick={onAskAI} className="ui-btn ui-btn-sm ui-btn-ghost text-accent">
            <MessageSquareText className="h-3 w-3" /> 追问 AI
          </button>
          <button type="button" onClick={onClose} title="收起导读条" className="ui-btn ui-btn-sm ui-btn-ghost px-1.5 text-muted">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {expanded && (step.transition || step.guide || (step.focus_points && step.focus_points.length > 0) || step.question) && (
        <div className="mt-2 space-y-1.5 border-t border-accent/15 pt-2 text-[12px] leading-relaxed">
          {step.transition && <div className="text-[11px] text-muted">衔接：{step.transition}</div>}
          {step.guide && <div className="text-ink">{step.guide}</div>}
          {step.focus_points && step.focus_points.length > 0 && (
            <ul className="list-disc space-y-0.5 pl-4 text-muted">
              {step.focus_points.map((pt, i) => (
                <li key={i}>{pt}</li>
              ))}
            </ul>
          )}
          {step.question && <div className="rounded bg-canvas px-2 py-1 text-ink/90">思考：{step.question}</div>}
        </div>
      )}
    </div>
  )
}
