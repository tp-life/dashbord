import { Dialog } from './runtime'

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent)
const MOD = isMac ? '⌘' : 'Ctrl+'
const ALT = isMac ? '⌥' : 'Alt+'

const SHORTCUT_ROWS: { keys: string; desc: string }[] = [
  { keys: `${MOD}S`, desc: '立即保存当前笔记' },
  { keys: `${MOD}⇧F`, desc: '打开全库检索与批量替换面板' },
  { keys: `${MOD}${ALT}N`, desc: '新建一篇笔记' },
  { keys: `${MOD}${ALT}D`, desc: '打开今日每日笔记' },
  { keys: `${MOD}K`, desc: '选区插入链接（无选区时打开全局命令面板）' },
  { keys: `${MOD}J`, desc: '打开工作台副驾驶（Copilot）' },
  { keys: `${MOD}/`, desc: '显示本快捷键速查表' },
  { keys: 'Esc', desc: '关闭弹窗或退出专注写作模式（不丢输入）' },
]

export function ShortcutsHelpDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onClose={onClose} title="笔记快捷键速查">
      <div className="space-y-1.5">
        {SHORTCUT_ROWS.map((row) => (
          <div key={row.keys} className="flex items-center justify-between gap-3 rounded-md border border-hairline-soft bg-surface/40 px-3 py-2 text-[13px]">
            <span className="text-body">{row.desc}</span>
            <kbd className="shrink-0 rounded border border-hairline bg-canvas px-2 py-0.5 font-mono text-[12px] text-ink">{row.keys}</kbd>
          </div>
        ))}
      </div>
    </Dialog>
  )
}
