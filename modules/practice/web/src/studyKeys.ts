// 学习页只接管未被宿主、浮层或输入控件使用的快捷键。组合输入期间的数字尤其不能误触评分。
/** acceptsStudyKey 接收原生键盘事件，返回当前能否处理页面快捷键。找不到焦点元素时仍检查全局浮层，无异常。 */
export function acceptsStudyKey(e: KeyboardEvent): boolean {
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229 || e.repeat || e.ctrlKey || e.metaKey || e.altKey) return false
  if (document.querySelector('dialog[open], [aria-modal="true"]:not([aria-hidden="true"]), [role="menu"]:not([hidden]), [role="listbox"]:not([hidden])')) return false
  const el = e.target
  if (!(el instanceof HTMLElement)) return true
  if (el.isContentEditable || el.closest('input, textarea, select, [role="textbox"], [role="combobox"], [role="slider"], video, audio, .cm-editor, .monaco-editor')) return false
  // 聚焦按钮时保留空格的原生激活语义。数字仍可用于连续评分。
  return e.code !== 'Space' || !el.closest('button, a, summary, [role="button"]')
}
