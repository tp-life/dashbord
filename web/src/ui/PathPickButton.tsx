import { FileSearch, FolderOpen } from 'lucide-react'
import { isDesktop, pickPath } from '../shell/desktop'

/**
 * Opens a local directory chooser: the desktop app's native dialog when available, otherwise
 * `fallback` (the panel's own server-side folder browser). Resolves the native pick into `onPick`.
 */
export function chooseDirectory(opts: { current?: string; title?: string; onPick: (path: string) => void; fallback: () => void }) {
  if (!isDesktop()) {
    opts.fallback()
    return
  }
  pickPath({ directory: true, title: opts.title, defaultPath: opts.current })
    .then((p) => p && opts.onPick(p))
    .catch(() => opts.fallback())
}

/**
 * A native file / folder picker button that only renders in the desktop app (docs/plans/desktop-app.md
 * §5.3). Place it next to a path input; in a browser the input alone remains.
 */
export function PathPickButton({
  directory = false,
  current,
  title,
  onPick,
  className = 'ui-btn shrink-0',
}: {
  directory?: boolean
  current?: string
  title?: string
  onPick: (path: string) => void
  className?: string
}) {
  if (!isDesktop()) return null
  const Icon = directory ? FolderOpen : FileSearch
  const label = title || (directory ? '选择目录' : '选择文件')
  return (
    <button
      type="button"
      className={className}
      title={label}
      aria-label={label}
      onClick={() => {
        void pickPath({ directory, title: label, defaultPath: current }).then((p) => p && onPick(p))
      }}
    >
      <Icon className="h-3.5 w-3.5" />
    </button>
  )
}
