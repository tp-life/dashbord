import {
  ArrowUpRight,
  Bookmark,
  CheckCircle2,
  CheckSquare,
  Code2,
  ExternalLink,
  FileText,
  FolderGit2,
  Rss,
  Target,
} from 'lucide-react'
import type { PlanTarget } from './api'
import { formatTargetLabel, openPlanTarget, targetKindLabel } from './planItemLink'

function TargetIcon({ kind, done, compact }: { kind: string; done?: boolean; compact?: boolean }) {
  const cls = compact ? 'h-2.5 w-2.5 shrink-0' : 'h-3 w-3 shrink-0'
  if (done) return <CheckCircle2 className={`${cls} text-tone-ok`} />
  switch (kind) {
    case 'practice':
      return <Code2 className={cls} />
    case 'codelab':
    case 'project':
      return <FolderGit2 className={cls} />
    case 'collect':
      return <Bookmark className={cls} />
    case 'rss':
      return <Rss className={cls} />
    case 'note':
    case 'weekly':
      return <FileText className={cls} />
    case 'project_task':
      return <CheckSquare className={cls} />
    case 'url':
      return <ExternalLink className={cls} />
    default:
      return <Target className={cls} />
  }
}

const DIFF_DOT: Record<string, string> = {
  Easy: 'bg-tone-ok',
  Medium: 'bg-tone-warn',
  Hard: 'bg-tone-error',
}

/**
 * Renders clickable direct-jump chips for one or more targets attached to a daily plan item,
 * WhatNow recommendation, or GTD todo (e.g. multiple LeetCode problems in one "刷题" task,
 * multiple articles, linked notes/projects, or external URLs).
 */
export function PlanTargetChips({
  targets,
  compact = false,
  className = '',
  onOpened,
  onError,
}: {
  targets: PlanTarget[]
  compact?: boolean
  className?: string
  onOpened?: (t: PlanTarget) => void
  onError?: (err: Error) => void
}) {
  if (!targets || targets.length === 0) return null

  return (
    <div className={`flex flex-wrap items-center gap-1.5 ${className}`}>
      {targets.map((t) => {
        const label = formatTargetLabel(t)
        const kindLabel = targetKindLabel(t.kind)
        const diffDot = t.kind === 'practice' && t.meta ? DIFF_DOT[t.meta] : undefined
        const titleText = t.kind === 'url'
          ? `打开链接：${t.id}`
          : t.done
            ? `${kindLabel}：${label}（今日已完成，点击查看）`
            : `直接跳转到${kindLabel}：${label}`
        return (
          <button
            key={`${t.kind}:${t.id}`}
            type="button"
            title={titleText}
            onClick={(e) => {
              e.stopPropagation()
              openPlanTarget(t)
                .then(() => onOpened?.(t))
                .catch((err: any) => onError?.(err instanceof Error ? err : new Error(String(err))))
            }}
            className={`inline-flex max-w-full items-center gap-1 rounded-md border transition-colors ${
              compact ? 'px-1.5 py-0.5 text-[11px]' : 'px-2 py-0.5 text-[11.5px]'
            } ${
              t.done
                ? 'border-tone-ok-line/60 bg-tone-ok-soft/45 text-muted hover:border-tone-ok-line hover:text-ink'
                : 'border-primary/25 bg-primary-soft/50 text-primary-ink hover:border-primary/50 hover:bg-primary-soft'
            }`}
          >
            <TargetIcon kind={t.kind} done={t.done} compact={compact} />
            {diffDot && !t.done && <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${diffDot}`} />}
            <span className={`truncate ${compact ? 'max-w-[160px]' : 'max-w-[240px]'} ${t.done ? 'line-through' : 'font-medium'}`}>
              {label}
            </span>
            {t.kind !== 'url' && <ArrowUpRight className={`${compact ? 'h-2.5 w-2.5' : 'h-3 w-3'} shrink-0 opacity-70`} />}
          </button>
        )
      })}
    </div>
  )
}
