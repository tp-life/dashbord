/** 项目页集中管理资料与计划草稿。重新联网只检查身份，只有用户主动提交才发送计划正文。 */
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { authLostEvent } from '@workbench/shell'
import { planApi, projectsApi, PRIORITY_LABEL, STATUS_LABEL, type HubProject, type Iteration, type IterationInput, type Requirement, type RequirementInput, type ProjectSummary, type Milestone, type MilestoneInput, type Task, type TaskInput } from './api'
import { taskTypeLabel } from './taskTypes'
import { operationId } from './taskRequests'
import type { TaskPosition } from './taskPosition'
import { api, Dialog, Notice, useShell } from './runtime'
import {
  confirmedMilestone, confirmedPosition, confirmedProject, confirmedTask, dependsOn, draftAccess, draftPrefix,
  forgetTaskDraft, hasTaskDraft, persistTaskDraft, positionBody, projectBody, projectPatch, readTaskDrafts,
  type ProjectPatch, type ProjectReply,
  isNewMilestone, waitingForMilestone, type DraftAccess, type DraftEntry, type MilestoneDraft, type PlanDraft, type PositionReply,
} from './taskDraftVault'

const root = '/api/projects-hub/drafts/v1'
const lockKey = draftPrefix + 'lock'
const confirmedEvent = 'projects:task-draft-confirmed'
type Submit = (project: string, input: TaskInput, operation: string, task?: Task, parent?: string) => Promise<Task>
type SubmitMilestone = (project: string, input: MilestoneInput, operation: string, original?: Milestone) => Promise<Milestone>

/** 接收项目标识、表单、新建操作号及可选原里程碑，返回在线写入结果。网络与版本错误由表单保留。 */
const onlineMilestone: SubmitMilestone = (project, input, operation, original) => original
  ? planApi.updateMilestone(original, input)
  : planApi.createMilestone(project, input, operation)
type SubmitPosition = (project: string, position: TaskPosition, card: Task, anchor?: Task, labels?: { from_name: string; to_name: string }) => Promise<void>

/** 接收项目与原位置请求，返回在线更新的完成状态。未装配草稿的页面仍由看板处理冲突及断线。 */
const onlinePosition: SubmitPosition = async (project, position) => { await planApi.positionTask(project, position) }
type SubmitProfile = (original: HubProject, values: ProjectPatch, operation?: string) => Promise<HubProject>

/** 接收打开时的项目和可变资料，返回在线保存后的项目。未装配草稿的宿主同样只写差异，错误交还表单。 */
const onlineProfile: SubmitProfile = async (original, values) => {
  const patch = projectPatch(original, values)
  return Object.keys(patch).length ? projectsApi.meta(original.id, patch) : original
}
type SubmitRequirement = (project: string, input: RequirementInput, operation: string, original?: Requirement) => Promise<Requirement>
export const PlanSubmission = createContext<{
  iteration: typeof planApi.saveIteration; requirement: SubmitRequirement; submit: SubmitMilestone; pending: MilestoneDraft[]; move: SubmitPosition; profile: SubmitProfile
}>({
  iteration: planApi.saveIteration, requirement: planApi.saveRequirement, submit: onlineMilestone, pending: [], move: onlinePosition, profile: onlineProfile,
})

/** 接收项目标识、任务输入、操作号与可选原任务，返回在线保存结果。未装配草稿服务的宿主保留原来的失败处理。 */
const online: Submit = (project, input, operation, task) => task
  ? planApi.updateTask(task.id, input, task)
  : planApi.createTask(project, input, operation)
export const TaskSubmission = createContext<Submit>(online)

/** 接收 reload（任务视图刷新回调），返回表单提交函数。补领回执不会再次产生服务端事件，需主动刷新。 */
export function useTaskSubmission(reload: () => void) {
  useEffect(() => {
    window.addEventListener(confirmedEvent, reload)
    return () => window.removeEventListener(confirmedEvent, reload)
  }, [reload])
  return useContext(TaskSubmission)
}

/** 无参数，返回当前宿主与用户的授权信息。超时只影响本机草稿，不能把断网解释为旧端授权。 */
function identity() {
  return api<{ scope: string; key: string }>(root, { cache: 'no-store', timeoutMs: 5000 })
}

/** 接收 err（任意异常）及说明 fallback，返回可读错误消息，无异常。 */
function message(err: unknown, fallback: string) {
  return err instanceof Error && err.message ? err.message : fallback
}

/** 接收 err（未知请求异常），返回项目授权是否已经失效，无异常。
 * 模块停用是明确拒绝。普通版本冲突、目标不存在和网络超时均应允许用户继续核对本机草稿。 */
export function projectAccessDenied(err: unknown): boolean {
  const failure = err as { status?: number; code?: string; message?: string } | null
  return failure?.status === 401 || failure?.status === 403 ||
    (failure?.status === 409 && (failure.code === 'module_disabled' || failure.message === 'module_disabled'))
}

/** 接收 projects（项目摘要数组或空值）、reload（资料重读回调）及 denied（目录是否拒绝访问）。
 * 返回项目内的提交函数、身份范围及草稿提示。授权失败锁定本次会话，网络失败保留当前草稿。 */
export function useTaskDrafts(projects: ProjectSummary[] | null, reload: () => Promise<void>, denied: boolean) {
  const { notify, confirm } = useShell()
  const access = useRef<DraftAccess | null>(null)
  // 导航只取得已核对的工作台身份摘要。草稿密钥和加密能力始终留在本组件内。
  const [workspaceScope, setWorkspaceScope] = useState<string | null>(null)
  const locked = useRef(false)
  const initializing = useRef<Promise<void> | null>(null)
  const session = useRef(0)
  const scan = useRef(0)
  const sending = useRef(new Set<string>())
  const [entries, setEntries] = useState<DraftEntry[]>([])
  const [warning, setWarning] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [open, setOpen] = useState(false)

  /** 无参数，重新读取当前范围的密文并更新列表，返回 Promise<void>。慢查询不能覆盖登出、删除或另一轮扫描。 */
  const refresh = useCallback(async () => {
    const current = access.current
    if (!current) return
    const seq = ++scan.current
    try {
      const result = await readTaskDrafts(current, localStorage)
      if (seq !== scan.current || current !== access.current) return
      setEntries(result.entries.filter(row => !sending.current.has(row.draft.operation_id)))
      setWarning(result.unreadable ? `有 ${result.unreadable} 条草稿无法解密，原记录已保留。` : '')
    } catch {
      if (seq === scan.current) setWarning('无法读取本机草稿，请检查浏览器存储权限。')
    }
  }, [])

  /** 无参数，无返回值。鉴权丢失或库发生切换后锁定整个会话，旧异步回调不得重开或投递草稿。 */
  const lock = useCallback(() => {
    session.current++
    scan.current++
    locked.current = true
    setWorkspaceScope('')
    access.current = null
    setEntries([])
    setOpen(false)
    setError('')
    setWarning('')
  }, [])

  /** 接收 logout（布尔值，是否退出整个宿主），无返回值。跨页存储受限不影响本页撤权。
   * 切库时只通知持有旧范围的页面，避免迟到的拒绝响应锁住已登录的新用户。退出仍兼容旧版全局通知。
   * 范围摘要只用于匹配，不传密钥和正文。写后即删，接收方只处理写入事件且不再转发。 */
  const revoke = useCallback((logout = false) => {
    const scope = access.current?.scope
    lock()
    if (!logout && !scope) return
    try {
      localStorage.setItem(lockKey, logout ? String(Date.now()) : 'scope:' + scope)
      localStorage.removeItem(lockKey)
    } catch { /* 存储禁用或已满时，其他页面仍会在聚焦和提交前复核身份。 */ }
  }, [lock])

  /** 无参数、无返回值。目录请求独立于草稿身份请求，在绘制前取消旧扫描，防止稍晚完成的解密重新显示正文。 */
  useLayoutEffect(() => {
    if (denied) revoke()
  }, [denied, revoke])

  useEffect(() => {
    locked.current = false
    const lost = authLostEvent()
    // 握手和密钥导入都可能晚于另一页的撤权。先记下被撤销的范围，确认属于本页后才锁定。
    const revokedScopes = new Set<string>()
    /** 无参数，返回身份查询 Promise。已有密钥时断网仍可保存，权限失效则清除页面内身份。 */
    async function connect() {
      if (locked.current) return
      if (!window.crypto?.subtle) {
        setWarning('此页面不支持加密草稿。可在线保存，断线后请保留当前页面。')
        return
      }
      const seq = ++session.current
      try {
        const reply = await identity()
        if (seq !== session.current) return
        if (access.current && access.current.scope !== reply.scope) return revoke()
        const next = access.current ?? await draftAccess(reply)
        if (seq !== session.current) return
        if (revokedScopes.has(next.scope)) return lock()
        revokedScopes.clear()
        access.current = next
        setWorkspaceScope(next.scope)
        await refresh()
      } catch (err) {
        if (seq !== session.current) return
        const status = (err as { status?: number })?.status
        if (projectAccessDenied(err) || (access.current && (status === 404 || status === 501))) revoke()
        else if (!access.current && status !== 404 && status !== 501) setWarning('本机草稿暂不可用，未确认的输入仅在当前页面保留。')
      }
    }
    /** 接收 event（退出或失效事件），无返回值。锁定前提示待确认内容，跨标签通知不包含用户身份或正文。 */
    function logout(event: Event) {
      const current = access.current
      if (current && event.type === 'dashbord:logout') {
        try {
          if (sending.current.size || Object.keys(localStorage).some(k => k.startsWith(draftPrefix + current.scope + '.'))) {
            window.alert('还有计划草稿未确认。加密草稿将留在此浏览器，请重新登录原工作区后核对。')
          }
        } catch { /* 存储被禁用时仍需立即锁定身份。 */ }
      }
      revoke(true)
    }
    /** 以 e（同源存储通知）刷新当前用户的条目或锁定身份，无返回值。 */
    function changed(e: StorageEvent) {
      if (e.key === lockKey) {
        if (!e.newValue || locked.current) return
        if (!e.newValue.startsWith('scope:')) return lock()
        const scope = e.newValue.slice('scope:'.length)
        if (!access.current) revokedScopes.add(scope)
        else if (access.current.scope === scope) lock()
      } else if (!e.key || e.key.startsWith(draftPrefix)) void refresh()
    }
    /** 无参数，无返回值。初次握手期间提交等待同一个身份请求，恢复网络时只重新获取身份。 */
    function reconnect() {
      initializing.current = connect()
    }
    reconnect()
    window.addEventListener('online', reconnect)
    window.addEventListener('focus', reconnect)
    window.addEventListener('storage', changed)
    window.addEventListener('dashbord:logout', logout)
    window.addEventListener(lost, logout)
    window.addEventListener('dashbord:auth-lost', logout)
    return () => {
      session.current++
      scan.current++
      locked.current = true
      access.current = null
      window.removeEventListener('online', reconnect)
      window.removeEventListener('focus', reconnect)
      window.removeEventListener('storage', changed)
      window.removeEventListener('dashbord:logout', logout)
      window.removeEventListener(lost, logout)
      window.removeEventListener('dashbord:auth-lost', logout)
    }
  }, [lock, refresh, revoke])

  /** 接收 current（授权身份）、draft（固定操作）及 prior（手动续办快照），返回已核对的项目计划记录。失败保留原始密文。 */
  async function send(current: DraftAccess, draft: PlanDraft, prior?: DraftEntry): Promise<Task | Milestone | Requirement | Iteration | PositionReply | ProjectReply> {
    const op = draft.operation_id
    if (sending.current.has(op)) throw new Error('本次提交尚未结束')
    sending.current.add(op)
    try {
      let entry = prior
      if (!entry) {
        try {
          entry = await persistTaskDraft(current, draft, localStorage)
        } catch (err) {
          // 配额耗尽只影响新请求的本机副本。重复操作的解密失败或正文不符不能绕开核对继续发送。
          if (!(err instanceof DOMException) || (err.name !== 'QuotaExceededError' && err.name !== 'SecurityError')) throw err
          if ('task_id' in draft && draft.milestone_operation_id) throw err
          notify('无法保存本机草稿，本次仅尝试在线提交。', true)
        }
      }
      // 先写入子任务密文再检查依赖。父项未确认时用户可以关闭编辑器，重连不会自动发送任何正文。
      if ('task_id' in draft && draft.milestone_operation_id && waitingForMilestone(draft, localStorage)) {
        throw new Error('已保留任务草稿。请关闭表单，在项目草稿中先确认关联里程碑。')
      }
      // 先用无正文请求验证当前宿主，避免将原工作区正文发往同地址的新服务。写入口还会复核身份。
      if (access.current !== current) throw new Error('草稿已锁定')
      // 已有范围后身份入口消失，可能是地址被旧宿主接管。业务写入的 404 仅表示目标缺失，不能混用。
      /** 接收 err（未知身份检查异常），仅在当前身份入口失效时撤权，随后向表单传递原错误，无正常返回值。 */
      const check = await identity().catch((err: unknown) => {
        const status = (err as { status?: number })?.status
        if (access.current === current && (status === 404 || status === 501)) revoke()
        throw err
      })
      if (access.current !== current) throw new Error('草稿已锁定')
      if (current.scope !== check.scope) {
        revoke()
        throw new Error('工作区已切换，请返回原工作区')
      }
      if (entry && !hasTaskDraft(entry, localStorage)) throw new Error('草稿已在其他窗口处理，请刷新')
      const body = 'patch' in draft ? projectBody(draft) : 'position' in draft ? positionBody(draft) : draft
      const options = { method: 'POST', body: JSON.stringify(body), timeoutMs: 15000 }
      type Receipt = { scope: string; operation_id: string }
      let saved: Task | Milestone | Requirement | Iteration | PositionReply | ProjectReply
      if ('patch' in draft) {
        saved = confirmedProject(draft, await api<ProjectReply>(root + '/projects', options))
      } else if ('position' in draft) {
        saved = confirmedPosition(draft, await api<PositionReply>(root + '/positions', options))
      } else if ('task_id' in draft) {
        saved = confirmedTask(draft, await api<Receipt & { task: Task }>(root + '/tasks', options))
      } else if ('iteration_id' in draft) {
        const reply = await api<Receipt & { iteration: Iteration }>(root + '/iterations', options)
        const item = reply.iteration
        if (reply.scope !== draft.scope || reply.operation_id !== draft.operation_id || !item?.id ||
            item.project_id !== draft.project_id || (draft.iteration_id && item.id !== draft.iteration_id) ||
            item.title !== draft.input.title.trim() || item.start !== draft.input.start || item.cadence !== draft.input.cadence ||
            (item.cadence === 'custom' && item.end !== draft.input.end)) throw new Error('无法核对迭代回执')
        saved = item
      } else if ('requirement_id' in draft) {
        const reply = await api<Receipt & { requirement: Requirement }>(root + '/requirements', options)
        // 工作区、操作和原目标均须匹配，错误回执不能触发本机草稿删除。
        if (reply.scope !== draft.scope || reply.operation_id !== draft.operation_id ||
            !reply.requirement?.id || reply.requirement.project_id !== draft.project_id ||
            (draft.requirement_id && reply.requirement.id !== draft.requirement_id)) throw new Error('无法核对需求回执')
        saved = reply.requirement
      } else {
        saved = confirmedMilestone(draft, await api<Receipt & { milestone: Milestone }>(root + '/milestones', options))
      }
      if (access.current !== current) throw new Error('请登录原工作区核对结果')
      if (entry) {
        try { forgetTaskDraft(entry, localStorage) } catch { notify('已保存，本机草稿未清除，请稍后核对。', true) }
      }
      // 资料补领不再广播变更。重读整个项目，防止将旧快照中未提交的设置误当成服务器新版本。
      if ('patch' in saved && (prior || !saved.modified)) void reload()
      return saved
    } catch (e) {
      if (access.current === current && projectAccessDenied(e)) revoke()
      if (e instanceof TypeError) throw new Error('暂时无法连接宿主，请保留输入，核对项目草稿后再重试。')
      if (e instanceof DOMException) throw new Error('本机草稿无法保存或读取，请检查浏览器存储空间与权限。')
      throw e
    } finally {
      sending.current.delete(op)
      void refresh()
    }
  }

  /** 接收项目、表单、操作号、原任务和可选父操作号，返回保存结果。已知身份绝不因网络失败切回不带范围的旧写入口。 */
  const submit: Submit = async (project, input, operation, task, parent) => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    const current = access.current
    if (!current && parent) throw new Error('请回到原工作区确认里程碑')
    if (!current) return online(project, input, operation, task)
    if (!project || (task && (!task.updated_at || task.project_id !== project))) throw new Error('请重新读取原任务')
    const saved = await send(current, {
      scope: current.scope, operation_id: operation, project_id: project, task_id: task?.id ?? '',
      expected_updated_at: task?.updated_at ?? null, input, milestone_operation_id: parent || undefined,
    })
    if (!('number' in saved)) throw new Error('任务回执缺少编号')
    return saved
  }

  /** 接收项目、迭代输入、操作号和原记录，返回确认记录。只在用户提交时入库，失败保留加密草稿。 */
  const iteration = async (project: string, input: IterationInput, operation: string, original?: Iteration): Promise<Iteration> => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    if (!project || (original && (!original.updated_at || original.project_id !== project))) throw new Error('请重新读取原迭代')
    const current = access.current
    if (!current) return planApi.saveIteration(project, input, operation, original)
    const saved = await send(current, {
      scope: current.scope, operation_id: operation, project_id: project, iteration_id: original?.id ?? '',
      expected_updated_at: original?.updated_at ?? null, input,
    })
    if (!('cadence' in saved)) throw new Error('迭代回执类型不符')
    return saved
  }

  /** 接收项目、需求输入、操作号和可选原记录，返回已确认的需求。断线或冲突时保留本机密文等待手动续办。 */
  const requirement: SubmitRequirement = async (project, input, operation, original) => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    if (!project || (original && (!original.updated_at || original.project_id !== project))) throw new Error('请重新读取原需求')
    const current = access.current
    if (!current) return planApi.saveRequirement(project, input, operation, original)
    const saved = await send(current, {
      scope: current.scope, operation_id: operation, project_id: project, requirement_id: original?.id ?? '',
      expected_updated_at: original?.updated_at ?? null, input,
    })
    if (!('task_links' in saved)) throw new Error('需求回执类型不符')
    return saved
  }

  /** 接收项目、里程碑输入、操作号与可选原版本，返回保存结果或身份、归属、版本错误。 */
  const submitMilestone: SubmitMilestone = async (project, input, operation, original) => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    if (!project || (original && (!original.updated_at || original.project_id !== project))) throw new Error('请重新读取原里程碑')
    const current = access.current
    if (!current) return onlineMilestone(project, input, operation, original)
    const saved = await send(current, {
      scope: current.scope, operation_id: operation, project_id: project, milestone_id: original?.id ?? '',
      expected_updated_at: original?.updated_at ?? null, input,
    })
    if (!('done' in saved)) throw new Error('里程碑回执类型不符')
    return saved
  }

  /** 接收项目标识、位置意图、移动卡片及可选锚点，返回提交 Promise。失败留在本机，不重新计算落点。 */
  const move: SubmitPosition = async (project, position, card, anchor, labels) => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    if (card.project_id !== project || card.id !== position.id || anchor?.id !== position.anchor_id ||
        (anchor && anchor.project_id !== project)) throw new Error('看板归属已变化，请刷新')
    const current = access.current
    if (!current) return onlinePosition(project, position, card, anchor)
    await send(current, {
      scope: current.scope, project_id: project, operation_id: operationId(), position,
      input: { ...labels, title: card.title, number: card.number, anchor_number: anchor?.number },
    })
  }

  /** 接收 original（原项目）、values（资料表单）及可选固定操作号，返回本次保存的项目，冲突保留密文。
   * 仅序列化显式字段。账号对象、笔记正文、工作区路径及部署配置不会通过原项目快照扩散到草稿。
   */
  const profile: SubmitProfile = async (original, values, operation = operationId()) => {
    if (!access.current && initializing.current) await initializing.current
    if (locked.current) throw new Error('工作区已锁定，请刷新')
    const current = access.current
    if (!current) return onlineProfile(original, values)
    if (!original.id || !original.updated_at) throw new Error('请重新读取项目资料')
    const patch = projectPatch(original, values)
    if (!Object.keys(patch).length) return original
    const saved = await send(current, {
      scope: current.scope, operation_id: operation, project_id: original.id,
      expected_updated_at: original.updated_at, patch, input: { title: original.name },
    })
    if (!('patch' in saved)) throw new Error('项目资料回执类型不符')
    // 补领时别的字段可能已更新，旧快照不能获得更新后的写权限。上方已安排重新加载。
    return { ...original, ...saved.patch, updated_at: saved.modified ? saved.updated_at : original.updated_at }
  }

  /** 以 entry（用户核对的原密文）重试单项，返回 Promise<void>。失败停留在列表并展示原因，不自动继续。 */
  async function retry(entry: DraftEntry) {
    const current = access.current
    if (!current || busy || current.scope !== entry.draft.scope) return
    setBusy(entry.draft.operation_id)
    setError('')
    try {
      const saved = await send(current, entry.draft, entry)
      if ('patch' in saved) {
        notify('项目资料已确认')
        return
      }
      window.dispatchEvent(new Event(confirmedEvent))
      if ('changed' in saved) notify(`看板位置已确认，涉及 ${saved.changed} 条任务`)
      else if ('cadence' in saved) notify('迭代「' + saved.title + '」已确认')
      else if ('task_links' in saved) notify('需求「' + saved.title + '」已确认')
      else notify('number' in saved ? `任务 #${saved.number} 已确认` : `里程碑「${saved.title}」已确认`)
    } catch (err) {
      if (current === access.current) setError(message(err, '提交未确认，草稿已保留'))
    } finally {
      setBusy('')
    }
  }

  /** 接收 entry（待移除的本机草稿），无返回值。只删除匹配密文，不向服务器发送撤销或删除命令。 */
  function discard(entry: DraftEntry) {
    confirm({
      title: '放弃本机草稿？', description: '先核对修改是否已保存。放弃草稿不会撤销已经到达宿主的修改。',
      danger: true, confirmLabel: '放弃草稿',
      /** 无参数，返回刷新 Promise，存储受限时保留错误提示。 */
      onConfirm: async () => {
        const current = access.current
        if (!current || current.scope !== entry.draft.scope) return
        try {
          // 确认框打开期间别的窗口可能保存子任务。重新读取当前范围，避免主动丢弃唯一的建档操作。
          if (isNewMilestone(entry.draft)) {
            const latest = await readTaskDrafts(current, localStorage)
            if (current !== access.current) return
            if (latest.entries.some(row => dependsOn(row.draft, entry.draft))) {
              setError('仍有任务依赖此里程碑，请先处理关联任务。')
              return
            }
          }
          forgetTaskDraft(entry, localStorage)
          await refresh()
        } catch { setError('草稿删除失败，请检查浏览器权限。') }
      },
    })
  }

  const inbox = <>
    {warning && <div role="status" className="mb-3 text-[13px] text-tone-warn">{warning}</div>}
    {!!entries.length && <div className="mb-3 flex flex-wrap items-center gap-2 text-[13px] text-muted" role="status">
      此浏览器有 {entries.length} 条项目草稿待确认
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => { setError(''); setOpen(true) }}>核对草稿</button>
    </div>}
    {open && <Dialog title="本机项目草稿" description="仅保存在此浏览器，请核对后逐条提交。关联任务需先确认里程碑。" onClose={() => setOpen(false)}>
      <div className="space-y-3">
        {error && <Notice tone="error">{error}</Notice>}
        {!entries.length && <p className="text-[13px] text-muted">没有待确认的草稿。</p>}
        {entries.map(entry => {
          const d = entry.draft
          const parent = entries.find(row => dependsOn(d, row.draft))
          const children = isNewMilestone(d) ? entries.filter(row => dependsOn(row.draft, d)).length : 0
          const action = 'patch' in d ? '修改项目资料' : 'position' in d ? `移动任务 #${d.input.number}` : 'task_id' in d
            ? (d.task_id ? '修改任务' : '新建任务') : 'iteration_id' in d ? (d.iteration_id ? '修改迭代' : '新建迭代') : 'requirement_id' in d ? (d.requirement_id ? '修改需求' : '新建需求') : (d.milestone_id ? '修改里程碑' : '新建里程碑')
          const project = projects?.find(p => p.id === d.project_id)
          return <article className="ui-card space-y-2 p-3 text-[13px]" key={d.operation_id}>
            <div className="text-muted">{project?.name || '原项目暂不可用'} · {action} · {new Date(entry.savedAt).toLocaleString()}</div>
            <strong className="break-words">{d.input.title}</strong>
            <DraftDetails draft={d} />
            {parent && <p className="text-tone-warn">请先确认里程碑「{parent.draft.input.title}」</p>}
            {!!children && <p className="text-muted">{children} 条任务等待此里程碑。放弃前请先移除关联任务草稿。</p>}
            <div className="flex flex-wrap gap-2">
              <button type="button" className="ui-btn ui-btn-primary" disabled={!project || !!busy || !!parent} onClick={() => void retry(entry)}>{busy === d.operation_id ? '正在确认…' : '重试提交'}</button>
              <button type="button" className="ui-btn" disabled={!!busy || !!children} onClick={() => discard(entry)}>放弃草稿</button>
            </div>
          </article>
        })}
      </div>
    </Dialog>}
  </>
  const pending = entries.map(row => row.draft).filter(isNewMilestone)
  return { submit, inbox, workspaceScope, plan: { iteration, requirement, submit: submitMilestone, pending, move, profile } }
}

/** 接收 draft（本机草稿），返回该操作的核对信息，无异常。移动仅展示当时的任务编号与相对位置。 */
function DraftDetails({ draft }: { draft: PlanDraft }) {
  if ('iteration_id' in draft) {
    const input = draft.input
    const names = { week: '单周', fortnight: '双周', month: '月度', custom: '自定义' }
    return <p className="text-muted">{names[input.cadence]} · {input.start} 起{input.cadence === 'custom' && ' 至 ' + input.end}</p>
  }
  if ('requirement_id' in draft) {
    const { background, proposal, criteria, conclusion, task_ids } = draft.input
    return <div className="space-y-1 whitespace-pre-wrap break-words text-muted">
      <p>背景 · {background || '未填写'}</p><p>方案或资料 · {proposal || '未填写'}</p>
      <p>验收条件 · {criteria || '未填写'}</p><p>验收结论 · {conclusion || '未填写'}</p>
      <p>关联任务 · {task_ids.join('、') || '无'}</p>
    </div>
  }
  if ('patch' in draft) {
    const p = draft.patch
    return <div className="space-y-1 break-words text-muted">
      {p.name !== undefined && <p>名称 · {p.name}</p>}
      {p.description !== undefined && <p className="whitespace-pre-wrap">简介 · {p.description || '清空'}</p>}
      {p.default_branch !== undefined && <p>默认分支 · {p.default_branch || '清空'}</p>}
      {p.pinned !== undefined && <p>{p.pinned ? '置顶此项目' : '取消置顶'}</p>}
      {p.tags && <p>标签 · {p.tags.join('、') || '清空'}</p>}
      {p.links && <p>常用链接 · {p.links.map(link => `${link.label}（${link.url}）`).join('、') || '清空'}</p>}
      {p.git_account_id !== undefined && <p>平台账号 · {p.git_account_id || '恢复自动识别'}</p>}
      {p.note_id !== undefined && <p>笔记关联 · {p.note_id || '解除关联'}</p>}
    </div>
  }
  if ('position' in draft) {
    const { from, to, after } = draft.position
    const anchor = draft.input.anchor_number
    return <p className="text-muted">{draft.input.from_name || STATUS_LABEL[from]} → {draft.input.to_name || STATUS_LABEL[to]} · {anchor
      ? `任务 #${anchor} ${after ? '之后' : '之前'}` : '列尾'}{draft.position.override_reason && ' · 越过原因 ' + draft.position.override_reason}</p>
  }
  const state = 'task_id' in draft ? `${draft.task_id && !draft.input.task_type ? '保留原类型' : taskTypeLabel(draft.input.task_type)} · ${draft.input.end_reason ? '已取消' : STATUS_LABEL[draft.input.status]} · ${PRIORITY_LABEL[draft.input.priority]}`
    : (draft.input.done ? '已验收' : '待验收') + (draft.input.weight !== undefined ? ' · 权重 ' + draft.input.weight : '')
  return <>
    {'task_id' in draft && draft.input.iteration_id !== undefined && <p className="break-words text-muted">迭代 · {draft.input.iteration_id || '待规划'}</p>}
    {'task_id' in draft && draft.input.dependency_edit && <p className="break-words text-muted">
      前置任务 · {draft.input.dependency_edit.task_ids.join('、') || '无'}
      {draft.input.dependency_edit.blocked && ' · 阻塞'}{draft.input.dependency_edit.waiting && ' · 等待'}
      {draft.input.dependency_edit.override_reason && ' · 越过原因 ' + draft.input.dependency_edit.override_reason}
    </p>}
    {'task_id' in draft && draft.input.development_edit !== undefined && <p className="break-all text-muted">研发关联 · {draft.input.development_edit.join('、') || '全部解除'}</p>}
    {'task_id' in draft && draft.input.work && <div className="space-y-1 break-words text-muted">
      {draft.input.work.timing && <p>排程 · {draft.input.work.timing.minutes || '未估算'} 分钟 · 最早开始 {draft.input.work.timing.earliest ? new Date(draft.input.work.timing.earliest).toLocaleString() : '不限'}</p>}
      <p>父任务 · {draft.input.work.parent_task_id || '无'} · {draft.input.work.estimate || '未估算'}{draft.input.work.estimate ? ' 点' : ''}</p>
      <p>验收结果 · {draft.input.work.acceptance || '未填写'}</p>
      {Object.entries(draft.input.work.checklist ?? {}).map(([id, item]) => !item.deleted && <p key={id}>{item.done ? '已勾选' : '未勾选'} · {item.text}</p>)}
      {!!draft.input.confirm_unfinished?.length && <p>已确认例外 · {draft.input.confirm_unfinished.map(item => item.text).join('、')}</p>}
    </div>}
    {draft.input.description && <p className="whitespace-pre-wrap break-words">{draft.input.description}</p>}
    <div className="text-muted">{state} · {draft.input.due_at ? new Date(draft.input.due_at).toLocaleString() : '无截止日期'}</div>
  </>
}
