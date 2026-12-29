import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { useFeatures, openTerminalEvent, type OpenTerminalRequest } from '@workbench/shell'
import type { TermSession } from '../components/TerminalDock'

const TerminalDock = lazy(() => import('../components/TerminalDock'))
const RemoteSessionCenter = lazy(() => import('@workbench-modules/remoteaccess/SessionCenter').then((m) => ({ default: m.SessionCenter })))

/**
 * SSH terminals of the panel (useShell().openTerminal): sessions survive module and tab switches and
 * minimize to chips in the corner dock. The shell forwards open requests as a window event.
 */
export function TerminalHost() {
  const { enabled } = useFeatures()
  const [terms, setTerms] = useState<TermSession[]>([])
  const [activeTerm, setActiveTerm] = useState<string | null>(null)
  const termCmdSeqRef = useRef(1)
  useEffect(() => {
    const onOpen = (e: Event) => {
      const { host, opts } = (e as CustomEvent<OpenTerminalRequest>).detail
      const key = `${host.id}|${opts?.cwd || ''}`
      const pendingCommand = opts?.command ? { text: opts.command, seq: termCmdSeqRef.current++ } : undefined
      setTerms((list) => {
        const idx = list.findIndex((t) => t.key === key)
        if (idx === -1) {
          return [...list, { key, host, cwd: opts?.cwd, label: opts?.label, pendingCommand }]
        }
        if (!pendingCommand) return list
        const next = [...list]
        next[idx] = { ...next[idx], host, pendingCommand }
        return next
      })
      setActiveTerm(key)
    }
    const ev = openTerminalEvent()
    window.addEventListener(ev, onOpen)
    return () => window.removeEventListener(ev, onOpen)
  }, [])
  const closeTerminal = useCallback((key: string) => {
    setTerms((list) => list.filter((t) => t.key !== key))
    setActiveTerm((k) => (k === key ? null : k))
  }, [])
  const minimizeTerminal = useCallback(() => setActiveTerm(null), [])
  return (
    <Suspense fallback={null}>
      {enabled('network') && enabled('remote_access') && <RemoteSessionCenter />}
      {terms.length > 0 && (
        <TerminalDock sessions={terms} activeKey={activeTerm} onActivate={setActiveTerm} onMinimize={minimizeTerminal} onClose={closeTerminal} inlineChips />
      )}
    </Suspense>
  )
}
