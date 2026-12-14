import { Loader2 } from 'lucide-react'

/** Sticky save row at the bottom of a settings-center pane whose fields are saved together. */
export function PaneSaveBar({ saving, onSave, disabled, label = '保存设置' }: { saving: boolean; onSave: () => void; disabled?: boolean; label?: string }) {
  return (
    <div className="sticky bottom-0 z-10 -mx-4 -mb-4 flex justify-end border-t border-hairline-soft bg-canvas/95 px-4 py-3 backdrop-blur sm:-mx-5 sm:-mb-5 sm:px-5">
      <button type="button" className="ui-btn ui-btn-primary" onClick={onSave} disabled={saving || disabled}>
        {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
        {label}
      </button>
    </div>
  )
}
