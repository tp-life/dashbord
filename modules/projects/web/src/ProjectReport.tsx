/** 项目复盘只在用户选择后生成。规则生成不依赖模型，只有主动选择的人工段落可另行确认润色。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, Card, openLink, useFeatures, useLiveEvent, useShell } from './runtime'
import { planApi, projectsApi, releaseApi, type Iteration, type ReleaseEntry } from './api'
import type { ProjectRunStats } from './contract'
import { ReportPlanSources, type PlanSource } from './ReportPlanSources'
import { applyRisk, retainedRisk, type AdoptedRisk } from './reportRiskDraft'
import { ReportRiskReview, readRiskReview, type RiskRange, type RiskReview } from './ReportRiskReview'
import { ReportArchive } from './ReportArchive'
import { ReportCI } from './ReportCI'
import { ReportPolish } from './ReportPolish'
import { ReportEvidence, type Evidence } from './ReportEvidence'
import { matchesNoteTree } from './knowledgePage'
import { notesLink } from './notesLink'
import { useResourceSuspension } from './useResourceVisibility'
import { matchesReportWindow, type ReportWindow } from './reportWindow'
import { operationId } from './taskRequests'

const kinds = {
  day: '日报', week: '周报', month: '月报', iteration: '迭代报告',
  release: '版本报告', incident: '故障复盘', archive: '归档报告',
}
type Preview = ReportWindow & { archive_revision?: string; risk_revision?: string; risk_review?: RiskReview; plan_links?: PlanSource[]; plan_revision?: string; title: string; body: string; root: string; local?: Evidence[]; script_window?: { from: string; to: string }; can_polish?: boolean; ci_revision?: string }
type Draft = { risk?: AdoptedRisk; next: string; reflection: string; details?: Record<string, string> }

// 仅用户手写或逐条采纳的事实进入下列栏目。未填写时明确标记，不能从缓存和产物推断发布、恢复或回退结果。
const prompts: Record<string, string[]> = {
  month: ['计划偏差与原因', '里程碑验收与依据', '风险变化及处置'],
  iteration: ['计划偏差与原因', '结转跟进', '里程碑验收与依据', '风险变化及处置'],
  release: ['CI 结论', '产物与校验依据', '发布结果', '回退情况'],
  incident: ['故障时间线', '影响范围', '证据与原因', '处置过程', '恢复验证', '后续任务'],
  archive: ['里程碑验收与依据', '运行资源处置', '确认保留的资料索引', '遗留工作接手人'],
}

/** 接收 zone（所选时区字符串），返回当地日历日期。无法识别的时区由浏览器抛出异常，调用方只传系统时区或 UTC。 */
function today(zone: string) {
  const parts = new Intl.DateTimeFormat('en-CA', { timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts()
  return ['year', 'month', 'day'].map(key => parts.find(part => part.type === key)?.value).join('-')
}

/** 接收 project（项目标识）和 stats（可选的部署摘要），返回期间选择、可编辑反思与导出操作。失败保留用户输入，不自动重试外部写入。 */
export function ProjectReport({ project, stats }: { project: string; stats?: ProjectRunStats }) {
  const notes = useFeatures().enabled('notes')
  const { notify } = useShell()
  const local = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [kind, setKind] = useState('week')
  const [zone, setZone] = useState(local)
  const [day, setDay] = useState(() => today(local))
  const [end, setEnd] = useState(day)
  const [iterations, setIterations] = useState<Iteration[]>([])
  const [iteration, setIteration] = useState('')
  const [revision, setRevision] = useState(0)
  const [plans, setPlans] = useState<ReleaseEntry[]>([])
  const [plan, setPlan] = useState('')
  const [base, setBase] = useState('')
  const selected = plans.find(row => row.id === plan)
  const baseOptions = selected ? plans.filter(row => row.plan.target === selected.plan.target && row.plan.sha !== selected.plan.sha) : []
  const missingBase = !!base && !baseOptions.some(row => row.id === base)
  const [preview, setPreview] = useState<Preview>()
  // 反思按报告范围隔离。切换日期或迭代后不能把上一份反思误存到新报告，切回来仍能继续编辑。
  const [drafts, setDrafts] = useState<Record<string, Draft>>({})
  const draftOwner = useRef('')
  const [approved, setApproved] = useState(false)
  const [busy, setBusy] = useState(false)
  const sequence = useRef(0)
  // 未确认回执只在本组件内保留操作号和版本，撤下预览后不额外缓存报告正文，也不参与同步或备份。
  const operation = useRef<{ id: string; scope: string } | null>(null)
  const navigation = useRef(0)
  const saving = useRef(false)
  const range = ['archive', 'release', 'incident'].includes(kind)
  const draftKey = JSON.stringify([preview?.draft_scope, project, kind, zone, kind === 'iteration' ? iteration : day, range ? end : '', kind === 'release' ? [plan, base] : null])
  const { next, reflection, risk, details = {} }: Draft = drafts[draftKey] || { next: '', reflection: '' }
  const fields = prompts[kind] || []
  const riskRange: RiskRange | undefined = kind === 'month' || kind === 'iteration' ? { project, kind, zone, day, iteration } : undefined
  const riskField = '风险变化及处置'
  const riskText = details[riskField] || ''
  const retained = retainedRisk(riskText, risk)
  const staleRisk = !!retained && (retained.revision !== preview?.risk_review?.revision || retained.candidate !== preview?.risk_review?.candidate)
  const receiptField = kind === 'release' ? '发布结果' : kind === 'incident' ? '故障时间线' : ''
  const additions = fields.map(label => '\n## ' + label + '\n\n' + (details[label]?.trim() || '待补充') + '\n').join('')

  /** 接收 patch（本范围人工修改），无返回值或网络错误。任何修改都撤销旧确认与操作标识，避免不同正文共用回执。 */
  function editDraft(patch: Partial<Draft>) {
    operation.current = null
    setApproved(false)
    setDrafts(previous => ({ ...previous, [draftKey]: { next, reflection, risk, details, ...patch } }))
  }
  /** 接收 field（当前报告栏目）和 text（用户明确采纳的摘要或平台证据），无返回值或异常。只追加已核对的文字，不覆盖已有结论。 */
  function appendFact(field: string, text: string) {
    const previous = details[field] || ''
    if (!fields.includes(field) || previous.includes(text)) return
    editDraft({ details: { ...details, [field]: previous + (previous ? '\n' : '') + '- ' + text } })
  }

  const body = preview ? preview.body + additions + '\n## 下一步\n\n' + (next.trim() || '待补充') +
    '\n\n## 人工反思\n\n' + (reflection.trim() || '待补充') + '\n' : ''

  /** 无参数或返回值。撤下正文并撤销确认与在途读取，重新预览同一份报告时仍需核对未确认的保存。 */
  function clearPreview() {
    sequence.current++
    setPreview(undefined)
    setApproved(false)
  }

  /** 无参数或返回值。切换输入、授权或收到明确的完成回执时结束原操作，下一份报告独立保存。 */
  function invalidate() {
    clearPreview()
    operation.current = null
  }

  /** 无参数或返回值。权限或来源改变时释放核对页，保留用户在这份报告中已写的反思，下一次必须重新生成。 */
  function expireRisks() {
    invalidate()
    notify('风险来源或期间已变化，请重新生成报告', true)
  }

  /** 无参数，返回核对与采纳完成的 Promise。只采纳重新读取后与当前展示一致的整期固定摘要。
   * 读取期间锁定报告输入，项目切换、权限通知或预览失效后忽略迟到的结果，无自动重试和持久化写入。
   */
  async function adoptRisks() {
    const initial = preview?.risk_review
    if (busy || !riskRange || !initial?.candidate) return
    const current = sequence.current
    setBusy(true)
    try {
      const latest = await readRiskReview(riskRange, initial.revision, '', '')
      if (current !== sequence.current) return
      if (latest.candidate !== initial.candidate) return expireRisks()
      const adopted = { candidate: initial.candidate, revision: initial.revision }
      editDraft({ risk: adopted, details: { ...details, [riskField]: applyRisk(riskText, risk, adopted) } })
    } catch (error) {
      if (current !== sequence.current) return
      if ([401, 403, 409].includes((error as { status?: number })?.status ?? 0)) expireRisks()
      else notify('暂时无法核对风险摘要，请稍后重试', true)
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    if (kind !== 'iteration') return
    const controller = new AbortController()
    void planApi.iterations(project, controller.signal).then(rows => {
      if (!controller.signal.aborted) setIterations(rows)
    }).catch(() => { if (!controller.signal.aborted) notify('无法读取当前项目的迭代', true) })
    return () => controller.abort()
  }, [project, kind, notify, revision])
  useEffect(() => {
    if (kind !== 'release') return
    const controller = new AbortController()
    // 项目与同步版本变化后先撤下旧选项，读取失败时不能继续使用上一批提交。
    setPlans([])
    // 只请求已保存的计划摘要。没有本机 Git 或读取失败时仍可选择按日期复盘。
    void releaseApi.center(project, '', controller.signal).then(result => {
      if (!controller.signal.aborted) setPlans(result.entries)
    }).catch(() => { if (!controller.signal.aborted) notify('版本计划不可用，可按日期生成报告', true) })
    return () => controller.abort()
  }, [project, kind, notify, revision])
  // 功能开关变化也会撤销资料访问。切换回来不得重用关闭前的标题或待确认操作。
  useEffect(() => {
    if (!notes) {
      operation.current = null
      sequence.current++
      setApproved(false)
      setPreview(previous => previous && ({ ...previous, local: previous.local?.filter(item => item.source !== 'note') }))
    }
  }, [notes])
  // 卸载或切换项目时取消导航资格。普通笔记事件可能来自本次保存，仍可凭同一操作标识接收回执。
  useLayoutEffect(() => () => {
    sequence.current++
    operation.current = null
  }, [project])
  // 隐藏或离线时撤下正文及待确认资料。保留人工草稿与已经提交的操作号，不能自动再次发送保存请求。
  useResourceSuspension(() => {
    // 保存自身会发出笔记通知，不能用普通读取序号判断迟到的导航。仅页面中断会撤销这次跳转。
    navigation.current++
    clearPreview()
  })
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'projects.changed' || event.type === 'features.changed') {
      invalidate()
      setRevision(value => value + 1)
      setPlans([])
      setIterations([])
      if (event.type === 'reset') {
        setPlan('')
        setBase('')
        setIteration('')
        setDrafts({})
      }
    }
    if (event.type === 'notes.changed') {
      // 权限可能已变化，立即移除已展示的资料标题，并废弃在途读取。保留自己的保存操作号用于核对回执。
      sequence.current++
      if (kind === 'archive') setPreview(undefined)
      setApproved(false)
    }
  })

  /** 接收 verifyOnly（是否只核对待保存正文），返回本次选择的报告 Promise。服务端重新计算左闭右开区间，读取错误由预览和保存入口分别处理。 */
  async function read(verifyOnly = false) {
    const input = {
      kind, day, end, zone, verify_only: verifyOnly, verify_risks: verifyOnly && !!retained, iteration: kind === 'iteration' ? iteration : '',
      plan: kind === 'release' ? plan : '', base: kind === 'release' ? base : '',
    }
    const result = await api<Preview>('/api/projects-hub/' + encodeURIComponent(project) + '/reports/preview', {
      method: 'POST', cache: 'no-store', timeoutMs: 25000, body: JSON.stringify(input),
    })
    if (!matchesReportWindow(result, project, input) || typeof result.body !== 'string' || typeof result.title !== 'string') {
      throw new Error('报告与当前项目或期间不符')
    }
    return result
  }

  /** 无参数，返回加载完成状态。只有最后一个选择可以展示结果，错误不从旧页面恢复预览。 */
  async function previewReport() {
    clearPreview()
    const current = sequence.current
    setBusy(true)
    try {
      const result = await read()
      if (sequence.current === current) {
        // 同一身份切换报告范围后保留各自反思。旧端缺少独立窗口时，最多复用同一来源版本的草稿。
        const owner = result.draft_scope || result.source_revision || ''
        if (!owner || draftOwner.current !== owner) {
          operation.current = null
          setDrafts({})
        }
        draftOwner.current = owner
        // 旧服务可能随正文返回第一页资料。索引独立逐页核权，不能把旧标题留在预览状态里。
        setPreview({ ...result, local: result.local?.filter(item => item.source !== 'note') })
      }
    } catch {
      if (sequence.current === current) notify(base && kind === 'release'
        ? '无法核对版本范围，请检查本机仓库、版本先后和日期，提交范围最多 500 条'
        : '无法生成复盘，请检查日期、时区和项目范围', true)
    } finally {
      setBusy(false)
    }
  }

  /** 接收 latest（再次生成的规则报告），返回与当前预览的来源及正文是否一致，无外部错误。
   * 旧服务缺少来源版本，允许阅读及普通本地下载，不能替用户确认同名任务或同文异源的报告。
   */
  function matchesPreview(latest: Preview) {
    return !!preview?.source_revision && latest.draft_scope === preview.draft_scope && latest.source_revision === preview.source_revision &&
      latest.tree_scope === preview.tree_scope && latest.root === preview.root && latest.title === preview.title && latest.body === preview.body &&
      latest.plan_revision === preview.plan_revision
  }

  /** 无参数，返回下载处理的 Promise。有来源版本的报告先复读正文，旧服务仅允许未采纳风险的普通下载。
   * 核对期间锁定草稿，撤权或切换后丢弃结果，失败保留手写处置。临时地址在触发下载后释放。
   */
  async function download() {
    if (!preview || staleRisk || busy) return
    if (retained || preview.source_revision) {
      const current = sequence.current
      setBusy(true)
      try {
        const latest = await read(true)
        if (sequence.current !== current || document.hidden) return
        if (retained && latest.risk_revision !== retained.revision) return expireRisks()
        if (!matchesPreview(latest)) {
          invalidate()
          notify('报告来源已变化，请重新生成后下载', true)
          return
        }
      } catch {
        if (sequence.current === current) notify('无法核对报告来源，请稍后重试', true)
        return
      } finally {
        setBusy(false)
      }
    }
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([body], { type: 'text/markdown;charset=utf-8' }))
    link.download = 'project-' + kind + '-' + (kind === 'iteration' ? iteration : day) + '.md'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  }

  /** 无参数，返回保存完成状态。保存前复核项目、主笔记和报告快照，失败不主动重发，重试沿用原操作标识。 */
  async function save() {
    if (!preview?.root || !approved || busy || saving.current || !notes || staleRisk) return
    saving.current = true
    let submitted = ''
    const current = sequence.current
    const windowAtSave = navigation.current
    setBusy(true)
    try {
      const [latest, tree] = await Promise.all([read(true), projectsApi.noteTree(project)])
      if (current !== sequence.current) return
      if (retained && latest.risk_revision !== retained.revision) return expireRisks()
      if (document.hidden) return
      if (!matchesPreview(latest) || !matchesNoteTree(tree, project, preview.root) ||
        tree.status !== 'linked' || tree.scope !== latest.tree_scope) {
        invalidate()
        notify('项目资料已变化，请重新生成并确认', true)
        return
      }
      // 来源版本绑定规则正文与任务顺序，人工修改由 editDraft 另行清除操作。只有本次复读和目录
      // 授权均通过，且身份、报告范围和目标完全相同时，才可向笔记所有者重交同一操作号。
      const scope = JSON.stringify([draftKey, latest.source_revision, tree.scope, preview.root])
      if (operation.current?.scope !== scope) operation.current = { id: operationId(), scope }
      submitted = operation.current.id
      const saved = await notesLink.create({ id: submitted, parent_id: preview.root, title: preview.title, markdown: body })
      if (submitted !== operation.current?.id) return
      // 创建本身也会引发笔记通知。写入已经确认后只复核导航资格，目录变化或暂时失联都不能自动重发正文。
      const currentTree = windowAtSave === navigation.current ? await projectsApi.noteTree(project).catch(() => null) : null
      if (submitted !== operation.current?.id) return
      invalidate()
      if (windowAtSave !== navigation.current || !currentTree || !matchesNoteTree(currentTree, project, preview.root) ||
          currentTree.status !== 'linked' || currentTree.scope !== tree.scope || document.hidden) {
        notify('报告已保存，请在原目录中查看')
        return
      }
      openLink({ module: 'notes', tab: saved.id })
    } catch {
      if (submitted ? submitted === operation.current?.id : current === sequence.current) notify('报告保存未确认，请先核对主笔记目录', true)
    } finally {
      saving.current = false
      setBusy(false)
    }
  }

  return <Card title="项目复盘" description="按选择的时区生成，可直接下载。保存到笔记后，正文和反思随笔记同步。">
    <fieldset disabled={busy} className="space-y-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <select className="ui-select" aria-label="报告类型" value={kind} onChange={event => { invalidate(); setKind(event.target.value) }}>
          {Object.entries(kinds).map(([key, name]) => <option value={key} key={key}>{name}</option>)}
        </select>
        <select className="ui-select" aria-label="统计时区" value={zone} onChange={event => { invalidate(); setZone(event.target.value) }}>
          {[...new Set([local, 'UTC', 'Asia/Shanghai'])].map(value => <option key={value}>{value}</option>)}
        </select>
        {kind === 'iteration' ? <select className="ui-select" aria-label="选择迭代" value={iteration}
          onChange={event => { invalidate(); setIteration(event.target.value) }}>
          <option value="">选择迭代</option>
          {iterations.map(row => <option key={row.id} value={row.id}>{row.title} · {row.start} 至 {row.end}</option>)}
        </select> : <>
          <input className="ui-input w-auto" aria-label="统计日期" type="date" value={day} onChange={event => { invalidate(); setDay(event.target.value) }} />
          {range && <input className="ui-input w-auto" aria-label="结束日期" type="date" min={day} value={end}
            onChange={event => { invalidate(); setEnd(event.target.value) }} />}
        </>}
        {kind === 'release' && <>
          <select className="ui-select max-w-full" aria-label="目标版本" value={plan}
            onChange={event => { invalidate(); setPlan(event.target.value); setBase('') }}>
            <option value="">仅按日期核对</option>
            {plan && !selected && <option value={plan} disabled>版本待核对，请重新选择</option>}
            {plans.map(row => <option key={row.id} value={row.id}>
              {row.plan.version} · {row.plan.sha.slice(0, 10)}{row.conflict ? ' · 同名冲突' : ''}
            </option>)}
          </select>
          {selected && <select className="ui-select max-w-full" aria-label="起始版本（不含）" value={base}
            onChange={event => { invalidate(); setBase(event.target.value) }}>
            <option value="">仅核对目标提交</option>
            {missingBase && <option value={base} disabled>起始版本不可用，请重新选择</option>}
            {baseOptions.map(row => <option key={row.id} value={row.id}>从 {row.plan.version} 之后 · {row.plan.sha.slice(0, 10)}</option>)}
          </select>}
        </>}
        <button type="button" className="ui-btn" disabled={kind === 'iteration' ? !iterations.some(row => row.id === iteration) :
          !day || (range && end < day) || (kind === 'release' && !!plan && (!selected || missingBase))}
          onClick={() => void previewReport()}>生成预览</button>
      </div>
      {preview && <>
        <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface p-3">{body}</pre>
        {preview.plan_links && preview.plan_links.length > 0 &&
          <ReportPlanSources project={project} rows={preview.plan_links} />}
        {staleRisk && <div role="alert" className="space-y-2 rounded-md border border-hairline-soft p-3">
          <p>草稿中的风险摘要来自旧预览。请重新采纳，或核对后将旧摘要保留为人工说明。其他处置文字会保留。</p>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => editDraft({ risk: undefined })}>已核对，转为人工说明</button>
        </div>}
        {riskRange && (preview.risk_review
          ? <ReportRiskReview key={preview.risk_review.revision} range={riskRange} initial={preview.risk_review}
              adopted={retained ? (staleRisk ? 'stale' : 'current') : 'none'} adopt={() => void adoptRisks()} expired={expireRisks} />
          : <p className="text-muted">本机风险变化明细暂不可用，可手动填写处置情况。</p>)}
        {kind === 'archive'
          ? <ReportArchive key={draftKey} project={project} version={preview.archive_revision} stats={stats} text={details['运行资源处置'] || ''} append={appendFact} />
          : <ReportEvidence project={project} items={(preview.local || []).filter(item => item.source !== 'note')}
              scriptWindow={kind === 'incident' ? preview.script_window : undefined}
              receipt={receiptField ? { field: receiptField, text: details[receiptField] ?? '', append: appendFact } : undefined} />}
        {preview.ci_revision && (kind === 'release' || kind === 'incident') &&
          <ReportCI key={preview.ci_revision} project={project} version={preview.ci_revision} details={details} append={appendFact}
            range={{ kind, day, end, zone, plan: kind === 'release' ? plan : '', base: kind === 'release' ? base : '' }} />}
        {fields.length > 0 && <div className="grid gap-2 sm:grid-cols-2">
          {fields.map(label => <label className="min-w-0 space-y-1" key={label}>
            <span>{label}</span>
            <textarea className="ui-input w-full" value={details[label] || ''} placeholder="待补充"
              onChange={event => editDraft({ details: { ...details, [label]: event.target.value } })} />
          </label>)}
        </div>}
        <textarea className="ui-input w-full" aria-label="下一步" placeholder="下一步" value={next}
          onChange={event => editDraft({ next: event.target.value })} />
        <textarea className="ui-input w-full" aria-label="人工反思" placeholder="人工反思与补充证据" value={reflection}
          onChange={event => editDraft({ reflection: event.target.value })} />
        {preview.can_polish && <ReportPolish key={draftKey} project={project} next={next} reflection={reflection}
          apply={(field, text) => editDraft({ [field]: text })} />}
        <div className="flex flex-wrap items-center gap-3">
          <button type="button" className="ui-btn" disabled={staleRisk} onClick={() => void download()}>下载 Markdown</button>
          {!preview.source_revision || !preview.tree_scope ? <span className="text-muted">当前服务缺少来源版本，请更新服务后再保存到笔记。</span> : notes && preview.root ? <>
            <label><input type="checkbox" disabled={staleRisk} checked={approved} onChange={event => setApproved(event.target.checked)} /> 确认保存正文、人工补充和反思</label>
            <button type="button" className="ui-btn" disabled={!approved || staleRisk} onClick={() => void save()}>保存到主笔记</button>
          </> : <span className="text-muted">关联主笔记后可保存到笔记目录</span>}
        </div>
      </>}
    </fieldset>
  </Card>
}
