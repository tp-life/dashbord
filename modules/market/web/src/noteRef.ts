// Kept here (not imported from ./api) so the block contribution stays out of the startup chunk; api.ts has its own.
const isEquityRef = (ref: string) => ref.startsWith('cn:') || ref.startsWith('hk:') || ref.startsWith('us:')

/** Chart period of an embedded market block (`data-period`). */
export type MarketPeriod = 'intraday' | '1m' | '5m' | '15m' | '30m' | '60m' | '1h' | '4h' | '1d' | '1w' | '1M'

export const VALID_PERIODS = new Set<string>(['intraday', '1m', '5m', '15m', '30m', '60m', '1h', '4h', '1d', '1w', '1M'])
export const VALID_REF_RE = /^[A-Za-z0-9:._-]{3,64}$/

/** A period the instrument supports (equities: 分时 / 分钟K / 日K / 周K / 月K), else 分时. */
export function normalizePeriod(ref: string, period?: string | null): MarketPeriod {
  if (period && VALID_PERIODS.has(period)) {
    if (isEquityRef(ref) && !['intraday', '5m', '15m', '30m', '60m', '1d', '1w', '1M'].includes(period)) return 'intraday'
    return period as MarketPeriod
  }
  return 'intraday'
}
