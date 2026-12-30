/** 为节点地址和控制面注册命令提供本模块复制操作。提示中不回显预授权密钥或注册命令。 */
import { Copy } from 'lucide-react'
import { copyText } from '@workbench/ui'
import { useShellChrome } from '@workbench/shell'

/** 接收 text（string，待复制内容）、label（可选 string，按钮说明），返回复制按钮，失败给出手工复制提示。 */
export function CopyText({ text, label }: { text: string; label?: string }) {
  const { notify } = useShellChrome()
  /** 无参数，返回 Promise<void>。浏览器拒绝写入时不将私密内容写入日志。 */
  const copy = async () => {
    const ok = await copyText(text).catch(() => false)
    notify(ok ? '已复制' : '复制失败，请手动复制', !ok)
  }
  return (
    <button className="inline-flex items-center gap-1 rounded p-1 text-muted hover:text-ink" type="button"
      onClick={() => void copy()} aria-label={label || '复制'} title={label || '复制'}>
      <Copy className="h-3 w-3" />{label}
    </button>
  )
}
