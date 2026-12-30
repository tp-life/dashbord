/// <reference path="./formatterAssets.d.ts" />
/** 实验室格式化只处理当前编辑文件。解析器按需从工作台静态资源加载，不读取项目配置、执行源程序或将代码交给外部服务。 */
import type { Language } from './labModel'
import { practiceApi } from './api'

/** formatLabFile 接收语言 language、源码 text 和当前文件名 filename，异步返回格式化文本。
 * Go 使用工作台原有接口，其余语言的解析器和资源均由浏览器按需加载。语法错误或加载失败交给编辑器，原稿不变。
 */
export async function formatLabFile(language: Language, text: string, filename: string): Promise<string> {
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
  // 解析器只获得当前文件，不能读取同名宿主路径，也不从项目目录加载配置。Rust 的模块声明保持原状。
  let formatted: string
  if (language === 'rust') {
    const [dprint, binary] = await Promise.all([import('@dprint/formatter'), import('@dprint/rustfmt/plugin.wasm?url')])
    const response = await fetch(binary.default)
    if (!response.ok) throw Error('Rust 格式化资源加载失败，请连接工作台后重试。')
    const formatter = dprint.createFromBuffer(await response.arrayBuffer())
    formatter.setConfig({}, { edition: '2021' })
    formatted = formatter.formatText({ filePath: filename, fileText: text })
  } else if (language === 'shell') {
    const [shell, binary] = await Promise.all([import('@wasm-fmt/shfmt/shfmt_web.js'), import('@wasm-fmt/shfmt/shfmt.wasm?url')])
    await shell.default(binary.default)
    formatted = shell.format(text, filename, { indent: 2 })
  } else if (language === 'sql') {
    const [sql, binary] = await Promise.all([import('@wasm-fmt/sql_fmt/sql_fmt_web.js'), import('@wasm-fmt/sql_fmt/sql_fmt_bg.wasm?url')])
    await sql.default(binary.default)
    formatted = sql.format(text)
  } else {
    // 头文件也按 C++ 解析，禁止重排 include，避免改变用户依赖的宏定义顺序。
    const [clang, binary] = await Promise.all([import('@wasm-fmt/clang-format/clang-format-web.js'), import('@wasm-fmt/clang-format/clang-format.wasm?url')])
    await clang.default(binary.default)
    formatted = clang.format(text, language === 'java' ? 'Main.java' : 'main.cpp', '{BasedOnStyle: Google, SortIncludes: Never}')
  }
  if (!formatted.trim() && text.trim()) throw Error('格式化未返回有效内容，已保留原稿。')
  if (new TextEncoder().encode(formatted).length > 192 * 1024) throw Error('格式化后超出文件上限，已保留原稿。')
  return formatted && !formatted.endsWith('\n') ? formatted + '\n' : formatted
}
