import { useSyncExternalStore } from 'react'

/**
 * Unified page visibility across normal browsers and the Tauri desktop shell.
 *
 * In a browser, `document.hidden` reflects tab switching and minimization. In the desktop app on
 * macOS, hiding the main window to the tray (`NSWindow orderOut:`) does not always flip
 * `document.hidden` reliably, so the shell also pushes `dashbord-desktop:visibility` events.
 *
 * Mirrors the state onto `<html data-page-hidden="1">` so CSS can pause infinite animations while
 * hidden, saving CPU and GPU work in both browser background tabs and the desktop tray.
 */

let desktopHidden = false
const listeners = new Set<() => void>()

export function isPageHidden(): boolean {
  return desktopHidden || (typeof document !== 'undefined' && document.hidden)
}

function syncDom() {
  if (typeof document === 'undefined') return
  if (isPageHidden()) document.documentElement.dataset.pageHidden = '1'
  else delete document.documentElement.dataset.pageHidden
}

function emit() {
  syncDom()
  listeners.forEach((fn) => fn())
}

if (typeof document !== 'undefined') {
  syncDom()
  document.addEventListener('visibilitychange', emit)
}

export function setDesktopHidden(hidden: boolean): void {
  if (desktopHidden === hidden) return
  desktopHidden = hidden
  emit()
}

export function subscribePageVisibility(fn: () => void): () => void {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export function usePageVisible(): boolean {
  return useSyncExternalStore(subscribePageVisibility, () => !isPageHidden())
}
