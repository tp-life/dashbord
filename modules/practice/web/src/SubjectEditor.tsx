/** 学科模板配置器。所有修改仅在当前草案生效；导入内容只展示为普通文字，提交前由本人检查题面与答案。 */
import { useState } from 'react'
import { Card, Field, Notice } from './runtime'
import { kinds } from './ExerciseFields'
import { formats, unit, type Edition, type Plan, type SubjectQuestion, type Unit } from './subjectPlans'

export type Draft = { plan: Plan; parent?: Edition; tags?: string[]; favorite?: boolean }
type Props = { draft: Draft; busy: boolean; cancel: () => void; commit: (d: Draft) => void }

/** SubjectEditor 接收初始草案、互斥状态与取消和提交回调，返回可重排的学科模板表单。失败不丢失输入，保存旧版本会产生单独分支。 */
export function SubjectEditor({ draft, busy, cancel, commit }: Props) {
  const [plan, edit] = useState(draft.plan)
  const [rubric, setRubric] = useState(plan.rubric.join('\n'))
  const [tags, setTags] = useState(draft.tags?.join('，') || '')
  const [favorite, star] = useState(!!draft.favorite)
  const [index, select] = useState(0)
  const current = plan.steps[index]
  const question = current.exercise
  /** patch 接收当前步骤部分字段，无返回值。按位置替换，避免编辑原模板或其他实例。 */
  function patch(value: Partial<Unit>) {
    edit({ ...plan, steps: plan.steps.map((s,i) => i === index ? { ...s, ...value } : s) })
  }
  /** change 接收题目字段，无返回值。切换题型时由调用者统一清除不兼容的答案与选项。 */
  function change(value: Partial<SubjectQuestion>) { patch({ exercise: { ...question,...value } }) }
  /** move 接收目标下标，无返回值。仅移动当前环节，重新生成目标时依照新顺序建立前置关系。 */
  function move(to: number) {
    if (to<0 || to>=plan.steps.length) return
    const steps = [...plan.steps]
    steps.splice(index,1); steps.splice(to,0,current)
    edit({ ...plan, steps }); select(to)
  }
  /** save 无参数，规范化标题、选项和标签，递交完整版本，无返回值。服务端拒绝错误答案或重复评价项。 */
  function save() {
    const steps = plan.steps.map(s => {
      const q = s.exercise
      return { ...s, name:s.name.trim(), evidence:s.evidence.trim(), exercise: { ...q, prompt:q.prompt.trim(), hint:q.hint.trim(), reason:q.reason.trim(),
        key: q.options ? q.key.toUpperCase().trim() : q.key.trim(), options: q.options?.map(o=>o.trim()) } }
    })
    commit({ parent:draft.parent, favorite, tags:tags.split(/[,，]/).map(t=>t.trim()).filter(Boolean),
      plan: { ...plan, title:plan.title.trim(), subject:plan.subject.trim(), criteria:plan.criteria.trim(), steps, rubric:rubric.split('\n').map(d=>d.trim()).filter(Boolean) } })
  }
  return <fieldset className="min-w-0 space-y-4 text-sm" disabled={busy}>
    <Card title={draft.parent ? '修订第 ' + draft.parent.seq + ' 版' : '创建学科模板'} description="先设置目标和评价方法，再逐步调整训练顺序。保存模板不会启动学习。">
      <div className="grid min-w-0 gap-3 sm:grid-cols-2">
        <Field label="模板标题"><input aria-label="模板标题" className="ui-input w-full" maxLength={90} value={plan.title} onChange={e=>edit({...plan,title:e.target.value})} /></Field>
        <Field label="学科"><input aria-label="模板学科" className="ui-input w-full" maxLength={40} value={plan.subject} onChange={e=>edit({...plan,subject:e.target.value})} /></Field>
        <Field label="每日分钟"><input className="ui-input w-full" type="number" min={1} max={1440} value={plan.minutes || ''} onChange={e=>edit({...plan,minutes:Number(e.target.value)})} /></Field>
        <Field label="每次提交后几天复习"><input aria-label="模板复习间隔" className="ui-input w-full" type="number" min={1} max={365} value={plan.review_days || ''} onChange={e=>edit({...plan,review_days:Number(e.target.value)})} /></Field>
        <Field label="验收条件 · 每行一项"><textarea aria-label="模板验收条件" rows={3} className="ui-textarea w-full" value={plan.criteria} onChange={e=>edit({...plan,criteria:e.target.value})} /></Field>
        <Field label="评价维度 · 每行一项，最多六项"><textarea aria-label="评价维度" rows={3} className="ui-textarea w-full" value={rubric} onChange={e=>setRubric(e.target.value)} /></Field>
        <Field label="标签 · 使用逗号分隔"><input aria-label="模板标签" className="ui-input w-full" value={tags} onChange={e=>setTags(e.target.value)} /></Field>
        <label className="flex items-center gap-2"><input type="checkbox" checked={favorite} onChange={e=>star(e.target.checked)} />收藏这个模板</label>
      </div>
    </Card>
    <Card title="训练流程" description="每个环节对应目标中的一个步骤。按顺序开练，已完成的环节可反复练习。">
      <div className="min-w-0 space-y-3">
        <div className="flex flex-wrap gap-2">{plan.steps.map((s,i)=><button className={'ui-btn ui-btn-sm max-w-full ' + (i===index ? 'ui-btn-primary' : '')} key={i} onClick={()=>select(i)}><span className="truncate">{i+1} · {s.name || '未命名'}</span></button>)}</div>
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-sm" disabled={!index} onClick={()=>move(index-1)}>前移</button>
          <button className="ui-btn ui-btn-sm" disabled={index===plan.steps.length-1} onClick={()=>move(index+1)}>后移</button>
          <button className="ui-btn ui-btn-sm" disabled={plan.steps.length>=24} onClick={()=>{ edit({...plan,steps:[...plan.steps,unit()]}); select(plan.steps.length) }}>添加环节</button>
          <button className="ui-btn ui-btn-sm" disabled={plan.steps.length===1} onClick={()=>{
            if (!window.confirm('从当前草案移除本环节？')) return
            edit({...plan,steps:plan.steps.filter((_,i)=>i!==index)}); select(Math.max(0,index-1))
          }}>移除环节</button>
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="环节与知识点名称"><input aria-label="环节名称" className="ui-input w-full" maxLength={70} value={current.name} onChange={e=>patch({name:e.target.value})} /></Field>
          <Field label="预计分钟 · 限时考试以此计时"><input type="number" min={1} max={240} className="ui-input w-full" value={current.minutes || ''} onChange={e=>patch({minutes:Number(e.target.value)})} /></Field>
          <Field label="训练模式"><select className="ui-select w-full" aria-label="环节训练模式" value={current.mode} onChange={e=>patch({mode:e.target.value as Unit['mode']})}>
            {Object.entries(formats).map(([k,name])=><option key={k} value={k}>{name}</option>)}</select></Field>
          <Field label="题型"><select className="ui-select w-full" aria-label="环节题型" value={question.kind} onChange={e=>{
            const kind = e.target.value as SubjectQuestion['kind']
            change({kind,options:kind==='single'||kind==='multi'?['','']:undefined,key:kind==='judge'?'对':''})
          }}>{Object.entries(kinds).map(([k,name])=><option key={k} value={k}>{name}</option>)}</select></Field>
        </div>
        <Field label="证据要求"><input aria-label="证据要求" className="ui-input w-full" value={current.evidence} maxLength={300} onChange={e=>patch({evidence:e.target.value})} /></Field>
        <Field label="题面"><textarea aria-label="环节题面" className="ui-textarea w-full" value={question.prompt} rows={3} onChange={e=>change({prompt:e.target.value})} /></Field>
        {question.options && <Field label="选项 · 每行一项，从 A 开始"><textarea className="ui-textarea w-full" aria-label="环节选项" rows={4} value={question.options.join('\n')} onChange={e=>change({options:e.target.value.split('\n')})} /></Field>}
        <Field label={question.options ? '答案字母 · 按顺序填写，如 AC' : question.kind==='blank' ? '可接受的答案 · 每行一个' : '参考答案'}>
          {question.kind==='judge' ? <select aria-label="环节答案" className="ui-select" value={question.key} onChange={e=>change({key:e.target.value})}><option>对</option><option>错</option></select> :
          <textarea aria-label="环节答案" className="ui-textarea w-full" rows={2} value={question.key} onChange={e=>change({key:e.target.value})} />}</Field>
        <Field label="提示"><input aria-label="环节提示" className="ui-input w-full" value={question.hint} onChange={e=>change({hint:e.target.value})} /></Field>
        <Field label="答案依据"><textarea aria-label="环节依据" className="ui-textarea w-full" rows={2} value={question.reason} onChange={e=>change({reason:e.target.value})} /></Field>
      </div>
    </Card>
    <Notice>确认后模板正文和参考答案随学习同步、备份。首练按已核对答案记录，后续可以独立再练。</Notice>
    <div className="flex flex-wrap justify-end gap-2">
      <button className="ui-btn" onClick={cancel}>取消编辑</button>
      <button className="ui-btn ui-btn-primary" onClick={save}>{draft.parent ? '保存新版本' : '保存到我的模板'}</button>
    </div>
  </fieldset>
}
