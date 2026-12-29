/** 仅当窄屏当前编辑器获得焦点时显示的快捷栏。视口与焦点均为短期界面状态，不同步、不备份。 */
import { useEffect, useState, type RefObject } from 'react'
import { richEditor } from './useReadingPosition'
import { IS_MAC, useShell } from './runtime'

/** 使用 props（当前纸面、页面 ID、AI 授权状态和保存文本）生成软键盘上方的操作栏，返回 JSX 或 null。视口 API 不可用时保留底部安全区。 */
export function MobileEditorBar({sheet,id,allowAI,status}:{
  sheet: RefObject<HTMLElement | null>;id:string;allowAI:boolean;status:string
}) {
  const [bottom,setBottom]=useState<number|null>(null)
  const {notify}=useShell()
  useEffect(()=>{
    const root=sheet.current
    const visible=window.visualViewport
    if(!root)return
    /** 无参数、无返回值。软键盘开合和横竖屏旋转后重算遮挡，工具条只归属当前获得焦点的窗格。 */
    function update() {
      const el=document.activeElement
      if(!matchMedia('(max-width: 767px)').matches || !root?.contains(el) || !el?.matches('.ProseMirror,.note-source')) {
        setBottom(null)
        return
      }
      const inset=visible ? Math.max(0,innerHeight-visible.height-visible.offsetTop) : 0
      setBottom(inset)
      // 富文本光标由浏览器绘制，键盘尺寸变化时补偿工具条高度，避免最后一行被遮挡。
      const range=window.getSelection()
      if(visible && range?.rangeCount && root.contains(range.anchorNode)){
        const top=range.getRangeAt(0).getBoundingClientRect().bottom
        const offset=top-(visible.height+visible.offsetTop-64)
        if(offset>0)el.closest('.note-writing,.notes-pane[data-split],main')?.scrollBy({top:offset})
      }
    }
    update()
    document.addEventListener('focusin',update)
    document.addEventListener('focusout',update)
    window.addEventListener('resize',update)
    visible?.addEventListener('resize',update)
    visible?.addEventListener('scroll',update)
    return ()=>{
      document.removeEventListener('focusin',update)
      document.removeEventListener('focusout',update)
      window.removeEventListener('resize',update)
      visible?.removeEventListener('resize',update)
      visible?.removeEventListener('scroll',update)
    }
  },[sheet])
  if(bottom===null)return null
  /** 执行 action（string，快捷栏动作），无返回值。复用当前编辑器的输入及撤销通道，空选区或无大纲给出提示。 */
  function run(action:string) {
    const root=sheet.current
    if(!root)return
    const source=root.querySelector<HTMLTextAreaElement>('.note-source')
    const editor=richEditor(root)
    const selected=source ? source.value.slice(source.selectionStart,source.selectionEnd) : window.getSelection()?.toString()
    if(action==='AI'){
      if (allowAI) window.dispatchEvent(new CustomEvent('notes:ask-selection',{detail:{id,text:selected||''}}))
      return
    }
    if(action==='大纲'){
      const outline=root.closest('[data-note-pane]')?.querySelector<HTMLButtonElement>('button[aria-label="大纲"]')
      if(outline)outline.click()
      else notify('当前模式下没有可用的章节大纲')
      return
    }
    if(action==='插入'){
      if(source)document.execCommand('insertText',false,'\n- ')
      else editor?.chain().focus().insertContent('/').run()
      return
    }
    if(action==='链接'&&!selected){notify('请先选择要添加链接的文字');return}
    if(action==='加粗'&&editor)editor.chain().focus().toggleBold().run()
    else {
      const key=action==='加粗'?'b':'k'
      ;(source??editor?.view.dom)?.dispatchEvent(new KeyboardEvent('keydown',{key,code:'Key'+key.toUpperCase(),bubbles:true,cancelable:true,metaKey:IS_MAC,ctrlKey:!IS_MAC}))
    }
  }
  return <div role="toolbar" aria-label="移动编辑工具" className="fixed inset-x-0 z-40 flex items-center justify-center gap-0.5 overflow-x-auto border-t border-hairline bg-canvas p-1 shadow-lg md:hidden"
    style={{bottom,paddingBottom:bottom ? 4 : 'calc(.25rem + env(safe-area-inset-bottom))'}}
    onPointerDown={event=>event.preventDefault()}>
    {['插入','加粗','链接',...(allowAI?['AI']:[]),'大纲'].map(action=><button key={action} type="button" onClick={()=>run(action)} className="ui-btn ui-btn-sm ui-btn-ghost shrink-0">{action}</button>)}
    <span className="max-w-[95px] truncate text-[11px] text-muted" title={status}>{status}</span>
  </div>
}
