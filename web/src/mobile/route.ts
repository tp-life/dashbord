/**
 * Mobile shell routes live under "#m": "#m" (记录), "#m/notes" (笔记列表), "#m/notes/<id>" (编辑),
 * "#m/agenda" (日程), "#m/read" (阅读 · 文章), "#m/read/market" (阅读 · 行情), "#m/read/a/<id>" (文章).
 * The desktop shell ignores "#m…" (readHash returns no module), so both shells share one page.
 */

export type ReadTab = 'articles' | 'market'

export type MobileRoute =
  | { page: 'capture' }
  | { page: 'notes' }
  | { page: 'note'; id: string }
  | { page: 'agenda' }
  | { page: 'read'; tab: ReadTab }
  | { page: 'article'; id: string }

export type MobileTab = 'capture' | 'notes' | 'agenda' | 'read'

const PREF_KEY = 'dashbord_mobile_pref'

export function isMobileHash(hash = window.location.hash): boolean {
  return /^#\/?m(\/|$)/.test(hash)
}

export function readMobileRoute(hash = window.location.hash): MobileRoute {
  const [, section = '', a = '', b = ''] = hash.replace(/^#\/?/, '').split('/')
  if (section === 'notes' && a) return { page: 'note', id: decodeURIComponent(a) }
  if (section === 'notes') return { page: 'notes' }
  if (section === 'agenda') return { page: 'agenda' }
  if (section === 'read' && a === 'a' && b) return { page: 'article', id: decodeURIComponent(b) }
  if (section === 'read') return { page: 'read', tab: a === 'market' ? 'market' : 'articles' }
  return { page: 'capture' }
}

export function mobileHref(r: MobileRoute): string {
  switch (r.page) {
    case 'notes':
      return '#m/notes'
    case 'note':
      return `#m/notes/${encodeURIComponent(r.id)}`
    case 'agenda':
      return '#m/agenda'
    case 'read':
      return r.tab === 'market' ? '#m/read/market' : '#m/read'
    case 'article':
      return `#m/read/a/${encodeURIComponent(r.id)}`
    default:
      return '#m'
  }
}

/** The bottom tab a route belongs to. */
export function tabOf(r: MobileRoute): MobileTab {
  switch (r.page) {
    case 'notes':
    case 'note':
      return 'notes'
    case 'agenda':
      return 'agenda'
    case 'read':
    case 'article':
      return 'read'
    default:
      return 'capture'
  }
}

/** Pages that take the whole screen (own header, no shell title). */
export function isDetailRoute(r: MobileRoute): boolean {
  return r.page === 'note' || r.page === 'article'
}

export function goMobile(r: MobileRoute) {
  window.location.hash = mobileHref(r)
}

/** Leaves the mobile shell for the full desktop panel and remembers the choice on this device. */
export function switchToDesktop() {
  try {
    localStorage.setItem(PREF_KEY, 'desktop')
  } catch {
    // ignore
  }
  window.location.hash = '#home'
}

export function switchToMobile() {
  try {
    localStorage.removeItem(PREF_KEY)
  } catch {
    // ignore
  }
  window.location.hash = '#m'
}

/**
 * On first load without a route, phones (installed PWA, or a narrow touch screen) open the mobile
 * shell — unless the user switched to the desktop panel on this device before.
 */
export function shouldAutoEnterMobile(): boolean {
  const h = window.location.hash.replace(/^#\/?/, '')
  if (h !== '') return false
  try {
    if (localStorage.getItem(PREF_KEY) === 'desktop') return false
  } catch {
    // ignore
  }
  const standalone = window.matchMedia?.('(display-mode: standalone)').matches || (navigator as { standalone?: boolean }).standalone === true
  const phone = window.matchMedia?.('(pointer: coarse) and (max-width: 640px)').matches
  return Boolean(standalone || phone)
}
