/** 学习建议仅使用本地规则。偏好与本机通知分别保存，页面不申请浏览器权限、不发送模型请求。 */
import { useReturnPoint } from './studyReturn'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Field, Notice, useLiveEvent } from './runtime'
import { errText, newID } from './shared'

const path = '/api/practice/tutor/advice'
export const modes = { socratic: '苏格拉底', feynman: '费曼讲解', principles: '第一性原理', analogy: '类比', practice: '实战驱动', source: '源码精读', interviewer: '面试官', strict: '严格训练', quick: '快速解答' }
const levels = { silent: '静默', light: '轻度', standard: '标准', active: '积极' }
const descriptions = {
  silent: '只在私人导师页主动查看时给出建议。',
  light: '在今日计划里展示建议，不打断训练。',
  standard: '在今日计划里展示建议，训练结束时也会提示。',
  active: '在标准提醒之外，可单独授权本机通过工作台发送通知。',
}
type Rule = { mode?: keyof typeof modes | ''; level: keyof typeof levels; personalized: boolean; limit: number; from: string; until: string }
type Policy = Pick<Rule, 'level' | 'personalized' | 'limit'> & { heads: string[]; choices: (Rule & { id: string })[]; incomplete: boolean }
type Tip = { attempt?: string; mode: keyof typeof modes; key: string; kind: string; name?: string; concept?: string; scene?: string; reason: string; tab: 'mastery' | 'training' | 'today'; training?: boolean }
type Advice = { policy: Policy; granted: boolean; available: boolean; zone: string; hold?: string; tips: Tip[] }

/** options 接收已保存的选项并提取用户可编辑字段。剔除旧操作号和版本，防止误将旧版本当作新修订，无异常。 */
function options({ mode, level, personalized, limit, from, until }: Rule): Rule {
  return { mode, level, personalized, limit, from, until }
}

/** AdviceSettings 无参数，返回独立保存的提醒设置。网络失败保留草稿，跨端更新要求先核对新版本。 */
export function AdviceSettings() {
  const [state, setState] = useState<Advice>()
  const [draft, setDraft] = useState<Rule>()
  const [changed, setChanged] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const generation = useRef(0)
  const lock = useRef(false)

  // 接收宿主事件并按学习数据变动刷新，无返回值。保留用户正在编辑的副本，避免并发写入静默覆盖。
  useLiveEvent(ev => {
    if (lock.current || (ev.type !== 'practice.changed' && ev.type !== 'reset')) return
    if (draft) setChanged(true)
    else setRefresh(x => x + 1)
  })
  useEffect(() => {
    const ticket = ++generation.current
    api<Advice>(path + '?place=settings').then(result => {
      if (ticket === generation.current) { setState(result); setError('') }
    }).catch(e => { if (ticket === generation.current) setError(errText(e, '提醒偏好读取失败')) })
    return () => { generation.current++ }
  }, [refresh])

  /** submit 接收保存、授权或撤销命令，异步更新当前许可。用同步锁防止连续操作，错误时不推断许可已生效。 */
  async function submit(action: 'save' | 'grant' | 'revoke') {
    if (lock.current || !state) return
    lock.current = true
    generation.current++
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const command = action === 'save' ? { action, rule: { ...draft, id: newID(), parents: state.policy.heads } }
        : action === 'grant' ? { action, revision: state.policy.heads[0] } : { action }
      const result = await api<Advice>(path, { method: 'POST', body: JSON.stringify(command) })
      setState(result)
      if (action !== 'revoke') { setDraft(undefined); setChanged(false) }
      setNotice(action === 'save' ? '提醒偏好已保存。' : action === 'grant' ? '已授权本机通知。' : '已撤销本机通知。')
    } catch (e) {
      setError(errText(e, '操作未确认，请重新读取提醒设置。'))
    } finally { lock.current = false; setBusy(false) }
  }

  const p = state?.policy
  const rule = draft ?? (p && options(p.choices[0] ?? { ...p, from: '', until: '' }))
  /** reset 无参数，丢弃本页未保存的修改并重新读取，不写入服务器，加载失败在卡片内提示。 */
  function reset() {
    setState(undefined); setDraft(undefined); setChanged(false); setNotice(''); setRefresh(x => x + 1)
  }
  return <Card title="主动学习建议" description="使用本地学习记录，不调用模型，不修改计划。设置随学习模块同步。">
    {error && <Notice tone="error">{error} <button className="underline" onClick={reset}>重新读取</button></Notice>}
    {state && p && rule && <fieldset disabled={busy} className="min-w-0 space-y-3 text-sm">
      {p.incomplete && <Notice>有提醒版本尚未同步，已暂停主动建议。请在同步完成后重新读取。</Notice>}
      {p.choices.length > 1 && <Notice>
        <p>多台设备分别修改了提醒。当前按{levels[p.level]}、每天最多 {p.limit} 次和所有免打扰时段执行。请选择一个版本，核对后保存。</p>
        {p.choices.map(v => <button key={v.id} type="button" className="ui-btn ui-btn-sm mr-1 mt-2" onClick={() => setDraft(options(v))}>
          {levels[v.level]} · {v.limit} 次 · {v.from ? v.from + ' – ' + v.until : '不限时段'} · {v.personalized ? '个性化' : '关闭个性化'} · {v.mode ? modes[v.mode] : '按阶段推荐'}
        </button>)}
      </Notice>}
      {changed && <Notice>学习记录有更新。<button type="button" className="underline" onClick={reset}>放弃未保存的修改并刷新</button></Notice>}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="主动程度" hint={descriptions[rule.level]}>
          <select className="ui-select w-full" value={rule.level} onChange={e => setDraft({ ...rule, level: e.target.value as Rule['level'] })}>
            {Object.entries(levels).map(([key, name]) => <option value={key} key={key}>{name}</option>)}
          </select>
        </Field>
        <Field label="每日提醒上限" hint="训练提示与通知至少间隔两小时，同一原因 24 小时内只提醒一次。首页清单不计次数。">
          <select className="ui-select w-full" value={rule.limit} onChange={e => setDraft({ ...rule, limit: Number(e.target.value) })}>
            {[1, 2, 3, 4, 5].map(n => <option key={n} value={n}>{n} 次</option>)}
          </select>
        </Field>
      </div>
      <Field label="推荐教学方式" hint="只影响本地建议。每次辅导可以自行选择，应用建议时不会附加原作答。">
        <select className="ui-select" value={rule.mode ?? ''} onChange={e => setDraft({ ...rule, mode: e.target.value as Rule['mode'] })}>
          <option value="">按学习阶段与表现推荐</option>
          {Object.entries(modes).map(([key, name]) => <option key={key} value={key}>{name}</option>)}
        </select>
      </Field>
      <label className="flex items-center gap-2"><input type="checkbox" checked={rule.personalized} onChange={e => setDraft({ ...rule, personalized: e.target.checked })} />
        根据学习行为主动推荐</label>
      <label className="flex items-center gap-2"><input type="checkbox" checked={!!(rule.from || rule.until)} onChange={e => setDraft({ ...rule, from: e.target.checked ? '22:00' : '', until: e.target.checked ? '08:00' : '' })} />
        设置免打扰时段 · {state.zone}</label>
      {(rule.from || rule.until) && <div className="grid grid-cols-2 gap-3">
        <Field label="免打扰开始"><input type="time" className="ui-input w-full" value={rule.from} onChange={e => setDraft({ ...rule, from: e.target.value })} /></Field>
        <Field label="免打扰结束"><input type="time" className="ui-input w-full" value={rule.until} onChange={e => setDraft({ ...rule, until: e.target.value })} /></Field>
      </div>}
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" className="ui-btn ui-btn-primary" disabled={!draft || p.incomplete} onClick={() => submit('save')}>保存提醒偏好</button>
        {draft && <button type="button" className="ui-btn" onClick={reset}>取消修改</button>}
        {notice && <span role="status">{notice}</span>}
      </div>
      {(state.granted || rule.level === 'active') && <div className="space-y-2 border-t border-hairline pt-3">
        <p className="text-xs text-muted">本机授权后，工作台可通过已启用的桌面、Web Push 和 Webhook 通道发送通用提示，不含学习内容。更改偏好或恢复备份后须重新授权。</p>
        {state.granted ? <button type="button" className="ui-btn" onClick={() => submit('revoke')}>撤销本机通知</button>
          : !state.available ? <p>本机推送模块不可用，仍可使用站内建议。</p>
            : !rule.personalized ? <p>已关闭行为推荐，不发送通知。</p>
              : <button type="button" className="ui-btn" disabled={!!draft || p.incomplete || p.heads.length !== 1} onClick={() => submit('grant')}>授权本机发送学习通知</button>}
      </div>}
    </fieldset>}
  </Card>
}

/** AdviceList 接收已筛选的建议和可选场景导航，返回本地可执行入口。失效引用仍可回到训练列表，无网络请求。 */
function AdviceList({ tips, open, choose, remember }: { remember?: ReturnType<typeof useReturnPoint>['remember']; tips: Tip[]; choose?: (value: keyof typeof modes) => void; open?: (id: string, scene: string) => void }) {
  return <div className="divide-y divide-hairline">{tips.map(item => <div key={item.key} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
    <div className="min-w-0 flex-1">{(item.name || item.scene) && <p className="break-words font-medium">{[item.name, item.scene].filter(Boolean).join(' · ')}</p>}
      <p>{item.reason}</p>
      {item.mode && <p className="mt-1 text-xs text-muted">推荐教学方式 · {modes[item.mode]}</p>}</div>
    {choose && item.mode && <button type="button" className="ui-btn ui-btn-sm" onClick={() => choose(item.mode)}>选用{modes[item.mode]}</button>}
    {item.tab === 'mastery' && (open ? <button type="button" className="ui-btn ui-btn-sm" data-study-return={remember && item.key + ":evidence"} onClick={e => { remember?.(e); open(item.concept!, item.scene!) }}>查看证据</button>
      : <a className="ui-btn ui-btn-sm" href={'#practice/mastery:' + item.concept}>查看证据</a>)}
    {item.training && <a onClick={remember} data-study-return={remember && item.key + ":training"} href={item.attempt ? '#practice/weak:' + item.attempt : '#practice/training' + (item.concept ? ':' + item.concept : '')} className="ui-btn ui-btn-sm">{item.attempt ? '薄弱点专项' : '专项训练'}</a>}
    {item.tab === 'today' && <a href="#practice/today" className="ui-btn ui-btn-sm">今日计划</a>}
  </div>)}</div>
}

/** useHomeAdvice 接收刷新序号 rev 和前台标记 active，返回首页允许显示的建议及读取状态。网络错误清空旧建议，不尝试调用模型。 */
function useHomeAdvice(rev: number, active: boolean) {
  const [result, setResult] = useState<{ rev: number; data?: Advice; failed?: boolean }>()
  useEffect(() => {
    if (!active) { setResult(undefined); return }
    let ticket = 0
    /** read 无参数，异步读取当前权限内的建议，无返回值。切到后台立即撤下旧内容，迟来的结果不能绕过新授权。 */
    function read() {
      const index = ++ticket
      if (document.hidden) { setResult(undefined); return }
      api<Advice>(path + '?place=home', { timeoutMs: 12000 })
        .then(data => { if (index === ticket) setResult({ rev, data }) })
        .catch(() => { if (index === ticket) setResult({ rev, failed: true }) })
    }
    // 除学习事件外每分钟核对一次休假和免打扰边界，不在后台轮询或占用主动通知额度。
    read()
    const timer = window.setInterval(read, 60000)
    document.addEventListener('visibilitychange', read)
    return () => { ticket++; window.clearInterval(timer); document.removeEventListener('visibilitychange', read) }
  }, [rev, active])
  return active && result?.rev === rev ? result : undefined
}

/** HomeAdvice 接收学习刷新序号和知识点导航回调，返回学习页清单。静默或暂无建议时隐藏，失败只开放重试，避免重新显示已被撤回的建议。 */
export function HomeAdvice({ rev, open }: { rev: number; open: (id: string, scene: string) => void }) {
  const [retry, refresh] = useState(0)
  const result = useHomeAdvice(rev + retry, true)
  const tips = result?.data?.tips
  const { remember } = useReturnPoint('today', !!result)
  if (result?.failed) return <div data-study-fallback="today"><Notice tone="warn">暂时无法读取学习建议。
    <button type="button" className="underline" onClick={() => refresh(n => n + 1)}>重试建议</button>
  </Notice></div>
  return tips?.length ? <Card title="学习建议" description="根据本地记录整理，未调用模型。"><div data-study-fallback="today"><AdviceList tips={tips} open={open} remember={remember} /></div></Card> : null
}

/** adviceEmpty 接收已授权的首页快照，返回当前无建议的原因。只展示策略状态，不回显已撤销授权的学习内容，无外部错误。 */
function adviceEmpty(data: Advice) {
  if (data.policy.incomplete) return '提醒设置正在同步，暂不展示建议。'
  if (data.policy.level === 'silent') return '已开启静默模式，可在私人导师页手动查看。'
  if (!data.policy.personalized) return '已关闭个性化建议，可在学习设置中调整。'
  return data.hold ? data.hold + '，暂不展示建议。' : '当前没有需要处理的建议。'
}

/** PracticeAdviceWidget 接收首页前台标记 active，返回可选的导师建议组件。请求失败保留手动重试，点击入口仅导航。 */
export function PracticeAdviceWidget({ active = true }: { active?: boolean }) {
  const [rev, setRev] = useState(0)
  const result = useHomeAdvice(rev, active)
  /** refresh 无参数，立即撤下旧快照并安排刷新，无返回值。权限与考试状态由服务端重新核对。 */
  function refresh() { setRev(n => n + 1) }
  useLiveEvent(event => {
    if (active && (event.type === 'practice.changed' || event.type === 'reset')) refresh()
  })
  if (!active) return null
  const data = result?.data
  return <Card title="导师建议" description="依据本地学习记录整理，不调用模型。"
    actions={<a href="#practice/tutor" className="ui-btn ui-btn-sm">私人导师</a>}>
    {result?.failed ? <Notice tone="warn">暂时无法读取建议。<button type="button" className="underline" onClick={refresh}>重试</button></Notice>
      : !data ? <div className="ui-skeleton h-12 rounded-lg" />
        : data.tips.length ? <AdviceList tips={data.tips.slice(0, 3)} />
          : <p className="text-sm text-muted">{adviceEmpty(data)}</p>}
    <div className="mt-3 flex flex-wrap justify-between gap-2 border-t border-hairline pt-2 text-xs text-muted">
      <a href="#practice/today">今日计划</a>
      <a href="#practice/settings">学习设置</a>
    </div>
  </Card>
}

/** FinishAdvice 接收已完成的训练版本号，返回本次获准显示的提示。推迟到挂载稳定后才占名额，失败不重发。 */
export function FinishAdvice({ head }: { head: string }) {
  const [tip, setTip] = useState<Tip>()
  useEffect(() => {
    let stale = false
    const timer = window.setTimeout(() => {
      if (!document.hidden) api<Advice>(path, { method: 'POST', body: JSON.stringify({ action: 'finish', head }) })
        .then(data => { if (!stale) setTip(data.tips[0]) }).catch(() => {})
    }, 150)
    return () => { stale = true; window.clearTimeout(timer) }
  }, [head])
  return tip ? <Notice>{tip.reason} <a href="#practice/tutor" className="underline">打开私人导师</a></Notice> : null
}

/** ManualAdvice 接收学习更新序号和可选的教学方式回调，返回按需查询入口。仅在用户点击后读取本地建议，考试期间由服务端拒绝展示。 */
export function ManualAdvice({ rev, choose }: { rev: number; choose?: (value: keyof typeof modes) => void }) {
  const [data, setData] = useState<Advice>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const generation = useRef(0)
  useEffect(() => { generation.current++; setData(undefined); setBusy(false) }, [rev])
  /** read 无参数，异步查看建议并返回完成状态。数据变化时忽略旧响应，失败时保留手动重试入口。 */
  async function read() {
    const ticket = ++generation.current
    setBusy(true); setError('')
    try {
      const result = await api<Advice>(path + '?place=manual')
      if (ticket === generation.current) setData(result)
    } catch (e) {
      if (ticket === generation.current) setError(errText(e, '学习建议读取失败'))
    } finally { if (ticket === generation.current) setBusy(false) }
  }
  return <div className="space-y-2">
    <button className="ui-btn" type="button" disabled={busy} onClick={read}>查看本地学习建议</button>
    {error && <Notice tone="error">{error}</Notice>}
    {data && (data.tips.length ? <AdviceList tips={data.tips} choose={choose} /> : <p className="text-xs text-muted">{data.hold || '暂时没有需要处理的学习建议。'}</p>)}
  </div>
}
