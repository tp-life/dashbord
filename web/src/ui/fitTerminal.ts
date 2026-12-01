import type { Terminal as XTerm } from '@xterm/xterm'
import type { FitAddon } from '@xterm/addon-fit'

/**
 * Fits an xterm.js instance strictly inside `container` (an unpadded, out-of-flow box).
 * After resizing, verifies the actual rendered `.xterm-screen` and last row bottom edge against
 * `container.getBoundingClientRect().bottom` so the bottom input line is never half-hidden.
 */
export function fitTerminal(term: XTerm, fitAddon: FitAddon, container: HTMLElement): { cols: number; rows: number } | null {
  if (container.clientWidth <= 0 || container.clientHeight <= 0) return null
  const dims = fitAddon.proposeDimensions()
  if (!dims || Number.isNaN(dims.cols) || Number.isNaN(dims.rows)) return null

  const cols = Math.max(2, dims.cols)
  let rows = Math.max(2, dims.rows)

  // Keep a small vertical safety buffer inside the unpadded container for descenders & cursor.
  const core = (term as any)._core
  const cellH: number | undefined = core?._renderService?.dimensions?.css?.cell?.height
  if (typeof cellH === 'number' && cellH > 0) {
    const safeRows = Math.max(2, Math.floor((container.clientHeight - 4) / cellH))
    rows = Math.min(rows, safeRows)
  }

  if (term.cols !== cols || term.rows !== rows) {
    term.resize(cols, rows)
  }

  // Verify actual DOM geometry in case fractional DPR / zoom / font fallback exceeds estimated height.
  const cRect = container.getBoundingClientRect()
  if (cRect.height > 0) {
    for (let guard = 0; guard < 4 && rows > 2; guard++) {
      const screen = term.element?.querySelector<HTMLElement>('.xterm-screen')
      const lastRow = term.element?.querySelector<HTMLElement>('.xterm-rows > :last-child')
      const renderedBottom = Math.max(
        screen ? screen.getBoundingClientRect().bottom : 0,
        lastRow ? lastRow.getBoundingClientRect().bottom : 0,
      )
      if (renderedBottom <= cRect.bottom + 0.5) break
      rows -= 1
      term.resize(cols, rows)
    }
  }

  return { cols: term.cols, rows: term.rows }
}
