import { lazy, Suspense, useState } from 'react'
import { useMarketDetailRequests, type Quote } from './api'

// The drawer pulls in the chart library: load it on first use only.
const MarketDetail = lazy(() => import('./MarketDetail'))

/** Mounted once by the app: shows the K-line drawer requested through openMarketDetail(). */
export function MarketDetailHost() {
  const [open, setOpen] = useState<{ ref: string; seed?: Partial<Quote> } | null>(null)
  useMarketDetailRequests((ref, seed) => setOpen({ ref, seed }))
  if (!open) return null
  return (
    <Suspense fallback={null}>
      <MarketDetail key={open.ref} target={open.ref} seed={open.seed} onClose={() => setOpen(null)} />
    </Suspense>
  )
}
