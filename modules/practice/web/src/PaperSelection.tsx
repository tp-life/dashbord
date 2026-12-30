/** 组卷时筛选仅改变候选列表。题序、筛选和关键字暂存本页，确认后只保存用户核对过的题目版本号。 */
import { kinds, type Question } from './ExerciseFields'

/** 学科筛选值与名称分离，避免用户真的取名“未分类”时与旧题混在一起。 */
export type PaperFilter = { subject: string; kind: string; text: string }
export const allQuestions: PaperFilter = { subject: '', kind: '', text: '' }

/** subjectKey 接收题目版本 q 和内置起点题号集合 starter，返回筛选键，无异常。
 * 旧版内置题的同步内容已固定，只在界面上归类，禁止回写原始版本或从私人资料名推算学科。 */
function subjectKey(q: Question, starter: Set<string>) {
  const name = q.subject || (starter.has(q.id) ? 'Go 编程' : '')
  return name ? 'name:' + name : 'none'
}

/** subjectLabel 接收字符串分类键 key，返回供界面显示的学科名；旧题未标注时保留可选分组，无异常。 */
export function subjectLabel(key: string) {
  return key === 'none' ? '未标注学科' : key.slice(5)
}

/** paperSelection 接收完整题库 catalog、内置题号 starter、已选版本号顺序 picked 和页面筛选 filter。
 * 返回按版本号的索引、筛选结果和当前试卷。查不到的版本原位留空，避免刷新后擅自改题或移除。 */
export function paperSelection(catalog: Question[], starter: string[], picked: string[], filter: PaperFilter) {
  const seeds = new Set(starter)
  const index = new Map(catalog.map((q) => [q.id, q]))
  const keys = new Map(catalog.map((q) => [q.id, subjectKey(q, seeds)]))
  const subjects = [...new Set(keys.values())].sort((a, b) => subjectLabel(a).localeCompare(subjectLabel(b), 'zh-CN'))
  const text = filter.text.trim().toLowerCase()
  const candidates = catalog.filter(
    (q) =>
      (!filter.subject || keys.get(q.id) === filter.subject) &&
      (!filter.kind || q.kind === filter.kind) &&
      (!text || q.prompt.toLowerCase().includes(text)),
  )
  const rows = picked.map((id) => ({ id, q: index.get(id), label: subjectLabel(keys.get(id) ?? 'none') }))
  return { subjects, candidates, rows, keys, stale: rows.some((row) => !row.q) }
}

/** QuestionFilters 接收筛选项 filter、可用学科键 subjects、匹配数量 count 与更新回调 change，返回组合筛选。
 * 当另一端修订了最后一题时保留旧筛选和空结果，不会因条件失效而突然选中其他学科。 */
export function QuestionFilters({
  filter,
  subjects,
  count,
  change,
}: {
  filter: PaperFilter
  subjects: string[]
  count: number
  change: (next: PaperFilter) => void
}) {
  return (
    <div className="mt-3 flex flex-wrap items-center gap-2 text-sm">
      <select
        className="ui-select min-w-0 max-w-full"
        aria-label="按学科选题"
        value={filter.subject}
        onChange={(e) => change({ ...filter, subject: e.target.value })}
      >
        <option value="">全部学科</option>
        {filter.subject && !subjects.includes(filter.subject) && (
          <option value={filter.subject}>{subjectLabel(filter.subject)} · 暂无题目</option>
        )}
        {subjects.map((key) => (
          <option key={key} value={key}>
            {subjectLabel(key)}
          </option>
        ))}
      </select>
      <select
        className="ui-select min-w-0 max-w-full"
        aria-label="按题型选题"
        value={filter.kind}
        onChange={(e) => change({ ...filter, kind: e.target.value })}
      >
        <option value="">全部题型</option>
        {Object.entries(kinds).map(([id, label]) => (
          <option key={id} value={id}>
            {label}
          </option>
        ))}
      </select>
      <input
        className="ui-input min-w-0 flex-1"
        aria-label="搜索题面"
        type="search"
        placeholder="搜索题面"
        value={filter.text}
        onChange={(e) => change({ ...filter, text: e.target.value })}
      />
      <span className="text-xs text-muted" role="status">
        匹配 {count} 题
      </span>
      {(filter.subject || filter.kind || filter.text) && (
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => change(allQuestions)}>
          重置选题条件
        </button>
      )}
    </div>
  )
}

/** SelectedPaper 接收当前题序 selection、关联知识点标志 linked 和重排回调 change。返回开卷前的版本核对区。
 * 失效版本须主动移除或重选。跨学科可共享一个知识点，但应让用户先核对整卷的证据归属。 */
export function SelectedPaper({
  selection,
  linked,
  change,
}: {
  selection: ReturnType<typeof paperSelection>
  linked: boolean
  change: (ids: string[]) => void
}) {
  const { rows, stale } = selection
  if (!rows.length) return null
  const subjects = [...new Set(rows.filter((row) => row.q).map((row) => row.label))]
  /** move 接收原序号 i 和位移 delta（数字），只交换相邻两题，无返回值；已在边界时忽略重复点击。 */
  function move(i: number, delta: -1 | 1) {
    const ids = rows.map((row) => row.id)
    if (!ids[i + delta]) return
    ids.splice(i + delta, 0, ...ids.splice(i, 1))
    change(ids)
  }
  return (
    <section aria-label="本卷题序" className="mb-3 space-y-2 rounded-lg border border-hairline p-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <strong>已选 {rows.length} / 50 题</strong>
        <span className="min-w-0 flex-1 break-words text-muted">{subjects.join('、')}</span>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => change([])}>
          清空已选
        </button>
      </div>
      {stale && <p role="alert">有题目版本已失效或尚未同步，请等待同步或移除后重新选择。</p>}
      {linked && subjects.length > 1 && <p>本卷共用一个知识点和使用场景。若题目考查不同知识点，可改选自由练习，交卷后逐题关联。</p>}
      <ol className="max-h-60 divide-y divide-hairline overflow-y-auto">
        {rows.map(({ id, q, label }, i) => (
          <li key={id} className="flex flex-wrap items-center gap-2 py-2">
            <span className="min-w-0 flex-1 break-words">
              {i + 1}.{' '}
              {q ? label + ' · ' + kinds[q.kind] + ' · 第 ' + q.version + ' 版　' + q.prompt : '不可用 · ' + id.slice(0, 8)}
            </span>
            <div className="flex gap-1">
              <button
                type="button"
                aria-label={'上移第 ' + (i + 1) + ' 题'}
                className="ui-btn ui-btn-sm"
                disabled={!i}
                onClick={() => move(i, -1)}
              >
                上移
              </button>
              <button
                type="button"
                aria-label={'下移第 ' + (i + 1) + ' 题'}
                className="ui-btn ui-btn-sm"
                disabled={i === rows.length - 1}
                onClick={() => move(i, 1)}
              >
                下移
              </button>
              <button
                type="button"
                aria-label={'移除第 ' + (i + 1) + ' 题'}
                className="ui-btn ui-btn-sm"
                onClick={() => change(rows.filter((row) => row.id !== id).map((row) => row.id))}
              >
                移除
              </button>
            </div>
          </li>
        ))}
      </ol>
    </section>
  )
}
