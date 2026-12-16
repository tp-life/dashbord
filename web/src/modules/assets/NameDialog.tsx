import { useState } from 'react'
import { Dialog, Field } from '../../ui/forms'

/** Asks for one name. Stays open with the error if saving fails. */
export function NameDialog({
  title,
  label,
  hint,
  initial = '',
  confirmLabel = '保存',
  onSubmit,
  onClose,
}: {
  title: string
  label: string
  hint?: string
  initial?: string
  confirmLabel?: string
  onSubmit: (name: string) => Promise<void>
  onClose: () => void
}) {
  const [name, setName] = useState(initial)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const submit = async () => {
    if (!name.trim() || busy) return
    setBusy(true)
    setError('')
    try {
      await onSubmit(name.trim())
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setBusy(false)
    }
  }

  return (
    <Dialog
      onClose={onClose}
      title={title}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!name.trim() || busy} onClick={() => void submit()}>
            {confirmLabel}
          </button>
        </>
      }
    >
      <Field label={label} hint={hint}>
        <input
          className="ui-input"
          value={name}
          autoFocus
          onFocus={(e) => e.target.select()}
          onChange={(e) => setName(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
            e.preventDefault()
            void submit()
          }}
        />
      </Field>
      {error && <div className="text-xs text-rose-500">{error}</div>}
    </Dialog>
  )
}
