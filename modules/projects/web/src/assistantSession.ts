/** 项目助手的窗口范围与本轮引用只保存在内存。浏览器核对展示和导航，最终权限仍由服务端逐次判断。 */
export type AssistantSession = { project_id: string; task_id: string; revision: string }
export type Kind = 'project' | 'task' | 'note' | 'commit' | 'readme' | 'code' | 'diff'
export type Source = { kind: Kind; file?: string; file_key?: string; id: string; updated_at: string; text: string }
export type Evidence = { session: AssistantSession; sources: Source[] }
export type Answer = Evidence & { inference: string; gaps: string; suggestion: string; answered_at: string }
type Choice = { id: string; at: string }
type Selection = {
  session: AssistantSession; task_id?: string; project: boolean; task: boolean; note: boolean
  commits: Choice[]; pages: Choice[]; code?: { commit: string; file: string; mode: string }; readme?: object
}

/** 接收窗口版本、项目标识与可选任务标识（字符串），返回是否属于当前范围。缺失或旧格式一律拒绝，无异常。 */
export function matchesSession(session: AssistantSession | undefined, project: string, task = '') {
  return !!session && !!project && session.project_id === project && session.task_id === task &&
    typeof session.revision === 'string' && /^[0-9a-f]{64}$/.test(session.revision)
}

/** 接收 input（本次窗口提交的选择）及 evidence（服务端预览），返回资料是否逐项对应，旧服务或来源缺失时返回假。
 * 主笔记与 README 的稳定标识仅在实际取材后可知，预览固定其身份，回答必须与此处的原始精度时间和正文一致。
 */
export function matchesSelection(input: Selection, evidence?: Evidence): evidence is Evidence {
  const session = input.session
  if (!session || !evidence || !matchesSession(evidence.session, session.project_id, input.task_id) ||
      session.task_id !== (input.task_id ?? '') || session.revision !== evidence.session.revision ||
      !Array.isArray(evidence.sources) || !evidence.sources.length) return false

  // 编号依据勾选顺序生成，不能通过集合比较或排序让另一项资料占据原序号。
  let index = 0
  /** 接收种类、可选稳定标识、原始时间及文件键（字符串），只消费下一个位置。格式或身份异常时返回假。 */
  function next(kind: Kind, id?: string, at?: string, fileKey?: string) {
    const item = evidence?.sources[index++]
    if (!item || item.kind !== kind || typeof item.id !== 'string' || !item.id.trim() ||
        typeof item.text !== 'string' || typeof item.updated_at !== 'string' || !Number.isFinite(Date.parse(item.updated_at)) ||
        (id !== undefined && item.id !== id) || (at !== undefined && item.updated_at !== at)) return false
    if (kind === 'readme' && !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(item.id)) return false
    return fileKey ? item.file_key === fileKey && typeof item.file === 'string' && !!item.file.trim()
      : item.file === undefined && item.file_key === undefined
  }
  if (input.project && !next('project', session.project_id)) return false
  if (input.task && (!session.task_id || !next('task', session.task_id))) return false
  for (const commit of input.commits) if (!next('commit', commit.id, commit.at)) return false
  const code = input.code
  if (code) {
    const commit = input.commits.find(item => item.id === code.commit)
    if (!commit || !code.file || (code.mode !== 'code' && code.mode !== 'diff') ||
        !next(code.mode, commit.id, commit.at, code.file)) return false
  }
  if (input.readme && !next('readme')) return false
  if (input.note && (input.pages.length > 0 || !next('note'))) return false
  for (const page of input.pages) if (!next('note', page.id, page.at)) return false
  return index === evidence.sources.length
}

/** 接收 approved（已核对预览）及 answer（回答），返回本轮文字与引用能否展示。任何缺项或替换都丢弃整轮，无异常。 */
export function matchesAnswer(approved: Evidence, answer: Answer) {
  const { session, sources } = approved
  if (!answer || !matchesSession(answer.session, session.project_id, session.task_id) ||
      answer.session.revision !== session.revision || typeof answer.inference !== 'string' ||
      typeof answer.gaps !== 'string' || typeof answer.suggestion !== 'string' ||
      typeof answer.answered_at !== 'string' || !Number.isFinite(Date.parse(answer.answered_at)) ||
      !Array.isArray(answer.sources) || answer.sources.length !== sources.length) return false
  for (const [index, source] of sources.entries()) {
    const item = answer.sources[index]
    if (!item || item.kind !== source.kind || item.id !== source.id || item.file !== source.file ||
        item.file_key !== source.file_key || item.updated_at !== source.updated_at || item.text !== source.text) return false
  }
  return true
}

/** 接收 raw（不可信的停止响应）与 project（停止请求的项目编号），返回是否确认本机该项目已撤权。
 * 不使用布尔值以外的真值，旧版或其他项目的回执统一显示待核实，不会自动重发停止请求。 */
export function matchesStop(raw: unknown, project: string): boolean {
  const result = raw as Record<string, unknown> | null
  return !!project && result?.project_id === project && result.revoked === true
}

/** 接收 expected（请求时已核对的窗口）和 actual（响应中的窗口），返回项目、任务及授权版本是否全部相符。
 * 同一任务在账号或停止代次变化后也会换版。缺失回显的旧服务不能继续交付材料，无异常。 */
export function sameAssistantSession(expected?: AssistantSession, actual?: AssistantSession): boolean {
  return !!expected && !!actual && matchesSession(actual, expected.project_id, expected.task_id) && actual.revision === expected.revision
}

/** 交接文档的范围在请求发出时固定。编辑正文在预览时会脱敏，只有最终下载时才能按原样比较。 */
export type BriefScope = {
  session?: AssistantSession; tree_version: string; level: string; template: string; template_id: string
  instructions: boolean; targets: string
}

/** 接收 result（脱敏文档响应）和 scope（原始选择），返回是否允许展示或另行核对下载，字段不全时返回假。 */
export function matchesBrief(result: BriefScope & { body: string }, scope: BriefScope): boolean {
  return !!result && sameAssistantSession(scope.session, result.session) && !!scope.tree_version &&
    result.tree_version === scope.tree_version && result.level === scope.level && result.template === scope.template &&
    result.template_id === scope.template_id && result.instructions === scope.instructions && result.targets === scope.targets &&
    typeof result.body === 'string' && !!result.body.trim()
}
