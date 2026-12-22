/*
 * Old addresses the shell no longer serves, rewritten in place (history.replaceState, no history
 * entry) on startup and on every hashchange.
 *
 * The standalone phone shell ("#m/...") was removed in favour of the main shell's phone layout
 * (docs/plans/shell-convergence.md §6 C1). Its routes map to the main-shell page showing the same
 * content: bookmarks and home-screen shortcuts keep working.
 */

/** The main-shell address for a legacy one, or null when `hash` needs no rewrite. */
export function rewriteLegacyHash(hash: string): string | null {
  const raw = hash.replace(/^#\/?/, '')
  if (raw !== 'm' && !raw.startsWith('m/')) return null
  const [, section = '', a = '', b = ''] = raw.split('/')
  if (section === 'notes') return a ? `#notes/${a}` : '#notes'
  if (section === 'agenda') return '#schedule'
  if (section === 'read') {
    if (a === 'a' && b) return `#rss/all/${b}`
    if (a === 'market') return '#market'
    return '#rss'
  }
  // "#m" was the phone shell's quick-capture page.
  return '#home'
}

function apply() {
  const next = rewriteLegacyHash(window.location.hash)
  if (next) window.history.replaceState(null, '', next)
}

let installed = false

/**
 * Rewrites the current address and keeps rewriting on hashchange. Call before the app renders: the
 * listener must run ahead of the shell's own hashchange handlers, which then read the new address.
 */
export function installLegacyRedirects() {
  if (installed) return
  installed = true
  apply()
  window.addEventListener('hashchange', apply)
}
