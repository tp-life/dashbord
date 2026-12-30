/// <reference path="./formatterAssets.d.ts" />
/** 实验室格式化只处理当前编辑文件。解析器按需从工作台静态资源加载，不读取项目配置、执行源程序或将代码交给外部服务。 */
import type { Language } from './labModel'
import { practiceApi } from './api'

/** formatLabFile 接收语言 Language 和源码 string，异步返回整理后的 string。
 * Go 使用已有工作台接口，Python 和两种脚本使用浏览器内解析器。超限、语法或资源加载异常交给编辑器，禁止偷偷改用外部服务。
 */
export async function formatLabFile(language: Language, text: string): Promise<string> {
  // 与服务端整个项目的上限一致，避免错误粘贴大文件后阻塞页面解析。
  if (new TextEncoder().encode(text).length > 192 * 1024) throw Error('文件超过 192 KiB，请先缩短源码。')
  if (language === 'go') return (await practiceApi.formatGo('lab', text)).code
  if (language === 'python') {
    // 显式传入构建后的资源地址，开发环境预打包后胶水文件与原始二进制不一定在同一目录。
    const [ruff, binary] = await Promise.all([import('@astral-sh/ruff-wasm-web'), import('@astral-sh/ruff-wasm-web/ruff_wasm_bg.wasm?url')])
    await ruff.default({ module_or_path: binary.default })
    const workspace = new ruff.Workspace({}, ruff.PositionEncoding.Utf16)
    try { return workspace.format(text) }
    finally { workspace.free() }
  }
  if (language === 'javascript' || language === 'typescript') {
    const [prettier, estree, parser] = await Promise.all([
      import('prettier/standalone'), import('prettier/plugins/estree'),
      language === 'typescript' ? import('prettier/plugins/typescript') : import('prettier/plugins/babel'),
    ])
    return prettier.format(text, {
      parser: language === 'typescript' ? 'typescript' : 'babel',
      plugins: [estree.default, parser.default], embeddedLanguageFormatting: 'off',
    })
  }
  // 扩展语言仅统一行分隔，不清除尾行内容或折叠空行，避免改变脚本中的多行文本。
  const normalized = text.replace(/\r\n/g, '\n')
  return normalized && !normalized.endsWith('\n') ? normalized + '\n' : normalized
}
