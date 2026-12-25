import { useEffect, useMemo, useRef, useState } from 'react'
import {
  BaselineSeries,
  CandlestickSeries,
  ColorType,
  createChart,
  CrosshairMode,
  HistogramSeries,
  LineSeries,
  LineStyle,
  PriceScaleMode,
  type AutoscaleInfo,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type MouseEventParams,
  type Time,
  type UTCTimestamp,
} from 'lightweight-charts'
import { fmtBig, fmtChange, fmtPct, fmtPrice, isEquityRef, priceDigits, toneText, type Candle, type Intraday, type Kind, type Point, type Quote } from './api'

const COMPARE_COLOR = '#3b82f6'
const ALERT_COLOR = '#f59e0b'

/*
 * Charts render in local wall-clock time: lightweight-charts formats UTC, so timestamps are shifted
 * by the browser's offset.
 */
const toTime = (ms: number) => (Math.floor(ms / 1000) - new Date(ms).getTimezoneOffset() * 60) as UTCTimestamp
const fromTime = (t: Time) => ((t as number) + new Date((t as number) * 1000).getTimezoneOffset() * 60) * 1000

export type MainOverlay = 'ma' | 'ema' | 'boll' | 'none'
export type SubIndicator = 'none' | 'macd' | 'rsi' | 'kdj'

export interface AlertPriceLine {
  id: string
  price: number
  kind: 'price_above' | 'price_below'
  note?: string
}

// ---------------------------------------------------------------- live bar bucket matching

const PERIOD_MS: Record<string, number> = {
  '1m': 60_000,
  '5m': 5 * 60_000,
  '15m': 15 * 60_000,
  '30m': 30 * 60_000,
  '60m': 60 * 60_000,
  '1h': 60 * 60_000,
  '4h': 4 * 60 * 60_000,
}

function tzDateParts(ms: number, tz: string): { y: number; m: number; d: number } {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: tz,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date(ms))
  const get = (t: string) => Number(parts.find((p) => p.type === t)?.value || 0)
  return { y: get('year'), m: get('month'), d: get('day') }
}

function isoWeekKey(y: number, m: number, d: number): string {
  const dt = new Date(Date.UTC(y, m - 1, d))
  const day = dt.getUTCDay() || 7
  dt.setUTCDate(dt.getUTCDate() + 4 - day)
  const yearStart = new Date(Date.UTC(dt.getUTCFullYear(), 0, 1))
  const week = Math.ceil(((dt.getTime() - yearStart.getTime()) / 86400000 + 1) / 7)
  return `${dt.getUTCFullYear()}-W${String(week).padStart(2, '0')}`
}

function exchangeTZ(ref: string): string {
  if (ref.startsWith('us:')) return 'America/New_York'
  if (ref.startsWith('cn:') || ref.startsWith('hk:')) return 'Asia/Shanghai'
  return 'UTC'
}

/** Returns a stable bucket identifier for timestamp `ms` in `period` on `ref`'s exchange. */
export function barBucketKey(ms: number, period: string, ref: string): string {
  const step = PERIOD_MS[period]
  if (step) return String(Math.floor(ms / step))
  const { y, m, d } = tzDateParts(ms, exchangeTZ(ref))
  if (period === '1M') return `${y}-${String(m).padStart(2, '0')}`
  if (period === '1w') return isoWeekKey(y, m, d)
  return `${y}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`
}

/**
 * Updates only the latest bar when the live quote falls into the same candle bucket; reports
 * `rolled: true` when the quote has entered a newer bucket so callers can reload K-line data
 * instead of mutating the previous closed candle.
 */
export function mergeLiveBar(
  bars: Candle[] | null,
  q: Pick<Quote, 'price' | 'time'> | null,
  period: string,
  ref: string,
): { bars: Candle[] | null; rolled: boolean } {
  if (!bars?.length || !q?.price || !q.time) return { bars, rolled: false }
  const qMs = new Date(q.time).getTime()
  if (!Number.isFinite(qMs)) return { bars, rolled: false }
  const last = bars[bars.length - 1]
  if (qMs < last.t) return { bars, rolled: false }
  const lastKey = barBucketKey(last.t, period, ref)
  const qKey = barBucketKey(qMs, period, ref)
  if (qKey !== lastKey) {
    return { bars, rolled: qMs > last.t }
  }
  const upd: Candle = {
    ...last,
    c: q.price,
    h: Math.max(last.h, q.price),
    l: Math.min(last.l, q.price),
  }
  return { bars: [...bars.slice(0, -1), upd], rolled: false }
}

// ---------------------------------------------------------------- palette & helpers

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
    riseVol: withAlpha(v('--color-rise'), 0.42),
    fallVol: withAlpha(v('--color-fall'), 0.42),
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

function baseOptions(p: Palette, digits: number, timeVisible: boolean, percentMode = false) {
  return {
    autoSize: true,
    layout: {
      background: { type: ColorType.Solid, color: 'transparent' },
      textColor: p.muted,
      fontSize: 11,
      fontFamily: getComputedStyle(document.body).fontFamily,
      attributionLogo: false,
      panes: {
        separatorColor: p.border,
        separatorHoverColor: p.muted,
        enableResize: true,
      },
    },
    grid: { vertLines: { color: p.grid }, horzLines: { color: p.grid } },
    rightPriceScale: {
      borderColor: p.border,
      scaleMargins: { top: 0.1, bottom: 0.24 },
      mode: percentMode ? PriceScaleMode.Percentage : PriceScaleMode.Normal,
    },
    timeScale: { borderColor: p.border, timeVisible, secondsVisible: false, rightOffset: 4 },
    crosshair: {
      mode: CrosshairMode.Normal,
      vertLine: { color: p.crosshair, labelBackgroundColor: p.muted },
      horzLine: { color: p.crosshair, labelBackgroundColor: p.muted },
    },
    localization: {
      priceFormatter: percentMode ? (v: number) => `${v >= 0 ? '+' : ''}${v.toFixed(2)}%` : (v: number) => v.toFixed(digits),
      locale: 'zh-CN',
    },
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

function syncAlertPriceLines(
  target: ISeriesApi<'Baseline'> | ISeriesApi<'Candlestick'>,
  existing: IPriceLine[],
  alerts: AlertPriceLine[] | undefined,
  enabled: boolean,
  q: { ref: string; kind: Kind },
): IPriceLine[] {
  for (const pl of existing) {
    try {
      target.removePriceLine(pl)
    } catch {
      // ignore
    }
  }
  if (!enabled || !alerts?.length) return []
  const created: IPriceLine[] = []
  for (const a of alerts) {
    if (!(a.price > 0)) continue
    const sym = a.kind === 'price_above' ? '≥' : '≤'
    created.push(
      target.createPriceLine({
        price: a.price,
        color: ALERT_COLOR,
        lineWidth: 1,
        lineStyle: LineStyle.Dashed,
        axisLabelVisible: true,
        title: `提醒 ${sym} ${fmtPrice(q, a.price)}`,
      }),
    )
  }
  return created
}

// ---------------------------------------------------------------- 分时 / 5日分时

/** Equity session minutes (skipping lunch breaks for A 股 / 港股) as whitespace, so the axis spans the whole day. */
function sessionGrid(start: number, end: number, stepMs: number, market: 'cn' | 'hk' | 'us' | 'crypto'): number[] {
  const out: number[] = []
  for (let t = start; t <= end; t += stepMs) {
    if (market === 'cn' || market === 'hk') {
      const d = new Date(t)
      // Shanghai / HKT wall clock regardless of the browser zone.
      const sh = new Date(t + (d.getTimezoneOffset() + 480) * 60000)
      const m = sh.getHours() * 60 + sh.getMinutes()
      const lunchStart = market === 'cn' ? 11 * 60 + 30 : 12 * 60
      if (m > lunchStart && m < 13 * 60) continue
    }
    out.push(t)
  }
  return out
}

export interface IntradayCompare {
  ref: string
  name: string
  kind: Kind
  prev_close: number
  points: Point[]
}

export function IntradayChart({
  data,
  q,
  compare,
  alertLines,
  multiDay = false,
  height = 360,
}: {
  data: Intraday
  q: { ref: string; kind: Kind }
  compare?: IntradayCompare | null
  alertLines?: AlertPriceLine[]
  multiDay?: boolean
  height?: number
}) {
  const box = useRef<HTMLDivElement | null>(null)
  const chart = useRef<IChartApi | null>(null)
  const series = useRef<{ price: ISeriesApi<'Baseline'>; avg: ISeriesApi<'Line'>; cmp: ISeriesApi<'Line'>; vol: ISeriesApi<'Histogram'> } | null>(null)
  const prevCloseLine = useRef<IPriceLine | null>(null)
  const alertLineRefs = useRef<IPriceLine[]>([])
  const p = usePalette()
  const [hover, setHover] = useState<number | null>(null)
  const equity = isEquityRef(q.ref)
  const is5Day = multiDay || (data.days?.length ?? 0) > 1
  const market: 'cn' | 'hk' | 'us' | 'crypto' = q.ref.startsWith('cn:') ? 'cn' : q.ref.startsWith('hk:') ? 'hk' : q.ref.startsWith('us:') ? 'us' : 'crypto'
  const digits = priceDigits(q, data.prev_close || data.points[data.points.length - 1]?.p || 1)
  const comparing = !!(compare && compare.points.length > 0)

  useEffect(() => {
    if (!box.current) return
    const c = createChart(box.current, baseOptions(p, digits, true, comparing))
    const price = c.addSeries(BaselineSeries, {
      lineWidth: 2,
      priceLineVisible: false,
      lastValueVisible: true,
    })
    const avg = c.addSeries(LineSeries, { lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false })
    const cmp = c.addSeries(LineSeries, { color: COMPARE_COLOR, lineWidth: 2, priceLineVisible: false, lastValueVisible: true, crosshairMarkerVisible: true })
    const vol = c.addSeries(HistogramSeries, { priceScaleId: 'vol', priceFormat: { type: 'volume' }, lastValueVisible: false, priceLineVisible: false })
    c.priceScale('vol').applyOptions(VOLUME_SCALE)
    chart.current = c
    series.current = { price, avg, cmp, vol }
    const onMove = (e: MouseEventParams) => setHover(e.time ? fromTime(e.time) : null)
    c.subscribeCrosshairMove(onMove)
    return () => {
      c.unsubscribeCrosshairMove(onMove)
      prevCloseLine.current = null
      alertLineRefs.current = []
      c.remove()
      chart.current = null
      series.current = null
    }
  }, [])

  useEffect(() => {
    const c = chart.current
    const s = series.current
    if (!c || !s) return
    c.applyOptions(baseOptions(p, digits, true, comparing))
    const base = data.prev_close || data.points[0]?.p || 0
    const pts = data.points

    // Symmetric Y-axis centered on prevClose for single-day equity intraday (standard stock chart feel).
    const symmetricAutoscale =
      equity && !is5Day && !comparing && base > 0
        ? (original: () => AutoscaleInfo | null): AutoscaleInfo | null => {
            const orig = original()
            if (!orig || !orig.priceRange) return null
            const maxDev = Math.max(Math.abs(orig.priceRange.maxValue - base), Math.abs(orig.priceRange.minValue - base), base * 0.005)
            return {
              priceRange: {
                minValue: base - maxDev * 1.08,
                maxValue: base + maxDev * 1.08,
              },
            }
          }
        : undefined

    s.price.applyOptions({
      baseValue: { type: 'price', price: base },
      topLineColor: p.rise,
      topFillColor1: p.riseSoft,
      topFillColor2: 'transparent',
      bottomLineColor: p.fall,
      bottomFillColor1: 'transparent',
      bottomFillColor2: p.fallSoft,
      autoscaleInfoProvider: symmetricAutoscale,
    })
    s.avg.applyOptions({ color: p.avg })

    // Deduplicate ascending timestamps (safety for multi-day or boundary points).
    const cleanPts: Point[] = []
    for (const pt of pts) {
      if (cleanPts.length && pt.t <= cleanPts[cleanPts.length - 1].t) continue
      cleanPts.push(pt)
    }

    const step = cleanPts.length > 1 ? Math.max(60_000, cleanPts[1].t - cleanPts[0].t) : 60_000
    const whitespace =
      equity && !is5Day && data.start && data.end
        ? sessionGrid(data.start, data.end, step, market).filter((t) => t > (cleanPts[cleanPts.length - 1]?.t || 0))
        : []
    s.price.setData([...cleanPts.map((x) => ({ time: toTime(x.t), value: x.p })), ...whitespace.map((t) => ({ time: toTime(t) }))])
    c.applyOptions({
      timeScale: { rightOffset: is5Day ? 2 : 0 },
      handleScroll: is5Day,
      handleScale: is5Day,
    })
    s.avg.setData(comparing ? [] : cleanPts.filter((x) => x.avg).map((x) => ({ time: toTime(x.t), value: x.avg! })))
    if (comparing && compare) {
      const cmpPts: { time: UTCTimestamp; value: number }[] = []
      let prevT = -Infinity
      for (const x of compare.points) {
        if (x.t <= prevT) continue
        prevT = x.t
        cmpPts.push({ time: toTime(x.t), value: x.p })
      }
      s.cmp.setData(cmpPts)
    } else {
      s.cmp.setData([])
    }
    s.vol.setData(
      cleanPts.map((x, i) => ({
        time: toTime(x.t),
        value: x.v,
        color: (i === 0 ? x.p >= base : x.p >= cleanPts[i - 1].p) ? p.riseVol : p.fallVol,
      })),
    )

    // Dashed baseline for prev_close.
    if (prevCloseLine.current) {
      try {
        s.price.removePriceLine(prevCloseLine.current)
      } catch {
        // ignore
      }
      prevCloseLine.current = null
    }
    if (!comparing && base > 0) {
      prevCloseLine.current = s.price.createPriceLine({
        price: base,
        color: p.muted,
        lineWidth: 1,
        lineStyle: LineStyle.Dotted,
        axisLabelVisible: true,
        title: is5Day ? '5日基准' : equity ? '昨收' : '24h开',
      })
    }

    alertLineRefs.current = syncAlertPriceLines(s.price, alertLineRefs.current, alertLines, !comparing, q)

    if (is5Day) {
      c.timeScale().fitContent()
    } else {
      // The whole session (including the minutes still to come) fills the width.
      c.timeScale().setVisibleLogicalRange({ from: 0, to: Math.max(1, cleanPts.length + whitespace.length - 1) })
    }
  }, [data, compare, comparing, alertLines, is5Day, p, digits, equity, market, q.ref, q.kind])

  const shown = useMemo(() => {
    const pts = data.points
    if (!pts.length) return null
    if (hover === null) return pts[pts.length - 1]
    let best = pts[0]
    for (const x of pts) if (Math.abs(x.t - hover) < Math.abs(best.t - hover)) best = x
    return best
  }, [hover, data.points])

  const cmpShown = useMemo(() => {
    if (!comparing || !compare?.points.length) return null
    const pts = compare.points
    if (hover === null) return pts[pts.length - 1]
    let best = pts[0]
    for (const x of pts) if (Math.abs(x.t - hover) < Math.abs(best.t - hover)) best = x
    return best
  }, [hover, comparing, compare])

  const base = data.prev_close || data.points[0]?.p || 0
  const chg = shown && base ? shown.p - base : 0
  const pct = shown && base ? (chg / base) * 100 : 0
  const cmpBase = compare ? compare.prev_close || compare.points[0]?.p || 0 : 0
  const cmpPct = cmpShown && cmpBase ? ((cmpShown.p - cmpBase) / cmpBase) * 100 : 0
  const alpha = pct - cmpPct

  return (
    <div className="relative">
      {shown && (
        <div className="pointer-events-none absolute left-2 right-14 top-1 z-10 flex flex-wrap items-baseline gap-x-2.5 font-mono text-[10.5px] tabular-nums text-muted sm:gap-x-3 sm:text-[11px]">
          <span>{fmtTime(shown.t, !equity || is5Day)}</span>
          <span className={toneText(pct)}>
            {fmtPrice(q, shown.p)} {base > 0 ? fmtChange(q, chg) : ''} {fmtPct(pct)}
          </span>
          {!comparing && shown.avg ? (
            <span>
              均价 <span style={{ color: p.avg }}>{fmtPrice(q, shown.avg)}</span>
            </span>
          ) : null}
          {comparing && compare && cmpShown && (
            <>
              <span style={{ color: COMPARE_COLOR }}>
                {compare.name} {fmtPrice({ ref: compare.ref, kind: compare.kind }, cmpShown.p)} {fmtPct(cmpPct)}
              </span>
              <span className={toneText(alpha)}>
                {alpha >= 0 ? '跑赢' : '跑输'} {Math.abs(alpha).toFixed(2)}%
              </span>
            </>
          )}
          <span>量 {fmtBig(shown.v)}</span>
        </div>
      )}
      <div ref={box} style={{ height }} />
    </div>
  )
}

// ---------------------------------------------------------------- technical indicators

const MAS = [
  { n: 5, color: '#f59e0b' },
  { n: 10, color: '#3b82f6' },
  { n: 20, color: '#a855f7' },
  { n: 60, color: '#14b8a6' },
]

const EMAS = [
  { n: 12, color: '#f59e0b' },
  { n: 26, color: '#3b82f6' },
  { n: 60, color: '#a855f7' },
]

function calcMA(bars: Candle[], n: number): (number | null)[] {
  const out: (number | null)[] = new Array(bars.length).fill(null)
  let sum = 0
  for (let i = 0; i < bars.length; i++) {
    sum += bars[i].c
    if (i >= n) sum -= bars[i - n].c
    if (i >= n - 1) out[i] = sum / n
  }
  return out
}

function calcEMA(values: number[], n: number): number[] {
  if (!values.length) return []
  const k = 2 / (n + 1)
  const out = new Array<number>(values.length)
  out[0] = values[0]
  for (let i = 1; i < values.length; i++) {
    out[i] = values[i] * k + out[i - 1] * (1 - k)
  }
  return out
}

function calcBOLL(bars: Candle[], n = 20, mult = 2): { mid: (number | null)[]; up: (number | null)[]; lo: (number | null)[] } {
  const mid = calcMA(bars, n)
  const up: (number | null)[] = new Array(bars.length).fill(null)
  const lo: (number | null)[] = new Array(bars.length).fill(null)
  for (let i = n - 1; i < bars.length; i++) {
    const m = mid[i]!
    let sumSq = 0
    for (let j = i - n + 1; j <= i; j++) {
      const diff = bars[j].c - m
      sumSq += diff * diff
    }
    const sd = Math.sqrt(sumSq / n)
    up[i] = m + mult * sd
    lo[i] = m - mult * sd
  }
  return { mid, up, lo }
}

function calcMACD(bars: Candle[]): { dif: number[]; dea: number[]; hist: number[] } {
  if (!bars.length) return { dif: [], dea: [], hist: [] }
  const closes = bars.map((b) => b.c)
  const ema12 = calcEMA(closes, 12)
  const ema26 = calcEMA(closes, 26)
  const dif = closes.map((_, i) => ema12[i] - ema26[i])
  const dea = calcEMA(dif, 9)
  const hist = dif.map((v, i) => (v - dea[i]) * 2)
  return { dif, dea, hist }
}

function calcRSI(bars: Candle[], period: number): (number | null)[] {
  const out: (number | null)[] = new Array(bars.length).fill(null)
  if (bars.length <= period) return out
  let gain = 0
  let loss = 0
  for (let i = 1; i <= period; i++) {
    const d = bars[i].c - bars[i - 1].c
    if (d > 0) gain += d
    else loss -= d
  }
  let avgG = gain / period
  let avgL = loss / period
  out[period] = avgL === 0 ? 100 : 100 - 100 / (1 + avgG / avgL)
  for (let i = period + 1; i < bars.length; i++) {
    const d = bars[i].c - bars[i - 1].c
    const g = d > 0 ? d : 0
    const l = d < 0 ? -d : 0
    avgG = (avgG * (period - 1) + g) / period
    avgL = (avgL * (period - 1) + l) / period
    out[i] = avgL === 0 ? 100 : 100 - 100 / (1 + avgG / avgL)
  }
  return out
}

function calcKDJ(bars: Candle[], n = 9): { k: number[]; d: number[]; j: number[] } {
  const k = new Array<number>(bars.length)
  const d = new Array<number>(bars.length)
  const j = new Array<number>(bars.length)
  let prevK = 50
  let prevD = 50
  for (let i = 0; i < bars.length; i++) {
    const from = Math.max(0, i - n + 1)
    let lo = bars[from].l
    let hi = bars[from].h
    for (let m = from + 1; m <= i; m++) {
      if (bars[m].l < lo) lo = bars[m].l
      if (bars[m].h > hi) hi = bars[m].h
    }
    const rsv = hi === lo ? 50 : ((bars[i].c - lo) / (hi - lo)) * 100
    const curK = (2 / 3) * prevK + (1 / 3) * rsv
    const curD = (2 / 3) * prevD + (1 / 3) * curK
    k[i] = curK
    d[i] = curD
    j[i] = 3 * curK - 2 * curD
    prevK = curK
    prevD = curD
  }
  return { k, d, j }
}

function toLinePoints(bars: Candle[], vals: (number | null)[]): { time: UTCTimestamp; value: number }[] {
  const out: { time: UTCTimestamp; value: number }[] = []
  for (let i = 0; i < bars.length; i++) {
    const v = vals[i]
    if (v !== null && Number.isFinite(v)) out.push({ time: toTime(bars[i].t), value: v })
  }
  return out
}

// ---------------------------------------------------------------- K 线

export interface KlineCompare {
  ref: string
  name: string
  kind: Kind
  bars: Candle[]
}

/**
 * Aligns comparison bars onto the primary bars' timestamps. For daily/weekly/monthly bars, matches
 * by calendar date (YYYY-MM-DD, falling back to the nearest earlier trading day within 4 days so
 * cross-market holidays stay continuous); for intraday bars, matches by exact bar timestamp.
 */
function alignCompareBars(primary: Candle[], cmpBars: Candle[], intradayPeriod: boolean): { time: UTCTimestamp; value: number; raw: Candle; primaryIdx: number }[] {
  if (!primary.length || !cmpBars.length) return []
  if (intradayPeriod) {
    const byT = new Map<number, Candle>()
    for (const c of cmpBars) byT.set(c.t, c)
    const out: { time: UTCTimestamp; value: number; raw: Candle; primaryIdx: number }[] = []
    for (let pi = 0; pi < primary.length; pi++) {
      const b = primary[pi]
      const m = byT.get(b.t)
      if (m) out.push({ time: toTime(b.t), value: m.c, raw: m, primaryIdx: pi })
    }
    return out
  }
  const byDate = new Map<string, Candle>()
  for (const c of cmpBars) byDate.set(fmtDate(c.t), c)
  const out: { time: UTCTimestamp; value: number; raw: Candle; primaryIdx: number }[] = []
  const maxGap = 4 * 86400 * 1000
  let ci = 0
  for (let pi = 0; pi < primary.length; pi++) {
    const b = primary[pi]
    const exact = byDate.get(fmtDate(b.t))
    if (exact) {
      out.push({ time: toTime(b.t), value: exact.c, raw: exact, primaryIdx: pi })
      continue
    }
    while (ci + 1 < cmpBars.length && cmpBars[ci + 1].t <= b.t + 12 * 3600 * 1000) ci++
    const cand = cmpBars[ci]
    if (cand && b.t >= cand.t - 12 * 3600 * 1000 && b.t - cand.t <= maxGap) {
      out.push({ time: toTime(b.t), value: cand.c, raw: cand, primaryIdx: pi })
    }
  }
  return out
}

export function KlineChart({
  bars,
  q,
  compare,
  alertLines,
  overlay = 'ma',
  subIndicator = 'none',
  intradayPeriod,
  more,
  loadingMore,
  onMore,
  height = 360,
}: {
  bars: Candle[]
  q: { ref: string; kind: Kind }
  compare?: KlineCompare | null
  alertLines?: AlertPriceLine[]
  overlay?: MainOverlay
  subIndicator?: SubIndicator
  /** Sub-day periods show times on the axis. */
  intradayPeriod: boolean
  more: boolean
  loadingMore: boolean
  onMore: () => void
  height?: number
}) {
  const box = useRef<HTMLDivElement | null>(null)
  const chart = useRef<IChartApi | null>(null)
  const series = useRef<{
    k: ISeriesApi<'Candlestick'>
    vol: ISeriesApi<'Histogram'>
    ov: ISeriesApi<'Line'>[]
    cmp: ISeriesApi<'Line'>
  } | null>(null)
  const subSeries = useRef<{
    kind: SubIndicator
    lines: ISeriesApi<'Line'>[]
    hist?: ISeriesApi<'Histogram'>
  } | null>(null)
  const alertLineRefs = useRef<IPriceLine[]>([])

  const p = usePalette()
  const [hover, setHover] = useState<number | null>(null)
  const firstT = useRef<number | null>(null)
  const count = useRef(0)
  const moreRef = useRef({ more, loadingMore, onMore })
  moreRef.current = { more, loadingMore, onMore }
  const digits = priceDigits(q, bars[bars.length - 1]?.c || 1)
  const alignedCmp = useMemo(() => (compare?.bars?.length ? alignCompareBars(bars, compare.bars, intradayPeriod) : []), [bars, compare, intradayPeriod])
  const comparing = alignedCmp.length > 0

  // Precompute technical indicators once per bars/overlay/subIndicator change.
  const overlayData = useMemo(() => {
    if (comparing || overlay === 'none') return []
    if (overlay === 'ma') {
      return MAS.map((m) => ({ label: `MA${m.n}`, color: m.color, vals: calcMA(bars, m.n), dashed: false }))
    }
    if (overlay === 'ema') {
      const closes = bars.map((b) => b.c)
      return EMAS.map((m) => ({ label: `EMA${m.n}`, color: m.color, vals: calcEMA(closes, m.n) as (number | null)[], dashed: false }))
    }
    const boll = calcBOLL(bars, 20, 2)
    return [
      { label: 'BOLL中', color: '#f59e0b', vals: boll.mid, dashed: false },
      { label: '上轨', color: '#a855f7', vals: boll.up, dashed: true },
      { label: '下轨', color: '#06b6d4', vals: boll.lo, dashed: true },
    ]
  }, [bars, overlay, comparing])

  const macdData = useMemo(() => (subIndicator === 'macd' ? calcMACD(bars) : null), [bars, subIndicator])
  const rsiData = useMemo(
    () => (subIndicator === 'rsi' ? { r6: calcRSI(bars, 6), r12: calcRSI(bars, 12), r24: calcRSI(bars, 24) } : null),
    [bars, subIndicator],
  )
  const kdjData = useMemo(() => (subIndicator === 'kdj' ? calcKDJ(bars, 9) : null), [bars, subIndicator])

  useEffect(() => {
    if (!box.current) return
    const c = createChart(box.current, baseOptions(p, digits, intradayPeriod, comparing))
    const k = c.addSeries(CandlestickSeries, { priceLineVisible: true, borderVisible: false })
    const vol = c.addSeries(HistogramSeries, { priceScaleId: 'vol', priceFormat: { type: 'volume' }, lastValueVisible: false, priceLineVisible: false })
    c.priceScale('vol').applyOptions(VOLUME_SCALE)
    const ov = Array.from({ length: 4 }, () =>
      c.addSeries(LineSeries, { lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }),
    )
    const cmp = c.addSeries(LineSeries, { color: COMPARE_COLOR, lineWidth: 2, priceLineVisible: false, lastValueVisible: true, crosshairMarkerVisible: true })
    chart.current = c
    series.current = { k, vol, ov, cmp }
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
      alertLineRefs.current = []
      subSeries.current = null
      c.remove()
      chart.current = null
      series.current = null
      firstT.current = null
      count.current = 0
    }
  }, [])

  // Rebuild sub-pane series whenever subIndicator type switches.
  useEffect(() => {
    const c = chart.current
    if (!c) return
    if (subSeries.current && subSeries.current.kind !== subIndicator) {
      for (const l of subSeries.current.lines) {
        try {
          c.removeSeries(l)
        } catch {
          // ignore
        }
      }
      if (subSeries.current.hist) {
        try {
          c.removeSeries(subSeries.current.hist)
        } catch {
          // ignore
        }
      }
      if (c.panes().length > 1) {
        try {
          c.removePane(1)
        } catch {
          // ignore
        }
      }
      subSeries.current = null
    }
    if (subIndicator !== 'none' && !subSeries.current) {
      const lines: ISeriesApi<'Line'>[] = []
      let hist: ISeriesApi<'Histogram'> | undefined
      if (subIndicator === 'macd') {
        hist = c.addSeries(HistogramSeries, { priceLineVisible: false, lastValueVisible: false }, 1)
        lines.push(
          c.addSeries(LineSeries, { color: '#f59e0b', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
          c.addSeries(LineSeries, { color: '#3b82f6', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
        )
      } else if (subIndicator === 'rsi') {
        const r6 = c.addSeries(LineSeries, { color: '#f59e0b', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1)
        r6.createPriceLine({ price: 70, color: p.border, lineWidth: 1, lineStyle: LineStyle.Dotted, axisLabelVisible: false, title: '' })
        r6.createPriceLine({ price: 30, color: p.border, lineWidth: 1, lineStyle: LineStyle.Dotted, axisLabelVisible: false, title: '' })
        lines.push(
          r6,
          c.addSeries(LineSeries, { color: '#3b82f6', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
          c.addSeries(LineSeries, { color: '#a855f7', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
        )
      } else if (subIndicator === 'kdj') {
        const ks = c.addSeries(LineSeries, { color: '#f59e0b', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1)
        ks.createPriceLine({ price: 80, color: p.border, lineWidth: 1, lineStyle: LineStyle.Dotted, axisLabelVisible: false, title: '' })
        ks.createPriceLine({ price: 20, color: p.border, lineWidth: 1, lineStyle: LineStyle.Dotted, axisLabelVisible: false, title: '' })
        lines.push(
          ks,
          c.addSeries(LineSeries, { color: '#3b82f6', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
          c.addSeries(LineSeries, { color: '#a855f7', lineWidth: 1, priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, 1),
        )
      }
      const panes = c.panes()
      if (panes.length >= 2) {
        panes[0].setStretchFactor(3)
        panes[1].setStretchFactor(1)
      }
      subSeries.current = { kind: subIndicator, lines, hist }
    }
  }, [subIndicator, p.border])

  useEffect(() => {
    const c = chart.current
    const s = series.current
    if (!c || !s) return
    c.applyOptions(baseOptions(p, digits, intradayPeriod, comparing))
    s.k.applyOptions({ upColor: p.rise, downColor: p.fall, wickUpColor: p.rise, wickDownColor: p.fall })
    const ts = c.timeScale()
    const range = ts.getVisibleLogicalRange()
    const prepended = firstT.current !== null && bars.length > count.current && bars[0]?.t < firstT.current ? bars.length - count.current : 0
    s.k.setData(bars.map((b) => ({ time: toTime(b.t), open: b.o, high: b.h, low: b.l, close: b.c })))
    s.vol.setData(bars.map((b) => ({ time: toTime(b.t), value: b.v, color: b.c >= b.o ? p.riseVol : p.fallVol })))

    // Main overlay lines (up to 4 slots).
    s.ov.forEach((line, i) => {
      const cfg = overlayData[i]
      if (!cfg) {
        line.setData([])
      } else {
        line.applyOptions({ color: cfg.color, lineStyle: cfg.dashed ? LineStyle.Dashed : LineStyle.Solid })
        line.setData(toLinePoints(bars, cfg.vals))
      }
    })

    s.cmp.setData(comparing ? alignedCmp.map((x) => ({ time: x.time, value: x.value })) : [])
    alertLineRefs.current = syncAlertPriceLines(s.k, alertLineRefs.current, alertLines, !comparing, q)

    // Populate sub-pane data.
    const sub = subSeries.current
    if (sub && sub.kind === subIndicator) {
      if (subIndicator === 'macd' && macdData) {
        sub.hist?.setData(
          bars.map((b, i) => ({
            time: toTime(b.t),
            value: macdData.hist[i],
            color: macdData.hist[i] >= 0 ? p.riseVol : p.fallVol,
          })),
        )
        sub.lines[0]?.setData(bars.map((b, i) => ({ time: toTime(b.t), value: macdData.dif[i] })))
        sub.lines[1]?.setData(bars.map((b, i) => ({ time: toTime(b.t), value: macdData.dea[i] })))
      } else if (subIndicator === 'rsi' && rsiData) {
        sub.lines[0]?.setData(toLinePoints(bars, rsiData.r6))
        sub.lines[1]?.setData(toLinePoints(bars, rsiData.r12))
        sub.lines[2]?.setData(toLinePoints(bars, rsiData.r24))
      } else if (subIndicator === 'kdj' && kdjData) {
        sub.lines[0]?.setData(bars.map((b, i) => ({ time: toTime(b.t), value: kdjData.k[i] })))
        sub.lines[1]?.setData(bars.map((b, i) => ({ time: toTime(b.t), value: kdjData.d[i] })))
        sub.lines[2]?.setData(bars.map((b, i) => ({ time: toTime(b.t), value: kdjData.j[i] })))
      }
    }

    if (firstT.current === null) {
      // First paint: about the last 120 bars.
      ts.setVisibleLogicalRange({ from: Math.max(0, bars.length - 120), to: bars.length + 3 })
    } else if (prepended && range) {
      ts.setVisibleLogicalRange({ from: range.from + prepended, to: range.to + prepended })
    }
    firstT.current = bars[0]?.t ?? null
    count.current = bars.length
  }, [bars, overlayData, macdData, rsiData, kdjData, subIndicator, alignedCmp, comparing, alertLines, p, digits, intradayPeriod, q.ref, q.kind])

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

  const cmpHud = useMemo(() => {
    if (!comparing || !b || !compare) return null
    const targetTime = toTime(b.t)
    let best = alignedCmp[0]
    for (const x of alignedCmp) if (Math.abs(x.time - targetTime) < Math.abs(best.time - targetTime)) best = x
    const ci = alignedCmp.indexOf(best)
    const prev = ci > 0 ? alignedCmp[ci - 1].value : best.raw.o
    const barPct = prev ? ((best.value - prev) / prev) * 100 : 0
    // Cumulative interval alpha since first aligned bar in the displayed window (~last 120 bars).
    const startIdx = Math.max(0, alignedCmp.length - 120)
    const baseCmp = alignedCmp[startIdx]
    const basePrimary = bars[baseCmp.primaryIdx]?.c || 0
    const primaryCum = basePrimary ? ((b.c - basePrimary) / basePrimary) * 100 : 0
    const cmpCum = baseCmp.value ? ((best.value - baseCmp.value) / baseCmp.value) * 100 : 0
    return { value: best.value, pct: barPct, alpha: primaryCum - cmpCum }
  }, [comparing, b, compare, alignedCmp, bars])

  const totalHeight = subIndicator === 'none' ? height : Math.round(height * 1.28)

  return (
    <div className="relative">
      {b && (
        <div className="pointer-events-none absolute left-2 right-14 top-1 z-10 space-y-0.5 font-mono text-[10.5px] tabular-nums text-muted sm:text-[11px]">
          <div className="flex flex-wrap items-baseline gap-x-2.5">
            <span>{intradayPeriod ? fmtTime(b.t, true) : fmtDate(b.t)}</span>
            <span>开 <span className="text-body">{fmtPrice(q, b.o)}</span></span>
            <span>高 <span className="text-body">{fmtPrice(q, b.h)}</span></span>
            <span>低 <span className="text-body">{fmtPrice(q, b.l)}</span></span>
            <span>收 <span className={toneText(pct)}>{fmtPrice(q, b.c)}</span></span>
            <span className={toneText(pct)}>{fmtPct(pct)}</span>
            <span>量 {fmtBig(b.v)}</span>
          </div>
          {comparing && compare && cmpHud ? (
            <div className="flex flex-wrap items-baseline gap-x-2.5">
              <span style={{ color: COMPARE_COLOR }}>
                对比 {compare.name} {fmtPrice({ ref: compare.ref, kind: compare.kind }, cmpHud.value)} {fmtPct(cmpHud.pct)}
              </span>
              <span className={toneText(cmpHud.alpha)}>
                区间{cmpHud.alpha >= 0 ? '跑赢' : '跑输'} {Math.abs(cmpHud.alpha).toFixed(2)}%
              </span>
            </div>
          ) : (
            <div className="flex flex-wrap gap-x-2.5">
              {overlayData.map((o) => {
                const v = idx >= 0 ? o.vals[idx] : null
                return v !== null && v !== undefined ? (
                  <span key={o.label} style={{ color: o.color }}>
                    {o.label} {fmtPrice(q, v)}
                  </span>
                ) : null
              })}
              {subIndicator === 'macd' && macdData && idx >= 0 && (
                <span className="text-muted">
                  <span style={{ color: '#f59e0b' }}>DIF {macdData.dif[idx].toFixed(2)}</span>{' '}
                  <span style={{ color: '#3b82f6' }}>DEA {macdData.dea[idx].toFixed(2)}</span>{' '}
                  <span className={toneText(macdData.hist[idx])}>MACD {macdData.hist[idx].toFixed(2)}</span>
                </span>
              )}
              {subIndicator === 'rsi' && rsiData && idx >= 0 && (
                <span>
                  {rsiData.r6[idx] !== null && <span style={{ color: '#f59e0b' }}>RSI6 {rsiData.r6[idx]!.toFixed(1)} </span>}
                  {rsiData.r12[idx] !== null && <span style={{ color: '#3b82f6' }}>RSI12 {rsiData.r12[idx]!.toFixed(1)} </span>}
                  {rsiData.r24[idx] !== null && <span style={{ color: '#a855f7' }}>RSI24 {rsiData.r24[idx]!.toFixed(1)}</span>}
                </span>
              )}
              {subIndicator === 'kdj' && kdjData && idx >= 0 && (
                <span>
                  <span style={{ color: '#f59e0b' }}>K {kdjData.k[idx].toFixed(1)}</span>{' '}
                  <span style={{ color: '#3b82f6' }}>D {kdjData.d[idx].toFixed(1)}</span>{' '}
                  <span style={{ color: '#a855f7' }}>J {kdjData.j[idx].toFixed(1)}</span>
                </span>
              )}
            </div>
          )}
        </div>
      )}
      {loadingMore && <div className="absolute bottom-8 left-2 z-10 rounded bg-surface-strong/90 px-2 py-0.5 text-[11px] text-muted">加载更早数据…</div>}
      <div ref={box} style={{ height: totalHeight }} />
    </div>
  )
}
