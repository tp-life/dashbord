/** 指定提交的更新说明先预览再采纳。切换项目、历史计划或目标提交时销毁候选，不改动原始表单。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { releaseApi, shortSha, type ReleaseChanges, type ReleasePlan } from './api'
import { Notice } from './runtime'

type Props = {
  project: string; plan: ReleasePlan; sha: string
  apply: (text: string) => void
}

/** 接收 Props 的项目、基线计划、目标提交和采纳回调，返回只读范围工具。错误留在当前编辑框，不触发保存或发布。 */
export function ReleaseRange({ project, plan, sha, apply }: Props) {
  const [from, setFrom] = useState(() => sha === plan.head_sha ? plan.base_sha || plan.tags.find(tag => tag.name === plan.last_tag)?.sha || '' : '')
  const [preview, setPreview] = useState<ReleaseChanges>()
  const [selected, setSelected] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const inflight = useRef<AbortController | null>(null)
  const valid = !from || /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(from)
  const selectedTasks = preview?.tasks.filter(task => selected.includes(task.id)) || []
  // 任务标题和内部标识可能涉及未公开事项，说明只附上用户明确选择的项目编号，避免生成平台自动关单语法。
  const text = [preview?.notes, selectedTasks.length ? '关联项目任务 · ' + selectedTasks.map(task => task.number).join('、') : '']
    .filter(Boolean).join('\n\n')
  useLayoutEffect(() => () => inflight.current?.abort(), [])

  /** 接收 value（新的起点），无返回值。撤销旧读取，避免旧范围晚到覆盖当前选择。 */
  function reset(value: string) {
    inflight.current?.abort()
    setLoading(false)
    setFrom(value)
    setSelected([])
    setPreview(undefined)
    setError('')
  }

  /** 无参数，返回预览的异步完成状态。响应必须与选择的两个完整提交一致，错误时保留原手写说明。 */
  async function previewRange() {
    if (!valid || !plan.source_key || !plan.target || loading) return
    reset(from)
    const ctl = new AbortController()
    inflight.current = ctl
    setLoading(true)
    try {
      const result = await releaseApi.changes(project, { source_key: plan.source_key, target: plan.target, from, to: sha }, ctl.signal)
      if (result.from !== from || result.to !== sha) throw new Error('范围已变化，请重新选择')
      if (!ctl.signal.aborted) setPreview(result)
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '范围读取失败')
    } finally {
      if (!ctl.signal.aborted) setLoading(false)
    }
  }

  return <details className="space-y-2 rounded border border-line p-3 text-xs">
    <summary className="cursor-pointer">按提交范围生成说明 · 关联项目任务</summary>
    <p className="text-muted">不含起点，包含目标 {shortSha(sha)}。留空从仓库开头计算，最多 500 个提交。</p>
    <select className="ui-input w-full" aria-label="从近期标签选择起点" value={plan.tags.find(tag => tag.sha === from)?.name || ''}
      onChange={e => reset(plan.tags.find(tag => tag.name === e.target.value)?.sha || '')}>
      <option value="">{from ? '自定义起点' : '全部可达历史'}</option>
      {plan.tags.map(tag => <option key={tag.name} value={tag.name}>{tag.name} · {shortSha(tag.sha)}</option>)}
    </select>
    <input className="ui-input w-full font-mono" aria-label="起点完整提交" placeholder="可选，输入起点完整 SHA"
      value={from} onChange={e => reset(e.target.value.trim().toLowerCase())} />
    {!valid && <p className="text-tone-error">请填写 40 或 64 位完整提交 SHA。</p>}
    <button type="button" className="ui-btn" disabled={loading || !valid || !plan.source_key || !plan.target}
      onClick={() => void previewRange()}>{loading ? '读取中…' : '预览变更范围'}</button>
    {error && <Notice tone="error">{error}</Notice>}
    {preview && <>
      <p>{preview.count} 个提交，合并提交不重复列出。{preview.count > 0 && '建议升级 ' + preview.level}</p>
      {preview.tasks.length > 0 && <div className="max-h-36 space-y-1 overflow-auto">
        <p>勾选后仅在说明中附上任务编号，不改变任务状态。</p>
        {preview.tasks.map(task => <label key={task.id} className="flex items-start gap-2 break-words">
          <input type="checkbox" checked={selected.includes(task.id)} onChange={e => setSelected(e.target.checked
            ? [...selected, task.id] : selected.filter(id => id !== task.id))} />
          {task.number} · {task.title}
        </label>)}
      </div>}
      <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all rounded bg-surface-sunken p-2">{text || '没有可生成的说明'}</pre>
      <button type="button" className="ui-btn" disabled={!text} onClick={() => apply(text)}>用预览替换更新说明</button>
    </>}
  </details>
}
