/** 岗位训练的本机选题表单。提交前将已授权的材料缩减为固定考点，额外模型分析需单独授权，仅传出已选定的问题。卸载或撤销后清除原文。 */
import { JobTutor } from './JobTutor'
import { useState } from 'react'
import { Card, Notice } from './runtime'
import { newID } from './shared'
import { jobLevels, jobModes, jobRoles, matchesFor, questionsFor, type JobConfig, type JobSession } from './jobModel'

const sources = ['招聘描述', '简历', '项目经历']

/** JobSetup 接收最近自评弱项和开始回调，返回设置页。表单不提交到浏览器或接口，不符合计时或授权要求时不能开场。 */
export function JobSetup({ scope, weak, start }: { scope: string; weak: string[]; start: (session: JobSession) => void }) {
  const [role, choose] = useState('后端')
  const [custom, name] = useState('')
  const [level, grade] = useState('中级')
  const [mode, select] = useState('技术')
  const [style, setStyle] = useState('标准')
  const [strict, clock] = useState(false)
  const [minutes, limit] = useState(15)
  const [pressure, accept] = useState(false)
  const [source, setSource] = useState('按岗位')
  const [question, write] = useState('')
  const [weakness, focus] = useState(weak[0] ?? '')
  const [texts, grant] = useState<Record<string, string | undefined>>({})
  const [excluded, exclude] = useState<string[]>([])
  const tags = matchesFor(Object.values(texts).join('\n'))
  const interests = tags.filter(t => !excluded.includes(t))
  const config: JobConfig = { role: role === '自定义' ? custom.trim() : role, level, mode, style: mode === '压力' ? '压力' : style, minutes, strict }
  const valid = config.role && (mode !== '压力' || pressure) && Number.isInteger(minutes) && minutes > 0 && minutes <= 120 &&
    (source !== '指定题目' || question.trim()) && (source !== '从弱项选题' || weakness)
  /** begin 无参数，按本次授权组卷并交给当前页面。只传固定问题和已确认设置，原始材料随表单卸载销毁。 */
  function begin() {
    if (!valid) return
    const specified = source === '指定题目' ? question : source === '从弱项选题' ? '围绕「' + weakness + '」，解释适用条件、常见误区，并给出一个实际验证方案。' : ''
    const questions = questionsFor(config, interests, specified, source === '随机组卷')
    start({ ...config, questions, began: Date.now(), id: newID() })
  }
  return <div className="mx-auto max-w-3xl space-y-4 text-sm">
    <Card title="定制岗位面试" description="本页独立练习，不需要模型。开始后可手动追问、换题或结束，自评后自行决定是否保存。">
      <div className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <label>岗位<select className="ui-select mt-1 w-full" aria-label="面试岗位" value={role} onChange={e => choose(e.target.value)}>{Object.keys(jobRoles).map(r => <option key={r}>{r}</option>)}</select></label>
          <label>职级<select className="ui-select mt-1 w-full" aria-label="面试职级" value={level} onChange={e => grade(e.target.value)}>{jobLevels.map(v => <option key={v}>{v}</option>)}</select></label>
          {role === '自定义' && <input className="ui-input w-full" aria-label="自定义岗位" placeholder="岗位名称" maxLength={40} value={custom} onChange={e => name(e.target.value)} />}
          <label>训练类型<select className="ui-select mt-1 w-full" aria-label="训练类型" value={mode} onChange={e => { select(e.target.value); accept(false) }}>{jobModes.map(v => <option key={v}>{v}</option>)}</select></label>
          {mode === '压力' ? <label className="flex items-center gap-2"><input type="checkbox" checked={pressure} onChange={e => accept(e.target.checked)} />本场自愿接受压力追问，可随时停止</label> :
            <label>提问风格<select className="ui-select mt-1 w-full" value={style} onChange={e => setStyle(e.target.value)}>{['友好', '标准', '深挖'].map(v => <option key={v}>{v}</option>)}</select></label>}
          <label>时长（分钟）<input className="ui-input mt-1 w-full" aria-label="面试时长" type="number" min={1} max={120} value={minutes || ''} onChange={e => limit(Number(e.target.value))} /></label>
          <label>时间规则<select className="ui-select mt-1 w-full" aria-label="时间规则" value={strict ? 'strict' : 'guide'} onChange={e => clock(e.target.value === 'strict')}>
            <option value="guide">建议时间，到时提醒</option><option value="strict">严格计时，到时进入复盘</option>
          </select></label>
        </div>
        <label className="block">组卷方式<select className="ui-select mt-1 w-full" aria-label="组卷方式" value={source} onChange={e => setSource(e.target.value)}>
          {['按岗位', '指定题目', '随机组卷', '从弱项选题'].map(v => <option key={v}>{v}</option>)}
        </select></label>
        {source === '指定题目' && <textarea aria-label="指定面试题" className="ui-textarea w-full" rows={3} maxLength={600} value={question} onChange={e => write(e.target.value)} placeholder="自定义首题，请移除敏感信息" />}
        {source === '从弱项选题' && (weak.length ? <select aria-label="面试弱项" value={weakness} className="ui-select w-full" onChange={e => focus(e.target.value)}><option value="">选择以往面试中的一个考点</option>{weak.map(v => <option key={v}>{v}</option>)}</select> : <Notice>以往面试暂无弱项，请先选择其他组卷方式。</Notice>)}
      </div>
    </Card>
    <Card title="本场材料（可选）" description="每种材料单独选择。默认只在浏览器匹配考点。可单独预览并授权模型分析，不加入长期记忆。采用的题目会随复盘保存。取消勾选立即清空对应输入。">
      <div className="space-y-3">
        {sources.map(label => <div key={label} className="space-y-2">
          <label className="flex items-center gap-2"><input type="checkbox" aria-label={'本次使用' + label} checked={texts[label] !== undefined} onChange={e => grant({ ...texts, [label]: e.target.checked ? '' : undefined })} />本次使用{label}</label>
          {texts[label] !== undefined && <textarea autoComplete="off" spellCheck={false} aria-label={label + '摘录'} className="ui-textarea w-full" rows={3} maxLength={12000} value={texts[label]} onChange={e => grant({ ...texts, [label]: e.target.value })} placeholder="只粘贴需要的内容，先移除个人标识和机密信息" />}
          {texts[label] && (mode !== '压力' || pressure) && <JobTutor scope={scope} config={config} source={label} text={texts[label] ?? ''} useQuestion={q => { setSource('指定题目'); write(q) }} />}
        </div>)}
        {tags.length > 0 ? <div className="space-y-2"><p>可选考点会影响题目，保存复盘时题干也会保存。</p>
          <div className="flex flex-wrap gap-3">{tags.map(t => <label className="flex items-center gap-1" key={t}><input type="checkbox" checked={interests.includes(t)} onChange={e => exclude(e.target.checked ? excluded.filter(v => v !== t) : [...excluded, t])} />{t}</label>)}</div>
        </div> : Object.values(texts).some(Boolean) && <Notice>未命中预设考点。仍可手动指定首题。</Notice>}
        <p className="text-xs text-muted">当前页关闭后未保存的训练将丢失。严格计时到期会锁定本轮回答。可单独授权录音和语音转写。录音不写入面试历史。</p>
        <button className="ui-btn ui-btn-primary" disabled={!valid} onClick={begin}>开始岗位面试</button>
      </div>
    </Card>
  </div>
}
