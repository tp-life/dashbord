import { useEffect, useMemo, useRef, useState } from 'react'
import {
  BaselineSeries,
  CandlestickSeries,
  ColorType,
  createChart,
  CrosshairMode,
  HistogramSeries,
  LineSeries,
  type IChartApi,
  type ISeriesApi,
  type MouseEventParams,
  type Time,
  type UTCTimestamp,
} from 'lightweight-charts'
import { fmtBig, fmtPct, fmtPrice, priceDigits, toneText, type Candle, type Intraday, type Kind } from './api'

/*
 * Charts render in local wall-clock time: lightweight-charts formats UTC, so timestamps are shifted
 * by the browser's offset.
 */
const toTime = (ms: number) => (Math.floor(ms / 1000) - new Date(ms).getTimezoneOffset() * 60) as UTCTimestamp
const fromTime = (t: Time) => ((t as number) + new Date((t as number) * 1000).getTimezoneOffset() * 60) * 1000

interface Palette {
  text: string
  muted: string
  grid: string
  border: string
  rise: string
  fall: string
  riseSoft: string
  fallSoft: string
  riseVol: string
  fallVol: string
  avg: string
  crosshair: string
}

/** Colour with alpha, from "#rrggbb" or "rgb(r g b / a)". */
function withAlpha(c: string, a: number): string {
  const hex = /^#([0-9a-f]{6})$/i.exec(c)
  if (hex) {
    const n = parseInt(hex[1], 16)
    return `rgba(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255}, ${a})`
  }
  const rgb = /^rgba?\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)/i.exec(c)
  if (rgb) return `rgba(${rgb[1]}, ${rgb[2]}, ${rgb[3]}, ${a})`
  return c
}

function readPalette(): Palette {
  const cs = getComputedStyle(document.documentElement)
  const v = (n: string) => cs.getPropertyValue(n).trim()
  return {
    text: v('--color-body'),
    muted: v('--color-muted'),
    grid: v('--color-hairline-soft'),
    border: v('--color-hairline'),
    rise: v('--color-rise'),
    fall: v('--color-fall'),
    riseSoft: v('--color-rise-soft'),
    fallSoft: v('--color-fall-soft'),
    riseVol: withAlpha(v('--color-rise'), 0.4),
    fallVol: withAlpha(v('--color-fall'), 0.4),
    avg: v('--color-tone-warn-bright'),
    crosshair: v('--color-muted-soft'),
  }
}

/** Palette that follows theme / rise-colour changes on <html>. */
function usePalette(): Palette {
  const [p, setP] = useState(readPalette)
  useEffect(() => {
    const mo = new MutationObserver(() => setP(readPalette()))
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-market-up'] })
    return () => mo.disconnect()
  }, [])
  return p
}

function baseOptions(p: Palette, digits: number, timeVisible: boolean) {
  return {
    autoSize: true,
    layout: { background: { type: ColorType.Solid, color: 'transparent' }, textColor: p.muted, fontSize: 11, fontFamily: getComputedStyle(document.body).fontFamily, attributionLogo: false },
    grid: { vertLines: { color: p.grid }, horzLines: { color: p.grid } },
    rightPriceScale: { borderColor: p.border, scaleMargins: { top: 0.08, bottom: 0.26 } },
    timeScale: { borderColor: p.border, timeVisible, secondsVisible: false, rightOffset: 4 },
    crosshair: { mode: CrosshairMode.Normal, vertLine: { color: p.crosshair, labelBackgroundColor: p.muted }, horzLine: { color: p.crosshair, labelBackgroundColor: p.muted } },
    localization: { priceFormatter: (v: number) => v.toFixed(digits), locale: 'zh-CN' },
  }
}

const VOLUME_SCALE = { scaleMargins: { top: 0.8, bottom: 0 } }

function fmtTime(ms: number, withDate: boolean) {
  const d = new Date(ms)
  const p = (n: number) => String(n).padStart(2, '0')
  const hm = `${p(d.getHours())}:${p(d.getMinutes())}`
  return withDate ? `${d.getMonth() + 1}-${p(d.getDate())} ${hm}` : hm
}

function fmtDate(ms: number) {
  const d = new Date(ms)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// ---------------------------------------------------------------- 分时

/** A 股 session minutes (9:30–11:30, 13:00–15:00) as whitespace, so the axis spans the whole day. */
function sessionGrid(start: number, end: number, stepMs: number, cn: boolean): number[] {
  const out: number[] = []
  for (let t = start; t <= end; t += stepMs) {
    if (cn) {
      const d = new Date(t)
      // Shanghai wall clock regardless of the browser zone.
      const sh = new Date(t + (d.getTimezoneOffset() + 480) * 60000)
      const m = sh.getHours() * 60 + sh.getMinutes()
      if (m > 11 * 60 + 30 && m < 13 * 60) continue
    }
    out.push(t)
  }
  return out
}

export function IntradayChart({ data, q, height = 360 }: { data: Intraday; q: { ref: string; kind: Kind }; height?: number }) {
  const box = useRef<HTMLDivElement | null>(null)
  const chart = useRef<IChartApi | null>(null)
  const series = useRef<{ price: ISeriesApi<'Baseline'>; avg: ISeriesApi<'Line'>; vol: ISeriesApi<'Histogram'> } | null>(null)
  const p = usePalette()
  const [hover, setHover] = useState<number | null>(null)
  const cn = q.ref.startsWith('cn:')
  const digits = priceDigits(q, data.prev_close || data.points[data.points.length - 1]?.p || 1)

  useEffect(() => {
    if (!box.current) return
    const c = createChart(box.current, baseOptions(p, digits, true))
    const price = c.addSeries(BaselineSeries, {
      lineWidth: 2,
      priceLineVisible: false,
      lastValueVisible: true,
    })
    const avg = c.addSeries(LineSeries, { lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false })
    const vol = c.addSeries(HistogramSeries, { priceScaleId: 'vol', priceFormat: { type: 'volume' }, lastValueVisible: false, priceLineVisible: false })
    c.priceScale('vol').applyOptions(VOLUME_SCALE)
    chart.current = c
    series.current = { price, avg, vol }
    const onMove = (e: MouseEventParams) => setHover(e.time ? fromTime(e.time) : null)
    c.subscribeCrosshairMove(onMove)
    return () => {
      c.unsubscribeCrosshairMove(onMove)
      c.remove()
      chart.current = null
      series.current = null
    }
  }, [])

  useEffect(() => {
    const c = chart.current
    const s = series.current
    if (!c || !s) return
    c.applyOptions(baseOptions(p, digits, true))
    const base = data.prev_close || data.points[0]?.p || 0
    s.price.applyOptions({
      baseValue: { type: 'price', price: base },
      topLineColor: p.rise,
      topFillColor1: p.riseSoft,
      topFillColor2: 'transparent',
      bottomLineColor: p.fall,
      bottomFillColor1: 'transparent',
      bottomFillColor2: p.fallSoft,
    })
    s.avg.applyOptions({ color: p.avg })
    const pts = data.points
    const step = pts.length > 1 ? pts[1].t - pts[0].t : 60000
    const whitespace = cn && data.start && data.end ? sessionGrid(data.start, data.end, step, true).filter((t) => t > (pts[pts.length - 1]?.t || 0)) : []
    s.price.setData([...pts.map((x) => ({ time: toTime(x.t), value: x.p })), ...whitespace.map((t) => ({ time: toTime(t) }))])
    c.applyOptions({ timeScale: { rightOffset: 0 }, handleScroll: false, handleScale: false })
    s.avg.setData(pts.filter((x) => x.avg).map((x) => ({ time: toTime(x.t), value: x.avg! })))
    s.vol.setData(
      pts.map((x, i) => ({
        time: toTime(x.t),
        value: x.v,
        color: (i === 0 ? x.p >= base : x.p >= pts[i - 1].p) ? p.riseVol : p.fallVol,
      })),
    )
    // The whole session (including the minutes still to come) fills the width.
    c.timeScale().setVisibleLogicalRange({ from: 0, to: Math.max(1, pts.length + whitespace.length - 1) })
  }, [data, p, digits, cn])

  const shown = useMemo(() => {
    const pts = data.points
    if (!pts.length) return null
    if (hover === null) return pts[pts.length - 1]
    let best = pts[0]
    for (const x of pts) if (Math.abs(x.t - hover) < Math.abs(best.t - hover)) best = x
    return best
  }, [hover, data.points])

  const base = data.prev_close || data.points[0]?.p || 0
  const pct = shown && base ? ((shown.p - base) / base) * 100 : 0
  return (
    <div className="relative">
      {shown && (
        <div className="pointer-events-none absolute left-2 top-1 z-10 flex flex-wrap items-baseline gap-x-3 font-mono text-[11px] tabular-nums text-muted">
          <span>{fmtTime(shown.t, !cn)}</span>
          <span className={toneText(pct)}>
            {fmtPrice(q, shown.p)} {fmtPct(pct)}
          </span>
          {shown.avg ? (
            <span>
              均价 <span style={{ color: p.avg }}>{fmtPrice(q, shown.avg)}</span>
            </span>
          ) : null}
          <span>量 {fmtBig(shown.v)}</span>
        </div>
      )}
      <div ref={box} style={{ height }} />
    </div>
  )
}

// ---------------------------------------------------------------- K 线

const MAS = [
  { n: 5, color: '#f59e0b' },
  { n: 10, color: '#3b82f6' },
  { n: 20, color: '#a855f7' },
  { n: 60, color: '#14b8a6' },
]

function movingAverage(bars: Candle[], n: number) {
  const out: { time: UTCTimestamp; value: number }[] = []
  let sum = 0
  for (let i = 0; i < bars.length; i++) {
    sum += bars[i].c
    if (i >= n) sum -= bars[i - n].c
    if (i >= n - 1) out.push({ time: toTime(bars[i].t), value: sum / n })
  }
  return out
}

export function KlineChart({
  bars,
  q,
  intradayPeriod,
  more,
  loadingMore,
  onMore,
  height = 360,
}: {
  bars: Candle[]
  q: { ref: string; kind: Kind }
  /** Sub-day periods show times on the axis. */
  intradayPeriod: boolean
  more: boolean
  loadingMore: boolean
  onMore: () => void
  height?: number
}) {
  const box = useRef<HTMLDivElement | null>(null)
  const chart = useRef<IChartApi | null>(null)
  const series = useRef<{ k: ISeriesApi<'Candlestick'>; vol: ISeriesApi<'Histogram'>; ma: ISeriesApi<'Line'>[] } | null>(null)
  const p = usePalette()
  const [hover, setHover] = useState<number | null>(null)
  const firstT = useRef<number | null>(null)
  const count = useRef(0)
  const moreRef = useRef({ more, loadingMore, onMore })
  moreRef.current = { more, loadingMore, onMore }
  const digits = priceDigits(q, bars[bars.length - 1]?.c || 1)

  useEffect(() => {
    if (!box.current) return
    const c = createChart(box.current, baseOptions(p, digits, intradayPeriod))
    const k = c.addSeries(CandlestickSeries, { priceLineVisible: true, borderVisible: false })
    const vol = c.addSeries(HistogramSeries, { priceScaleId: 'vol', priceFormat: { type: 'volume' }, lastValueVisible: false, priceLineVisible: false })
    c.priceScale('vol').applyOptions(VOLUME_SCALE)
    const ma = MAS.map((m) => c.addSeries(LineSeries, { color: m.color, lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }))
    chart.current = c
    series.current = { k, vol, ma }
    const onMove = (e: MouseEventParams) => setHover(e.time ? fromTime(e.time) : null)
    c.subscribeCrosshairMove(onMove)
    // Scrolled near the left edge: load older bars.
    const onRange = (r: { from: number; to: number } | null) => {
      const m = moreRef.current
      if (r && r.from < 15 && m.more && !m.loadingMore) m.onMore()
    }
    c.timeScale().subscribeVisibleLogicalRangeChange(onRange)
    return () => {
      c.unsubscribeCrosshairMove(onMove)
      c.timeScale().unsubscribeVisibleLogicalRangeChange(onRange)
      c.remove()
      chart.current = null
      series.current = null
      firstT.current = null
      count.current = 0
    }
  }, [])

  useEffect(() => {
    const c = chart.current
    const s = series.current
    if (!c || !s) return
    c.applyOptions(baseOptions(p, digits, intradayPeriod))
    s.k.applyOptions({ upColor: p.rise, downColor: p.fall, wickUpColor: p.rise, wickDownColor: p.fall })
    const ts = c.timeScale()
    const range = ts.getVisibleLogicalRange()
    const prepended = firstT.current !== null && bars.length > count.current && bars[0]?.t < firstT.current ? bars.length - count.current : 0
    s.k.setData(bars.map((b) => ({ time: toTime(b.t), open: b.o, high: b.h, low: b.l, close: b.c })))
    s.vol.setData(bars.map((b) => ({ time: toTime(b.t), value: b.v, color: b.c >= b.o ? p.riseVol : p.fallVol })))
    MAS.forEach((m, i) => s.ma[i].setData(movingAverage(bars, m.n)))
    if (firstT.current === null) {
      // First paint: about the last 120 bars.
      ts.setVisibleLogicalRange({ from: Math.max(0, bars.length - 120), to: bars.length + 3 })
    } else if (prepended && range) {
      ts.setVisibleLogicalRange({ from: range.from + prepended, to: range.to + prepended })
    }
    firstT.current = bars[0]?.t ?? null
    count.current = bars.length
  }, [bars, p, digits, intradayPeriod])

  const idx = useMemo(() => {
    if (!bars.length) return -1
    if (hover === null) return bars.length - 1
    let best = 0
    for (let i = 0; i < bars.length; i++) if (Math.abs(bars[i].t - hover) < Math.abs(bars[best].t - hover)) best = i
    return best
  }, [hover, bars])
  const b = idx >= 0 ? bars[idx] : null
  const prevClose = idx > 0 ? bars[idx - 1].c : b?.o || 0
  const pct = b && prevClose ? ((b.c - prevClose) / prevClose) * 100 : 0
  const maVals = useMemo(() => {
    if (idx < 0) return []
    return MAS.map((m) => {
      if (idx < m.n - 1) return null
      let s = 0
      for (let i = idx - m.n + 1; i <= idx; i++) s += bars[i].c
      return s / m.n
    })
  }, [idx, bars])

  return (
    <div className="relative">
      {b && (
        <div className="pointer-events-none absolute left-2 top-1 z-10 space-y-0.5 font-mono text-[11px] tabular-nums text-muted">
          <div className="flex flex-wrap items-baseline gap-x-2.5">
            <span>{intradayPeriod ? fmtTime(b.t, true) : fmtDate(b.t)}</span>
            <span>开 <span className="text-body">{fmtPrice(q, b.o)}</span></span>
            <span>高 <span className="text-body">{fmtPrice(q, b.h)}</span></span>
            <span>低 <span className="text-body">{fmtPrice(q, b.l)}</span></span>
            <span>收 <span className={toneText(pct)}>{fmtPrice(q, b.c)}</span></span>
            <span className={toneText(pct)}>{fmtPct(pct)}</span>
            <span>量 {fmtBig(b.v)}</span>
          </div>
          <div className="flex flex-wrap gap-x-2.5">
            {MAS.map((m, i) =>
              maVals[i] ? (
                <span key={m.n} style={{ color: m.color }}>
                  MA{m.n} {fmtPrice(q, maVals[i]!)}
                </span>
              ) : null,
            )}
          </div>
        </div>
      )}
      {loadingMore && <div className="absolute bottom-8 left-2 z-10 rounded bg-surface-strong/90 px-2 py-0.5 text-[11px] text-muted">加载更早数据…</div>}
      <div ref={box} style={{ height }} />
    </div>
  )
}
