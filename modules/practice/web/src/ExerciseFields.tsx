/** 题库编辑和临时试做共用题型控件。只有明确提交发布表单才会调用写入函数。 */
import { useId, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import type { MediaClip } from './mediaTimeline'
import { Card, Field } from './runtime'

/** 行号相对全文，起止均包含。音视频片段不接受额外的行号。来源为资料时只保存定位，题目不保存设备正文副本。 */
export type ReadingLines = { from: number; to: number; clip?: never } | { clip: MediaClip; from?: never; to?: never }
/** 独立题在类型层面也禁止带入来源，即使是临时试做和编辑草稿也不允许夹带私有标识。 */
export type Variation = { step: string; difficulty: string; minutes: number } & (
  | { detached: true; reading?: never; merge_heads?: never; origin?: never; head?: never }
  | { detached?: false; reading?: ReadingLines; merge_heads?: string[]; origin: string; head: string }
)
export const kinds = { single: '单选', multi: '多选', judge: '判断', blank: '填空', short: '简答', teach: '费曼讲解' }
export type Question = { subject?: string; variation?: Variation; id: string; version: number; kind: keyof typeof kinds; prompt: string; options?: string[]; hint?: string; key?: string; reason?: string }
export type Save = (command: { action: string; base?: string; [key: string]: unknown }) => Promise<string | undefined>

/** ExerciseEditor 接收原题 q、保存函数 save、可选本页试做回调 tryDraft 与关闭回调 close，返回发布表单。未通过校验时保留未发布的输入。 */
export function ExerciseEditor({ q, save, tryDraft, close }: { q?: Question; tryDraft?: (q: Question) => void; save: Save; close: (id?: string) => void }) {
  // 只有尚未入库的临时题可带入答案。修订任何已发布题目都须重新填写，不能通过编辑器绕开辅助规则。
  const draft = q?.version === 0 ? q : undefined
  const [kind, setKind] = useState<Question['kind']>(q?.kind ?? 'single')
  const [approved, allow] = useState(false)
  const independent = !!draft?.variation?.detached
  const choice = kind === 'single' || kind === 'multi'
  /** publish 接收表单提交事件，返回异步完成信号。修订重新确认参考答案，避免在练习前通过编辑入口泄露。 */
  async function publish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    /** value 接收字段名，返回去掉首尾空白的文本，缺失返回空串，无异常。 */
    const value = (name: string) => String(form.get(name) ?? '').trim()
    const exercise = { subject: value('subject') || undefined, kind, prompt: value('prompt'), options: choice ? value('options').split('\n').map(x => x.trim()) : undefined,
      key: choice ? value('key').toUpperCase() : value('key'), hint: value('hint'), reason: value('reason') }
    // 试做和发布分别处理。即使浏览器没有提供提交按钮，也只能进入试做，不能把回车解释为入库许可。
    if (tryDraft && draft && (event.nativeEvent as SubmitEvent).submitter?.getAttribute('value') !== 'publish') {
      tryDraft({ ...draft, ...exercise })
      return
    }
    if (independent && !approved) return
    const id = await save({ action: 'exercise', base: q?.id || undefined, variation: draft?.variation, exercise })
    if (id) close(id)
  }
  return <Card title={draft?.variation ? '核对并发布 · ' + draft.variation.step + '变式' : draft ? '核对导师生成的临时题' : q ? '发布新版本' : '自建训练题'} description="请重新确认提示和答案。已开始的训练和历史记录继续使用原版。">
    <form onSubmit={publish} onChange={event => {
      // 许可只覆盖本人看过的这一版。修改答案、选项或题干后重新确认，临时试做始终不要求发布授权。
      if (approved && (event.target as HTMLElement).getAttribute('name') !== 'publishConsent') allow(false)
    }} className="space-y-3 text-sm">
      <Field label="学科（可选）" hint="随本版题目同步，导出题包时一并分享。">
        <input className="ui-input w-full" name="subject" maxLength={40} defaultValue={q?.subject} placeholder="例如，英语或离散数学" />
      </Field>
      <Field label="题型"><select className="ui-select" value={kind} onChange={e => setKind(e.target.value as Question['kind'])}>
        {Object.entries(kinds).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
      </select></Field>
      <Field label="题面"><textarea className="ui-textarea" name="prompt" rows={3} defaultValue={q?.prompt} required /></Field>
      {choice && <Field label="选项 · 从 A 开始，每行一个，共 2 至 8 项"><textarea className="ui-textarea" rows={4} name="options" defaultValue={q?.options?.join('\n')} required /></Field>}
      <Field label={choice ? '正确选项 · 按顺序填写字母，如 A 或 ACD' : kind === 'blank' ? '可接受的答案 · 每行一个，区分大小写' : '参考答案'}>
        {kind === 'judge' ? <select name="key" defaultValue={draft?.key} className="ui-select"><option>对</option><option>错</option></select> : <textarea key={kind} className="ui-textarea" name="key" defaultValue={kind === draft?.kind ? draft.key : undefined} required />}
      </Field>
      <Field label="提示"><input className="ui-input" name="hint" defaultValue={draft?.hint} required /></Field>
      <Field label="答案依据"><textarea className="ui-textarea" name="reason" defaultValue={draft?.reason} required /></Field>
      {independent && <label className="flex items-start gap-2">
        <input type="checkbox" name="publishConsent" checked={approved} onChange={event => allow(event.target.checked)} />
        我已核对题目、选项、答案、提示与依据，移除私人信息，同意将本题加入普通题库并随学习同步、备份。
      </label>}
      <div className="flex flex-wrap gap-2">
        {tryDraft && draft && <button className="ui-btn" type="submit" value="trial">仅在本页试做</button>}
        <button className="ui-btn ui-btn-primary" type="submit" disabled={independent && !approved} value="publish">{draft?.variation ? '确认发布变式' : '发布并选中'}</button><button type="button" className="ui-btn" onClick={() => close()}>取消</button></div>
    </form>
  </Card>
}

/** ResponseInput 接收当前题目、文本和更新函数，返回对应题型的输入控件。多选字母按题序去重，无持久化或网络异常。 */
export function ResponseInput({ q, value, change }: { q: Question; value: string; change: (v: string) => void }) {
  // 同屏试做多道单选题时，每道题使用独立控件组，避免选择后清除其他题的答案。
  const group = useId()
  const multi = q.kind === 'multi'
  if (!q.options && q.kind !== 'judge') return <textarea aria-label="我的回答" className="ui-textarea w-full" rows={q.kind === 'blank' ? 2 : 6} value={value} onChange={e => change(e.target.value)} placeholder="写下你的回答" />
  return <div className="grid gap-2">{(q.options || ['对', '错']).map((text, i) => {
    const token = q.options ? String.fromCharCode(65 + i) : text
    const checked = value.includes(token)
    return <label key={token} className={'flex cursor-pointer items-start gap-3 rounded-lg border p-3 ' + (checked ? 'border-current font-medium' : 'border-hairline')}>
      <input className="mt-1" name={group} type={multi ? 'checkbox' : 'radio'} checked={checked}
        onChange={() => change(!multi ? token : checked ? value.replace(token, '') : [...value, token].sort().join(''))} />
      <span>{q.options && token + '. '}{text}</span>
    </label>
  })}</div>
}

/** useSubmitKey 无参数，返回提交按钮引用和作答区的键盘处理函数。线上与离线保持相同的输入法、弹层和禁用态检查，错误由提交按钮处理。 */
export function useSubmitKey() {
  const submit = useRef<HTMLButtonElement>(null)
  /** submitKey 接收作答区键盘事件，无返回值。只在本人回答和自评区域生效，避开导师输入框、中文候选及重复按键。 */
  function submitKey(e: KeyboardEvent) {
    if (e.key !== 'Enter' || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.repeat || e.defaultPrevented ||
      e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || !submit.current || submit.current.matches(':disabled')) return
    if (document.querySelector('dialog[open], [aria-modal="true"]:not([aria-hidden="true"]), [role="listbox"]:not([hidden])')) return
    // 经同一按钮进入写入互斥与幂等重试逻辑。评分缺失、提交中及基线失效时保留原输入。
    e.preventDefault()
    submit.current.click()
  }
  return { submit, submitKey }
}
