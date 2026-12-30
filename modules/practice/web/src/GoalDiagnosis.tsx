/** 目标起点可核对已交卷摘要，或按次授权对话后自评。选择与取消均停留在当前编辑器，正式确认沿用目标修订的同步与备份流程。 */
import { useEffect, useState } from 'react'
import { api, Notice } from './runtime'
import { DiagnosisTutor } from './TutorView'
import { errText } from './shared'

type StartingPoint = {
  head: string; title: string; scene: string; at: number; correct: number; missed: number
  subjective: number; excluded: number; suggestion?: 'beginner' | 'familiar'; reason: string
}
const names = { beginner: '刚入门', familiar: '了解基础' }

/** GoalDiagnosis 接收工作区标识 scope、学科字符串 subject、刷新序号 rev、当前自评字符串 value 与草稿回调 choose。
 * 返回可选的诊断选择器。只在主动展开时读摘要，离线或身份变化时停用建议，用户仍可自评或跳过。 */
export function GoalDiagnosis({ scope, subject, rev, value, choose }: {
  scope: string; subject: string; rev: number; value: string; choose: (assessment: string) => void
}) {
  const [open, expand] = useState(false)
  const [conversation, chat] = useState(false)
  const [refresh, reload] = useState(0)
  const [limit, show] = useState(4)
  const [error, report] = useState('')
  const [loaded, setLoaded] = useState<{ key: string; rows: StartingPoint[] }>()
  const key = [rev, refresh, scope].join('/')
  const rows = loaded?.key === key ? loaded.rows : undefined
  useEffect(() => {
    if (!open) return
    let stale = false
    report('')
    // 切换工作区、合入其他设备的答卷或关闭面板后废弃旧请求。不得将旧工作区的建议带到当前草稿。
    api<{ starting_points: StartingPoint[] }>('/api/practice/training?starting_points=1', { headers: { 'X-Practice-Scope': scope } })
      .then(data => {
        if (stale) return
        if (!Array.isArray(data.starting_points)) { report('当前服务暂不支持读取诊断摘要。'); return }
        setLoaded({ key, rows: data.starting_points })
      })
      .catch(reason => { if (!stale) report(errText(reason, '诊断记录暂不可用，可以跳过或自行选择。')) })
    return () => { stale = true }
  }, [open, scope, key])
  return <section className="space-y-2 text-sm" aria-label="起点诊断建议">
    <button type="button" className="ui-btn ui-btn-sm" aria-expanded={open} onClick={() => {
      if (open) { chat(false); setLoaded(undefined); show(4) }
      expand(!open)
    }}>{open ? '收起诊断建议' : '参考起点诊断'}</button>
    {open && <div className="space-y-3 rounded-lg border border-hairline p-3">
      <p className="text-xs text-muted">先核对测试范围和场景。建议只依据这场测试的独立客观题，无法证明实践经验。采纳只修改当前表单，确认目标后才保存。</p>
      <div className="flex flex-wrap gap-2">
        <a className="ui-btn ui-btn-sm" href="#practice/diagnosis" target="_blank" rel="noopener">新窗口做测试 ↗</a>
        <button type="button" className="ui-btn ui-btn-sm" aria-expanded={conversation} onClick={() => chat(!conversation)}>
          {conversation ? '结束对话诊断' : '在此对话诊断'}
        </button>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => reload(n => n + 1)}>刷新诊断</button>
      </div>
      {conversation && <DiagnosisTutor key={subject} scope={scope} subject={subject.trim()} rev={rev} choose={assessment => {
        // 对话仅提供建议。本人明确选择后销毁授权，交给外层表单决定保存或取消。
        choose(assessment)
        chat(false)
      }} />}
      {error ? <Notice tone="warn">{error}</Notice> : !rows ? <p role="status">正在核对诊断记录…</p> :
        !rows.length ? <p>还没有已交卷的起点测试。可以先跳过，之后再编辑目标。</p> : <>
          {rows.slice(0, limit).map(row => <article key={row.head} className="space-y-1 break-words border-t border-hairline pt-2">
            <h4 className="font-medium">{row.title} · {row.scene}</h4>
            <p className="text-xs text-muted">{new Date(row.at * 1000).toLocaleString('zh-CN')} · 分支 {row.head.slice(0, 8)}</p>
            <p>独立答对 {row.correct} / {row.correct + row.missed} · 主观题 {row.subjective} · 已排除 {row.excluded}</p>
            <p>{row.reason}</p>
            {row.suggestion && <button type="button" className="ui-btn ui-btn-sm" disabled={row.suggestion === value}
              onClick={() => choose(row.suggestion!)}>{row.suggestion === value ? '当前起点' : '采纳建议'} · {names[row.suggestion]}</button>}
          </article>)}
          {rows.length > limit && <button type="button" className="ui-btn ui-btn-sm" onClick={() => show(n => n + 4)}>更多诊断记录</button>}
        </>}
    </div>}
  </section>
}
