import type { SparkPoint } from './api'

/** Rank over time; a better (lower) rank is drawn higher. */
export function SparkSVG({ points, width = 64, height = 20 }: { points?: SparkPoint[]; width?: number; height?: number }) {
  if (!points || points.length < 2) {
    return <span className="inline-block w-14 text-center font-mono text-[11px] text-muted-soft">—</span>
  }
  const ranks = points.map((p) => p.rank)
  const minR = Math.min(...ranks)
  const maxR = Math.max(...ranks)
  const span = Math.max(1, maxR - minR)
  const stepX = width / Math.max(1, points.length - 1)
  const d = points
    .map((p, i) => {
      const x = (i * stepX).toFixed(1)
      // Lower rank (e.g. #1) is higher up on the chart!
      const y = (2 + ((p.rank - minR) / span) * (height - 4)).toFixed(1)
      return `${i === 0 ? 'M' : 'L'}${x},${y}`
    })
    .join(' ')
  return (
    <svg viewBox={`0 0 ${width} ${height}`} width={width} height={height} className="h-auto max-w-full shrink-0 text-primary">
      <path d={d} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}
