import { lazy, Suspense, useEffect, useState } from 'react'
import { pageNotificationsEnabled } from './runtime'
import { useShell } from './runtime'
import { getOpenRefEvent, useLiveEvent } from './runtime'
import { flashAlert, openMarketDetail, useMarketDetailRequests, type Quote } from './api'

// The drawer pulls in the chart library: load it on first use only.
const MarketDetail = lazy(() => import('./MarketDetail'))

/** Mounted once by the app: shows the K-line drawer requested through openMarketDetail(). */
export function MarketDetailHost() {
  const [open, setOpen] = useState<{ ref: string; seed?: Partial<Quote>; infoTab?: string } | null>(null)
  useMarketDetailRequests((ref, seed, infoTab) => setOpen({ ref, seed, infoTab }))
  // Links into 行情 with an instrument (notification center, calendar) open its drawer.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent).detail
      if (d?.module === 'market' && typeof d.ref === 'string' && d.ref.includes(':')) openMarketDetail(d.ref)
    }
    window.addEventListener(getOpenRefEvent(), on)
    return () => window.removeEventListener(getOpenRefEvent(), on)
  }, [])
  if (!open) return null
  return (
    <Suspense fallback={null}>
      <MarketDetail key={`${open.ref}:${open.infoTab || ''}`} target={open.ref} seed={open.seed} initialInfo={open.infoTab} onClose={() => setOpen(null)} />
    </Suspense>
  )
}

/** Toast + browser notification for every fired price alert; the ticker highlights the symbol. */
export function MarketAlerts() {
  const { notify } = useShell()
  useLiveEvent((m) => {
    if (m.type !== 'market.alert' || !m.activity) return
    const a = m.activity
    const ref = a.link?.ref
    if (ref) flashAlert(ref)
    notify(`${a.title}${a.detail && !a.title.includes(a.detail) ? ' · ' + a.detail : ''}`, {
      link: a.link || (ref ? { module: 'market', ref } : { module: 'market' }),
      actionLabel: '看行情',
    })
    try {
      if (pageNotificationsEnabled() && 'Notification' in window && Notification.permission === 'granted') {
        const n = new Notification(a.title.replace(/^行情提醒：/, ''), { body: a.detail || '', tag: `dashbord-market-${a.seq}` })
        n.onclick = () => {
          window.focus()
          if (ref) openMarketDetail(ref)
          n.close()
        }
      }
    } catch {
      // ignore
    }
  })
  return null
}
