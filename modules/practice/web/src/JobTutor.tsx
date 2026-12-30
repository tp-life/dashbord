// 面试分析只在本页保留。每次请求绑定一个已选摘录或当前问题与回答，修改材料、计时到期或离开时撤销。
import { ScopedTutor } from './ScopedTutor'
import type { JobConfig } from './jobModel'

type Props = {
  scope: string; config: JobConfig; source: string; text: string
  round?: { session: string; turn: number; prompt: string }
  allowed?: () => boolean; useQuestion: (value: string) => void
}
/** JobTutor 接收岗位配置、单份许可内容、可选轮次与采用回调。返回本轮预览控件，内容变更时连同旧请求一起卸载，避免陈旧答案。 */
export function JobTutor({ scope, config, source, text, round, allowed, useQuestion }: Props) {
  const { role, level, style } = config
  // 只显式复制允许传递的岗位字段。运行中的场次对象还带有整套未答题目，不得直接展开。
  const input = { purpose: round ? 'job_follow' : 'job_focus', text, job: { role, level, style, source, ...round } }
  if (!text.trim() || !role.trim()) return null
  if (Array.from(text).length > 4000) return <p>如需模型分析，请将本次摘录缩短到 4000 字以内。</p>
  return <ScopedTutor key={JSON.stringify(input)} scope={scope} input={input} allowed={allowed} useQuestion={useQuestion} />
}
