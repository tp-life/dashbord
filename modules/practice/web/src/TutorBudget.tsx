/** 导师额度按同一工作台的所有入口共用。本页编辑可同步的规则，不传递本机调用流水或任何模型凭据。 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, Field, Notice } from './runtime'
import { errText, newID } from './shared'

const path = '/api/practice/tutor?budget=1'
const modes = { manual: '按次确认，不设额度', limited: '启用共享预算', off: '暂停全部导师调用' }
const labels = { day_calls: '每日次数', month_calls: '每月次数', day_tokens: '每日 tokens', month_tokens: '每月 tokens' }
const roleLabels = { light_model: '轻量 · 字幕翻译、提取与制卡', code_model: '编程 · 源码精读与代码点评', reason_model: '推理 · 规划、归因与评价' }
type Limit = keyof typeof labels
type Role = keyof typeof roleLabels
type Rule = Record<Limit, number> & Partial<Record<Role, string>> & { local_only?: boolean; id?: string; mode: keyof typeof modes; input_rate: number; output_rate: number; price_route?: string; service?: string }
type Meter = { calls: number; tokens: number; held: number; micros: number; unpriced: number }
type Budget = { destination?: { site: string; model: string; provider: string; proxy: boolean }; route: string; current: Rule; editable: boolean; blocked?: string; today?: Meter; month?: Meter
  policy: { choices: Rule[]; heads: string[]; incomplete: boolean } }
export type Quote = { revision: string; reserved: number; micros: number }

/** cost 接收整数微美元，返回可核对的估算字符串。零表示未定价，不能声称免费，无异常。 */
export function cost(micros: number) {
  return micros > 0 ? '估算 $' + (micros / 1000000).toFixed(6) : '费用未知'
}

/** QuoteLine 接收本次预估和输出上限，返回发送前的预留说明。旧服务未提供预估时只说明已知限制。 */
export function QuoteLine({ quote, limit }: { quote?: Quote; limit: number }) {
  return <p>最多请求 {limit} 个输出 tokens。{quote ? '按输入字节、消息开销和输出上限预留 ' + quote.reserved + ' tokens，' + cost(quote.micros) : '单次费用未知'}。实际用量和费用以服务商账单为准，已发送的内容和费用无法撤回。</p>
}

/** Usage 接收周期 label、当前规则 rule 和本机占用 meter，返回本期用量与待核对项，缺少记账权限时由上层隐藏。 */
function Usage({ label, rule, meter }: { label: '今日' | '本月'; rule: Rule; meter: Meter }) {
  const calls = label === '今日' ? rule.day_calls : rule.month_calls
  const tokens = label === '今日' ? rule.day_tokens : rule.month_tokens
  return <div className="rounded-lg border border-hairline p-3">
    <strong>{label}</strong>
    <p className="my-1 tabular-nums">{meter.calls}{calls ? ' / ' + calls : ''} 次 · {meter.tokens.toLocaleString()}{tokens ? ' / ' + tokens.toLocaleString() : ''} tokens</p>
    <p className="text-xs text-muted">其中预留 {meter.held.toLocaleString()} tokens · {cost(meter.micros)} · {meter.unpriced} 次未计价</p>
  </div>
}

/** Editor 接收当前预算快照 data、模型名 model 和保存回调 saved，返回编辑区。使用已显示的父版本提交，防止覆盖并发变更。 */
function Editor({ data, model, saved }: { data: Budget; model?: string; saved: () => void }) {
  const { current, policy, route, destination } = data
  const [mode, setMode] = useState(current.mode || 'off')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef<{ body: string; id: string } | undefined>(undefined)
  const lock = useRef(false)

  /** submit 接收预算表单事件 event，返回异步写入结果。重试复用同号，价格以每百万 tokens 的千分之一美元传输，避免浮点累计误差。 */
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (lock.current) return
    const form = new FormData(event.currentTarget)
    // 模型名称只随受当前记账服务约束的限额规则提交。换模型后清空旧单价，避免用另一站点的价格计算。
    const limits = { mode, local_only: form.has('local_only'),
      light_model: String(form.get('light_model') ?? '').trim(), code_model: String(form.get('code_model') ?? '').trim(),
      reason_model: String(form.get('reason_model') ?? '').trim(), day_calls: Number(form.get('day_calls')), month_calls: Number(form.get('month_calls')),
      day_tokens: Number(form.get('day_tokens')), month_tokens: Number(form.get('month_tokens')),
      input_rate: Math.round(Number(form.get('input_rate')) * 1000), output_rate: Math.round(Number(form.get('output_rate')) * 1000) }
    const edit = { parents: policy.heads, limits, route: limits.input_rate || limits.light_model || limits.code_model || limits.reason_model ? route : '', confirm: true }
    const body = JSON.stringify(edit)
    if (pending.current?.body !== body) pending.current = { body, id: newID() }
    lock.current = true
    setBusy(true)
    setError('')
    try {
      await api(path, { method: 'POST', body: JSON.stringify({ ...edit, id: pending.current.id }) })
      saved()
    } catch (e) { setError(errText(e, '预算未确认，请刷新后核对')) }
    finally { lock.current = false; setBusy(false) }
  }

  return <form onSubmit={submit}>
    <fieldset disabled={busy} className="space-y-3">
      {policy.choices.length > 1 && <div>
        <p>请选择合并后的规则。所有分支统一前不会发送请求。</p>
        {policy.choices.map(c => <p key={c.id}>{modes[c.mode]} · {c.service?.slice(0, 8) || '未绑定'} · 日 / 月次数 {c.day_calls} / {c.month_calls} · tokens {c.day_tokens} / {c.month_tokens}</p>)}
      </div>}
      <Field label="调用方式"><select className="ui-select w-full" aria-label="导师预算方式" value={mode} onChange={e => setMode(e.target.value as Rule['mode'])}>
        {Object.entries(modes).map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></Field>
      {mode === 'limited' && <>
        <p>设置至少一项上限，空白或 0 表示该项不限。连接此服务的终端共用额度。独立服务同步规则后无法代扣，请从此服务发起调用。</p>
        <div className="grid gap-3 sm:grid-cols-2">
          {(Object.keys(labels) as Limit[]).map(k => <Field key={k} label={labels[k]}>
            <input className="ui-input w-full" aria-label={labels[k]} type="number" min={0} max={k.endsWith('calls') ? 1000000 : 1000000000}
              step={1} name={k} defaultValue={current[k] || ''} placeholder="不限" />
          </Field>)}
        </div>
        <label className="flex items-start gap-2">
          <input name="local_only" type="checkbox" defaultChecked={!!current.local_only} />
          仅本机直连，拒绝代理和非回环地址（包括导师语音转写）。请自行核实本机服务不会转发。
        </label>
        {route && destination && <div className="space-y-2">
          <h4 className="font-medium">按用途选择模型</h4>
          <p className="break-all">{destination.provider} · {destination.site} · {destination.proxy ? '经代理' : '直连'} · 默认 {destination.model}</p>
          <p className="text-xs text-muted">填写同一服务的公开模型名，随预算规则同步。留空沿用默认模型。不可用时停止，其他模型单价未知，只能逐次确认。语音使用独立配置。</p>
          {current.price_route && current.price_route !== route && <Notice tone="warn">宿主配置已变化，请重新核对用途模型和价格。</Notice>}
          {(Object.keys(roleLabels) as Role[]).map(key => <Field key={key} label={roleLabels[key]}>
            <input className="ui-input w-full" name={key} aria-label={roleLabels[key]} maxLength={128} placeholder={destination.model}
              defaultValue={current.price_route === route ? current[key] : ''} autoComplete="off" />
          </Field>)}
          <p>可选单价 · {destination.model || model} · 美元 / 百万 tokens。更换站点或模型后须重新定价。</p>
          <div className="grid gap-3 sm:grid-cols-2">{(['input_rate', 'output_rate'] as const).map(k => <Field key={k} label={k === 'input_rate' ? '输入单价' : '输出单价'}>
            <input className="ui-input w-full" type="number" name={k} min="0" max="10000" step="0.001"
              defaultValue={current.price_route === route ? current[k] / 1000 : ''} placeholder="未定价" />
          </Field>)}</div>
        </div>}
      </>}
      {current.local_only && mode === 'manual' && <Notice tone="warn">改为按次确认将同时解除仅本机直连限制。</Notice>}
      <p className="text-xs text-muted">保存将撤销旧预览，停止正在进行的调用。切换为按次确认会解除共享额度限制。暂停后仍可手动学习。恢复调用时需重新确认额度。</p>
      {error && <Notice tone="error">{error}</Notice>}
      <button type="submit" className="ui-btn ui-btn-primary">确认保存导师预算</button>
    </fieldset>
  </form>
}

/** TutorBudget 接收刷新序号、当前模型及变更回调，返回规则与账单概览。切换版本时丢弃旧表单，迟到响应不得覆盖新数据。 */
export function TutorBudget({ rev, refresh, model, saved }: { rev: number; refresh: number; model?: string; saved: () => void }) {
  const [data, setData] = useState<Budget>()
  const [error, setError] = useState('')
  useEffect(() => {
    let stale = false
    api<Budget>(path).then(v => { if (!stale) { setData(v); setError('') } }).catch(e => {
      if (!stale) { setData(undefined); setError(errText(e, '无法读取导师额度')) }
    })
    return () => { stale = true }
  }, [rev, refresh])
  if (error) return <Notice tone="error">{error}</Notice>
  if (!data) return null
  return <div className="space-y-2 text-sm">
    {data.blocked && <Notice tone="warn">{data.blocked}</Notice>}
    <details className="rounded-lg border border-hairline p-3">
      <summary className="cursor-pointer font-medium">导师预算 · {modes[data.current.mode] || '需要核对'}{data.current.local_only && ' · 仅本机直连'}</summary>
      <div className="mt-3 space-y-3">
        {data.today && data.month && <div className="grid gap-2 sm:grid-cols-2">
          <Usage label="今日" meter={data.today} rule={data.current} />
          <Usage label="本月" meter={data.month} rule={data.current} />
        </div>}
        <p className="text-xs text-muted">按工作台服务本地日期统计全部导师入口，包含设置之前的本期调用。回执用量缺失时保留预留，核对未计费后释放。估算只统计已取得用量和单价的调用。</p>
        {data.editable && <Editor key={data.policy.heads.join() + data.route} data={data} model={model} saved={saved} />}
      </div>
    </details>
  </div>
}
