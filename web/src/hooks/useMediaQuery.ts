import { useEffect, useState } from 'react'

/** Below this width the module panel floats over the content (see ShellApi.compactLayout). */
export const COMPACT_QUERY = '(max-width: 1023.98px)'

/** Below this width the shell switches to mobile navigation (drawer + bottom tab bar, full-width canvas). */
export const MOBILE_QUERY = '(max-width: 767.98px)'

export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(() => (typeof window !== 'undefined' && window.matchMedia ? window.matchMedia(query).matches : false))
  useEffect(() => {
    if (!window.matchMedia) return
    const mql = window.matchMedia(query)
    const on = () => setMatches(mql.matches)
    on()
    mql.addEventListener('change', on)
    return () => mql.removeEventListener('change', on)
  }, [query])
  return matches
}
