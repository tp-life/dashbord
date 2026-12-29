/** 平台快捷键速查和改键。录制仅影响临时映射，只有明确保存或还原才通过 notes 偏好同步。 */
import { useState } from 'react'
import { Dialog } from './runtime'
import { actions, labels, chordOf, formatChord, platform, shortcutError, type Action, type KeyMap } from './editorShortcuts'

/** 按 props（平台映射、关闭及保存回调）渲染对话框，返回 JSX，校验和保存错误在原位显示。 */
export function ShortcutsHelpDialog({ keys, save, onClose }: {
  keys: KeyMap; save: (next: KeyMap | null) => Promise<void>; onClose: () => void
}) {
  const [draft, setDraft] = useState(keys)
  const [record, setRecord] = useState<Action | null>(null)
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const conflict = shortcutError(draft)
  /** 写入 next（KeyMap 或 null，当前设置或默认值），返回 Promise<void>，失败时保留用户录入。 */
  async function submit(next:KeyMap | null) {
    setBusy(true)
    try {
      await save(next)
      onClose()
    } catch (e) {
      setMessage((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open onClose={onClose} title="笔记快捷键速查" footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={() => void submit(null)}>恢复默认</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !!conflict} onClick={() => void submit(draft)}>保存快捷键</button>
    </>}>
      <p className="mb-3 text-[12px] text-muted">{platform === 'mac' ? 'macOS' : platform === 'linux' ? 'Linux' : 'Windows'} · 点击按键后录入新组合，同平台设备随笔记同步。系统拦截的组合可改用菜单。</p>
      <div className="space-y-1.5">
        {actions.map(action => (
          <div key={action} className="flex items-center justify-between gap-3 rounded-md border border-hairline-soft px-3 py-1.5 text-[13px]">
            <span>{labels[action]}</span>
            <button type="button" aria-label={'设置'+labels[action]+'快捷键'} aria-pressed={record===action}
              className="ui-btn ui-btn-sm font-mono" onClick={() => {setRecord(action); setMessage('')}}
              onBlur={() => setRecord(null)}
              onKeyDown={event => {
                if (record!==action || event.nativeEvent.isComposing || event.key==='Tab') return
                event.preventDefault()
                event.stopPropagation()
                if (event.key==='Escape') { setRecord(null); return }
                if (['Meta','Alt','Control','Shift'].includes(event.key)) return
                const key = chordOf(event.nativeEvent)
                if (!key) { setMessage('请使用主修饰键搭配字母、数字或斜线'); return }
                setDraft({...draft, [action]: key})
                setRecord(null)
                setMessage('')
              }}>{record===action ? '按下组合键…' : formatChord(draft[action])}</button>
          </div>
        ))}
        <div className="text-[12px] text-muted">{formatChord('Mod+K')} 选区链接或命令面板 · {formatChord('Mod+J')} 副驾驶 · Esc 关闭弹窗或退出专注</div>
        {(conflict || message) && <p role="alert" className="text-[12px] text-tone-error">{conflict || message}</p>}
      </div>
    </Dialog>
  )
}
