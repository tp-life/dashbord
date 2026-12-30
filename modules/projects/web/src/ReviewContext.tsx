/** 远端检查和行内位置只在当前评审窗口存在，不能从同号请求或前次审批恢复结论。 */
import { useEffect, useState } from 'react'
import { collabApi, type RemotePR, type ReviewAnchor, type ReviewDiff, type ReviewPolicy } from './api'
import { ReviewDiffBrowser } from './ReviewDiffBrowser'
import { Notice } from './runtime'

/** 按 policy（当前平台的保护与检查摘要）渲染版本及结论，返回 React 元素。权限不足的字段按未知展示。 */
export function ReviewRules({ policy }: { policy: ReviewPolicy }) {
  return (
    <details className="rounded border p-2 text-[12px]">
      <summary className="cursor-pointer">
        {policy.target} · {policy.protected == null ? '保护状态未知' : policy.protected ? '受保护' : '未启用分支保护'}
        {' · '}{policy.checks.length} 项可见检查{policy.partial && ' · 信息不完整'}
      </summary>
      <div className="mt-2 space-y-1 break-all">
        <p>源 {policy.head.slice(0, 12)} → 目标 {policy.base.slice(0, 12)}{policy.merge_state && ' · ' + policy.merge_state}</p>
        {policy.approvals != null && <p>要求批准数量 {policy.approvals}</p>}
        {policy.remaining != null && <p>还需 {policy.remaining} 个批准</p>}
        {!!policy.required?.length && <p>要求的检查 · {policy.required.join('、')}</p>}
        <ul className="max-h-32 overflow-auto">
          {policy.checks.map((check, i) => <li key={i} className="flex justify-between gap-2">
            <span>{check.name}</span><code>{check.state}</code>
          </li>)}
        </ul>
        <p className="text-muted">仅列出当前账号可读的信息，未显示的规则和最终合并资格请到平台核对。</p>
      </div>
    </details>
  )
}

type ReadProps = { project: string; subject: RemotePR }

/** 按 project（项目标识）及 subject（评审快照）加载只读规则，返回状态面板。加载失败不妨碍编辑草稿。 */
export function CurrentReviewRules({ project, subject }: ReadProps) {
  const [policy, setPolicy] = useState<ReviewPolicy>()
  const [attempt, setAttempt] = useState(0)
  const [error, setError] = useState('')
  useEffect(() => {
    const ctl = new AbortController()
    /** 无参加载当前提交规则，返回异步结果。旧请求先取消，晚到的结果不得覆盖新提交。 */
    async function load() {
      try {
        const next = await collabApi.reviewPolicy(project, subject, ctl.signal)
        if (ctl.signal.aborted) return
        if (!next.head || next.head !== subject.head_sha || next.target !== subject.target_branch) {
          throw new Error('保护规则对应的分支或提交已变化，请刷新列表')
        }
        setPolicy(next)
      } catch (cause) {
        if (!ctl.signal.aborted) setError(cause instanceof Error ? cause.message : '无法读取保护规则')
      }
    }
    setPolicy(undefined)
    setError('')
    void load()
    return () => ctl.abort()
  }, [project, subject, attempt])
  if (policy && policy.head === subject.head_sha && policy.target === subject.target_branch) return <ReviewRules policy={policy} />
  return error ? <div className="flex flex-wrap items-center gap-2 text-tone-warn">
    <span>{error}</span>
    <button type="button" className="ui-btn min-h-10" onClick={() => setAttempt(value => value + 1)}>重试检查与保护规则</button>
  </div> : <p role="status" className="text-muted">正在核对检查和分支保护…</p>
}

type PickerProps = ReadProps & {
  previous?: ReviewAnchor
  selected?: ReviewAnchor
  disabled: boolean
  select: (anchor?: ReviewAnchor) => void
  verified: (anchor?: ReviewAnchor) => void
}

/** 根据 project、subject 和旧位置 previous 加载差异，返回可点选的行列表。
 * selected 为当前选择，disabled 表示正在提交，select 用于显式改选，verified 记录当前页已核对的位置。读取失败仅提示，不退化为普通评论。
 */
export function ReviewLines({ project, subject, previous, selected, disabled, select, verified }: PickerProps) {
  const [page, setPage] = useState(selected?.page ?? previous?.page ?? 1)
  const [revision, setRevision] = useState(0)
  // 页码会来回切换，使用本地读取代次隔离响应。异步清理前到达的旧页不能成为新位置的写入依据。
  const [loaded, setLoaded] = useState<{ revision: number; diff: ReviewDiff }>()
  const diff = loaded?.revision === revision ? loaded.diff : undefined
  const [error, setError] = useState('')
  useEffect(() => {
    const ctl = new AbortController()
    /** 无参读取一页差异，返回 Promise<void>。翻页和切换版本均取消旧读取，禁止复用旧页面行号。 */
    async function read() {
      try {
        const next = await collabApi.reviewLines(project, subject, page, ctl.signal)
        if (ctl.signal.aborted) return
        if (!next.head || next.head !== subject.head_sha || !next.base || !Array.isArray(next.files)) {
          throw new Error('差异版本已变化，请刷新列表并重新核对')
        }
        setLoaded({ revision, diff: next })
      } catch (cause) {
        if (!ctl.signal.aborted) setError(cause instanceof Error ? cause.message : '无法读取差异')
      }
    }
    setLoaded(undefined)
    setError('')
    void read()
    return () => ctl.abort()
  }, [project, subject, page, revision])

  /** 传入 next（目标页码），清空旧选择并刷新，无返回值。重复读取同一页也要重新核对目标提交。 */
  function move(next: number) {
    // 在切换页码的同一次绘制中移除旧行，避免延迟执行的请求清理前仍可点到上一页。
    setLoaded(undefined)
    setError('')
    select(undefined)
    setPage(next)
    setRevision(value => value + 1)
  }

  return <div className="space-y-2 text-[12px]">
    <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn min-h-10" disabled={disabled} onClick={() => move(page)}>刷新差异</button>
      <button type="button" className="ui-btn min-h-10" disabled={disabled || page === 1} onClick={() => move(page - 1)}>上一页</button>
      <span>文件第 {page} 页</span>
      <button type="button" className="ui-btn min-h-10" disabled={disabled || !diff?.more} onClick={() => move(page + 1)}>下一页</button>
    </div>
    {previous && !selected && <Notice tone="warn">
      此前位置 · <span className="break-all">{previous.path}</span> 第 {previous.line} 行。请重新选行，同一上下文的候选会标出。
    </Notice>}
    {error ? <Notice tone="warn">{error} · 评论草稿已保留，请刷新差异或在平台核对。</Notice> : !diff ? <p role="status">正在读取平台差异…</p> : <>
      <p className="text-muted">源 {diff.head.slice(0, 12)} → 目标 {diff.base.slice(0, 12)} · 仅可选择完整差异中的增删行</p>
      <ReviewDiffBrowser diff={diff} page={page} previous={previous} selected={selected} select={select}
        disabled={disabled} verified={verified} />
    </>}
  </div>
}
