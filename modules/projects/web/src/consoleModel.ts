/** 项目控制台的纯展示规则。只接收已脱敏的日志，分类和文件线索都没有执行权限。 */
import type { ScriptRun } from './api'

export const consolePages = ['运行', '日志', '测试', '构建', '问题', '终端'] as const
export type ConsolePage = typeof consolePages[number]

/** 每条运行有独立的浏览状态，游标由服务器提供，不能用浏览器字符数推算 UTF-8 字节位置。 */
export interface ConsoleLog {
  text: string
  offset: number
  truncated: boolean
  search: string
  paused: boolean
  scroll: number
  finished?: boolean
}

/** 返回一个全新的空任务视图，无参数和异常。切换项目时不可复用上个项目的输入状态。 */
export function emptyLog(): ConsoleLog {
  return { text: '', offset: 0, truncated: false, search: '', paused: false, scroll: 0 }
}

/** 接收 text（以换行结尾的脱敏文本）和 limit（正整数，界面字符预算），返回预算内的完整行尾部，无异常。
 * 控制台与本地检查使用不同预算。只从换行符之后读取，避免半个字符或路径残片被当作一条新诊断。 */
export function logTail(text: string, limit: number) {
  const over = text.length - limit
  if (over <= 0) return text
  const split = text.indexOf('\n', over - 1)
  return split < 0 ? '' : text.slice(split + 1)
}

/** 接收 old（前一视图）和 part（脱敏增量）。返回有界文本尾部、游标和截断提示，游标错误时抛错，禁止拼接错位日志。 */
export function appendLog(old: ConsoleLog, part: { next: number; output: string; truncated: boolean; run: Pick<ScriptRun, 'status'> }): ConsoleLog {
  // JSON 响应不受静态类型约束。不能让字符串形式的假值触发重置，或把缺失输出解释成空串。
  if (typeof part.output !== 'string' || typeof part.truncated !== 'boolean' ||
      !['running', 'success', 'error', 'cancelled'].includes(part.run?.status)) throw new Error('日志位置或状态无效，请重新读取')
  const bytes = new TextEncoder().encode(part.output).length
  // 面板只提交之前收到的完整行位置。同一运行持续追加，只有服务端已淘汰旧位置时才允许跳到更晚的起点。
  const start = part.next - bytes
  if (!Number.isSafeInteger(part.next) || (bytes && !part.output.endsWith('\n')) ||
      (part.truncated ? start <= old.offset : start !== old.offset)) throw new Error('日志位置已失效，请重新读取')
  const combined = (part.truncated ? '' : old.text) + part.output
  const text = logTail(combined, 400_000)
  return { ...old, text, truncated: old.truncated || part.truncated || text.length < combined.length, offset: part.next, finished: part.run.status !== 'running' }
}

/** 按 run（当前运行）及 page（筛选页）判定是否显示，无异常。测试与构建只作名称提示，不从自然语言推断执行结果。 */
export function inConsolePage(run: ScriptRun, page: ConsolePage) {
  const text = run.name + ' ' + run.command
  if (page === '测试') return /测试|(?:^|[^\w])(?:test[s]?|spec|pytest|vitest|jest|check|coverage|e2e)(?:[^\w]|$)/i.test(text)
  if (page === '构建') return /构建|编译|打包|(?:^|[^\w])(?:build|compile|bundle|package|dist|make|assemble)(?:[^\w]|$)/i.test(text)
  return true
}

/** 从 line（单行脱敏文字）提取首个仓库相对位置，返回文件与行号或空值。拒绝绝对路径、父级路径和无效行号。 */
export function consoleLocation(line: string) {
  const match = /(?:^|[\s(])((?:\.\/)?[\p{L}\p{N}_@.+/-]{1,512})[:(](\d{1,8})(?=$|[\s:,)])/u.exec(line)
  if (!match || !match[1].includes('.') || match[1].startsWith('/') || match[1].split('/').includes('..') || Number(match[2]) < 1) return
  return { path: match[1], line: Number(match[2]) }
}

/** 按 text（已脱敏日志）、search（普通文本）与 issues（仅问题）返回行投影。数量上限只作用于可点击线索，避免过多节点阻塞界面。 */
export function consoleLines(text: string, search: string, issues: boolean) {
  const needle = search.toLowerCase()
  const selected: string[] = []
  const links: Array<{ path: string; line: number; label: string }> = []
  for (const line of text.split('\n')) {
    if (!line || (needle && !line.toLowerCase().includes(needle))) continue
    const location = consoleLocation(line)
    if (issues && !location && !/\b(?:error|warn(?:ing)?|fatal|failed?|failure|panic|exception|traceback)\b|错误|失败|警告|超时/i.test(line)) continue
    selected.push(line)
    if (location) links.push({ ...location, label: line })
  }
  return { text: selected.join('\n'), count: selected.length, locations: links.slice(-100), total: links.length }
}
