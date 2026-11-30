import { useCallback, useState, type ReactNode } from 'react'
import { Check, Copy } from 'lucide-react'
import { useShell } from '../../../shell/context'

export { Dialog, Field, SettingRow, Switch } from '../../../ui/forms'

/** Copies text and reports through the global toast. */
export function useCopy() {
  const { notify } = useShell()
  return useCallback(
    async (text: string, msg = '已复制') => {
      try {
        await navigator.clipboard.writeText(text)
        notify(msg)
      } catch {
        notify('复制失败：浏览器未授予剪贴板权限', true)
      }
    },
    [notify],
  )
}



/** A copyable command / value block. */
export function Snippet({ label, text, multiline, copyMsg }: { label?: string; text: string; multiline?: boolean; copyMsg?: string }) {
  const copy = useCopy()
  const [done, setDone] = useState(false)
  return (
    <div>
      {label && <div className="mb-1.5 text-[12px] font-medium text-muted">{label}</div>}
      <div className="group flex items-start gap-2 rounded-md border border-hairline bg-surface px-3 py-2">
        {multiline ? (
          <pre className="m-0 min-w-0 flex-1 whitespace-pre-wrap break-all font-mono text-[12px] leading-relaxed text-ink">{text}</pre>
        ) : (
          <code className="min-w-0 flex-1 break-all font-mono text-[12px] leading-relaxed text-ink">{text}</code>
        )}
        <button
          type="button"
          aria-label="复制"
          onClick={async () => {
            await copy(text, copyMsg)
            setDone(true)
            setTimeout(() => setDone(false), 1200)
          }}
          className="ui-icon-btn -my-1 -mr-1.5 h-7 w-7 shrink-0"
        >
          {done ? <Check className="h-3.5 w-3.5 text-tone-ok" /> : <Copy className="h-3.5 w-3.5" />}
        </button>
      </div>
    </div>
  )
}



/** Small inline "label: value" metadata. */
export function Meta({ k, children }: { k: string; children: ReactNode }) {
  return (
    <span className="text-[12px] text-muted">
      {k} <span className="text-body">{children}</span>
    </span>
  )
}
