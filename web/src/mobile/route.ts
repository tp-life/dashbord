/**
 * Mobile shell routes live under "#m": "#m" (记录), "#m/notes" (笔记列表), "#m/notes/<id>" (编辑).
 * The desktop shell ignores "#m…" (readHash returns no module), so both shells share one page.
 */

export type MobileRoute = { page: 'capture' } | { page: 'notes' } | { page: 'note'; id: string }

const PREF_KEY = 'dashbord_mobile_pref'

export function isMobileHash(hash = window.location.hash): boolean {
  return /^#\/?m(\/|$)/.test(hash)
}

export function readMobileRoute(hash = window.location.hash): MobileRoute {
  const [, section = '', id = ''] = hash.replace(/^#\/?/, '').split('/')
  if (section === 'notes' && id) return { page: 'note', id: decodeURIComponent(id) }
  if (section === 'notes') return { page: 'notes' }
  return { page: 'capture' }
}

export function mobileHref(r: MobileRoute): string {
  if (r.page === 'notes') return '#m/notes'
  if (r.page === 'note') return `#m/notes/${encodeURIComponent(r.id)}`
  return '#m'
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
