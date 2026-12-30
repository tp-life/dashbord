/** 导师记忆管理。只有用户确认的事实或推断才写入，编辑期间保留原版标识，其他设备的修改不会被旧页面覆盖。 */
import { useEffect, useRef, useState } from 'react'
import { PermissionChanges } from './PermissionChanges'
import { api, Card, Field, Notice, Page, PageHeader, useLiveEvent } from './runtime'
import { MemorySources, SourceEditor, type EvidenceRef } from './MemorySources'
import { errText, newID } from './shared'

export const memoryPath = '/api/practice/tutor/memories'
const categories = { background: '学习背景', goal: '长期目标', preference: '学习偏好', pace: '学习节奏', question: '历史疑问', mastery: '知识掌握', error: '高频错误', habit: '思维习惯' }
const scopes = { coach: '提问与讲解', diagnose: '起点诊断', route: '规划目标', exercise: '生成练习' }
type Access = { enabled: boolean; exchange: boolean; backup: boolean; revision: string }
type Fact = { records?: EvidenceRef[]; text: string; source: string; inferred: boolean; category: keyof typeof categories; purpose: keyof typeof scopes; goal?: string }
type Head = Fact & { revision: string; expires: number; reviewed: number }
type Usage = { at: number; version: string; model: string; purpose: keyof typeof scopes; state: string }
type Item = { insight?: string; allowed?: string[]; valid?: string[]; selection?: string; id: string; version: string; heads: Head[]; uses: Usage[] }
export type MemoryList = { access: Access; items: Item[] }
export type MemoryDraft = { text: string; goal: string; source: string }
type Editor = { allow?: string[]; id: string; version: string; days: number; fact: Fact }
type Goal = { id: string; goal: { status: string; title: string } }

/** create 接收可选的上轮推断，返回尚未保存的独立表单。默认仅用于提问，推断必须保留不确定性提示，无网络调用。 */
function create(seed?: MemoryDraft): Editor {
  return { id: newID(), version: '', days: 30, fact: { text: seed?.text || '', source: seed?.source || '', goal: seed?.goal || '', inferred: !!seed, category: seed ? 'habit' : 'preference', purpose: 'coach' } }
}

/** MemoryPermissions 无参数，返回设置页只读摘要。刷新仅拉取范围及调用状态，不提前加载记忆、原件或统计建议。 */
export function MemoryPermissions() {
  const [summary, setSummary] = useState<{ access: Access; grants: number; latest?: Usage }>()
  const [error, setError] = useState(false)
  const [refresh, setRefresh] = useState(0)
  // 权限在其他页面更改时重新核对，旧请求不允许覆盖后来的撤回结果。
  useLiveEvent(ev => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') setRefresh(v => v + 1)
  })
  useEffect(() => {
    let stale = false
    setSummary(undefined)
    setError(false)
    api<NonNullable<typeof summary>>(memoryPath + '?permissions=1').then(result => {
      if (!stale) setSummary(result)
    }).catch(() => { if (!stale) setError(true) })
    return () => { stale = true }
  }, [refresh])
  const last = summary?.latest
  return <Card title="导师记忆与授权" description="这里显示本机许可。实际同步还需开启学习同步。外发需在每次辅导中另行选取、预览和确认。">
    <div className="space-y-2 text-sm">
      {summary ? <>
        <p>本机记忆 · {summary.access.enabled ? '已开启' : '已关闭'}　同步 · {summary.access.exchange ? '允许' : '未授权'}　备份 · {summary.access.backup ? '允许' : '未授权'}</p>
        <p>已授予 {summary.grants} 条依据许可。引用时还需核对原记录和有效期。</p>
        <p className="text-xs text-muted">{last ? ['最近使用记忆', new Date(last.at * 1000).toLocaleString(), scopes[last.purpose] || last.purpose, last.model, last.state === 'done' ? '已收到回复' : '可能已发送，请核对调用记录'].join(' · ') : '本机暂无使用记忆的调用记录'}</p>
      </> : error ? <p role="alert">暂时无法核对记忆权限，请进入管理页重试。</p> : <p>正在核对本机许可…</p>}
      <a className="ui-btn" href="#practice/memories" target="_blank" rel="noopener noreferrer">管理导师记忆与权限（新标签页）</a>
    </div>
  </Card>
}

/** AccessForm 接收当前许可、忙碌状态与提交回调，返回本机独立授权控件。变更仅在确认后生效，由父页展示错误。 */
function AccessForm({ value, busy, save }: { value: Access; busy: boolean; save: (a: Access) => void }) {
  const [draft, setDraft] = useState(value)
  return <Card title={value.enabled ? '本机记忆已开启' : '本机记忆已关闭'} description="外发需在每次辅导中单独选取、预览并确认。关闭后停止引用和传输，保留已存条目。">
    <fieldset disabled={busy} className="space-y-3 text-sm">
      <label className="flex gap-2"><input type="checkbox" checked={draft.enabled} onChange={e => setDraft({ ...draft, enabled: e.target.checked, exchange: false, backup: false })} />允许在本机保存和选择长期记忆</label>
      <label className="flex gap-2"><input type="checkbox" disabled={!draft.enabled} checked={draft.exchange} onChange={e => setDraft({ ...draft, exchange: e.target.checked })} />允许学习同步收发已确认记忆、来源说明、记录关联和禁止标记</label>
      <label className="flex gap-2"><input type="checkbox" disabled={!draft.enabled} checked={draft.backup} onChange={e => setDraft({ ...draft, backup: e.target.checked })} />允许整机备份与模块快照包含这些记忆</label>
      <p className="text-xs text-muted">关闭本机记忆或恢复备份后，记录依据需逐条重新授权。关闭同步不清除历史副本，也无法撤回模型已收到的内容。要向其他设备传递删除，请先在同步开启时删除并完成同步。</p>
      <PermissionChanges entries={[
        { label: '本机保存和选择', saved: value.enabled, selected: draft.enabled },
        { label: '同步收发记忆', saved: value.exchange, selected: draft.exchange },
        { label: '快照和整机备份', saved: value.backup, selected: draft.backup },
      ]} />
      {value.enabled && !draft.enabled && <p className="text-tone-warn">还会撤回本机已授予的全部学习依据许可。</p>}
      <button className="ui-btn ui-btn-primary" disabled={value.enabled === draft.enabled && draft.exchange === value.exchange && draft.backup === value.backup} onClick={() => save(draft)}>确认本机权限</button>
    </fieldset>
  </Card>
}

/** MemoryView 接收学习刷新序号及可选候选推断，返回记忆管理页。授权或版本失效时禁止旧操作覆盖新数据。 */
export function MemoryView({ rev, seed }: { rev: number; seed?: MemoryDraft }) {
  const [data, setData] = useState<MemoryList>()
  // 保存上次成功读取的许可版本，防止另一个标签页撤权后，未提交的旧表单又带着原勾选授权。
  const lastAccess = useRef<string | undefined>(undefined)
  const [goals, setGoals] = useState<Goal[]>([])
  const [refresh, setRefresh] = useState(0)
  const [edit, setEdit] = useState<Editor | undefined>(() => seed ? create(seed) : undefined)
  const [remove, setRemove] = useState<Item>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  useEffect(() => {
    // 旧的响应不能在权限收窄后重新展示正文。载入失败时隐藏清单，避免用户继续操作失效版本。
    let stale = false
    api<MemoryList>(memoryPath).then(v => {
      if (stale) return
      const permissionChanged = lastAccess.current !== v.access.revision
      lastAccess.current = v.access.revision
      setData(v)
      if (!v.access.enabled) { setRemove(undefined); setEdit(current => seed && !current?.version && current ? { ...current, allow: [] } : undefined) }
      // 其他设备删除或禁止后不再展示旧分支。仅保留尚未入库的独立手填内容，防止因刷新丢失输入。
      else {
        setEdit(current => {
          if (!current || current.version && !v.items.some(item => item.id === current.id && item.version === current.version)) return undefined
          return permissionChanged ? { ...current, allow: [] } : current
        })
        setRemove(current => current && !v.items.some(item => item.version === current.version) ? undefined : current)
      }
    }).catch(e => { if (!stale) { setData(undefined); setError(errText(e, '读取记忆失败')) } })
    api<{ items: Goal[] }>('/api/practice/goals').then(v => {
      if (!stale) setGoals(v.items.filter(g => g.goal.status !== 'trashed'))
    }).catch(() => { if (!stale) setGoals([]) })
    return () => { stale = true }
  }, [rev, refresh])

  // 到期后不得继续展示上一轮计算的建议。定时器最多等待一天，避免长有效期超过浏览器整数范围。
  useEffect(() => {
    if (!data?.access.enabled) return
    const now = Date.now()
    const next = Math.min(...data.items.flatMap(item => item.heads.map(h => h.expires * 1000)).filter(t => t > now))
    if (!Number.isFinite(next)) return
    const timer = window.setTimeout(() => setRefresh(v => v + 1), Math.min(next - now + 100, 86400000))
    return () => window.clearTimeout(timer)
  }, [data])

  /** send 接收显式操作、变动字段和成功提示，返回写入任务。保留失败时的表单，冲突必须刷新并选取最新分支。 */
  async function send(action: string, fields: object, message: string) {
    if (!data || busy) return
    setBusy(true); setError(''); setNotice('')
    try {
      await api(memoryPath, { method: 'POST', body: JSON.stringify({ action, access: data.access, ...fields }) })
      if (action !== 'access') setEdit(undefined)
      setRemove(undefined); setNotice(message); setRefresh(v => v + 1)
    } catch (e) { setError(errText(e, '记忆保存失败，请核对本机权限和版本')) }
    finally { setBusy(false) }
  }
  /** change 接收当前表单字段，合并到未保存草案。没有编辑器时忽略，无返回值或网络错误。 */
  function change(fields: Partial<Fact>) {
    if (edit) setEdit({ ...edit, fact: { ...edit.fact, ...fields } })
  }
  /** revise 接收聚合及用户选择的分支，返回空。只带入可编辑字段，防止发送服务端生成的复核时间和版本。 */
  function revise(item: Item, h: Head) {
    const { text, source, inferred, purpose, category, goal, records } = h
    setRemove(undefined)
    setEdit({ id: item.id, version: item.version, days: Math.ceil((h.expires - h.reviewed) / 86400), fact: { text, source, inferred, purpose, category, goal, records } })
  }

  return <Page>
    <PageHeader title="导师记忆" description="保存你愿意在以后辅导中使用的内容。过期或存在修改冲突时，需复核后才能引用。" actions={<div className="flex gap-2"><a className="ui-btn" href="#practice/tutor">返回导师</a><button className="ui-btn" onClick={() => setRefresh(v => v + 1)}>刷新记忆</button></div>} />
    {error && <Notice tone="error">{error}</Notice>}
    {notice && <Notice>{notice}</Notice>}
    {data && <AccessForm key={data.access.revision} busy={busy} value={data.access} save={access => send('access', { access }, '本机权限已更新，旧的记忆引用已失效。')} />}
    {data && !data.access.enabled && edit && <Notice>候选内容尚未保存。开启本机记忆后仍需单独核对，离开页面将丢弃本次草案。</Notice>}
    {data?.access.enabled && <>
      {edit ? <Card title={edit.version ? '复核并更正' : '新建记忆'} description="请单独填写自己的陈述与来源说明。导师可收到选中正文、事实或推断标记和获准统计的建议。请勿在正文中复制原始材料。">
        <fieldset disabled={busy} className="space-y-3 text-sm">
          <Field label="记忆正文"><textarea className="ui-textarea w-full" rows={3} value={edit.fact.text} maxLength={1000} onChange={e => change({ text: e.target.value })} /></Field>
          <Field label="来源与依据"><textarea className="ui-textarea w-full" rows={2} value={edit.fact.source} maxLength={500} onChange={e => change({ source: e.target.value })} /></Field>
          <SourceEditor key={edit.id + edit.version + data.access.revision} rev={rev} previous={data.items.find(item => item.id === edit.id)?.allowed ?? []} refs={edit.fact.records ?? []} allow={edit.allow ?? []}
            change={(records, allow) => setEdit({ ...edit, allow, fact: { ...edit.fact, records } })} />
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="分类"><select className="ui-select w-full" value={edit.fact.category} onChange={e => change({ category: e.target.value as Fact['category'] })}>{Object.entries(categories).map(([k,v]) => <option key={k} value={k}>{v}</option>)}</select></Field>
            <Field label="允许用途"><select className="ui-select w-full" value={edit.fact.purpose} onChange={e => change({ purpose: e.target.value as Fact['purpose'] })}>{Object.entries(scopes).map(([k,v]) => <option key={k} value={k}>{v}</option>)}</select></Field>
            <Field label="适用目标"><select className="ui-select w-full" value={edit.fact.goal || ''} onChange={e => change({ goal: e.target.value })}>
              <option value="">不限目标</option>
              {edit.fact.goal && !goals.some(g => g.id === edit.fact.goal) && <option value={edit.fact.goal}>原目标暂不可用</option>}
              {goals.map(g => <option key={g.id} value={g.id}>{g.goal.title}</option>)}
            </select></Field>
            <Field label="有效天数 · 1 至 365"><input type="number" className="ui-input w-full" min={1} max={365} value={edit.days || ''} onChange={e => setEdit({ ...edit, days: Number(e.target.value) })} /></Field>
          </div>
          <label className="flex gap-2"><input type="checkbox" checked={edit.fact.inferred} onChange={e => change({ inferred: e.target.checked })} />属于推断，引用时标注不确定性</label>
          {edit.version && <Notice>复核后以此版本替换当前展示的全部分支，有效期从本次确认起重新计算。</Notice>}
          <div className="flex gap-2"><button className="ui-btn ui-btn-primary" disabled={!edit.fact.text.trim() || !edit.fact.source.trim() || Array.from(edit.fact.text).length > 1000 || !Number.isInteger(edit.days) || edit.days < 1 || edit.days > 365} onClick={() => send('review', edit, '记忆已保存。每次使用仍需重新授权。')}>确认保存记忆</button>
            <button className="ui-btn" onClick={() => setEdit(undefined)}>取消编辑</button></div>
        </fieldset>
      </Card> : <button className="ui-btn ui-btn-primary" disabled={busy} onClick={() => { setRemove(undefined); setEdit(create()) }}>新建记忆</button>}
      <Card title={'已保存 · ' + data.items.length + ' 条'} description="禁止再次记忆会清除相同内容，忽略空白和大小写，不识别同义改写。原始学习记录不受影响。">
        <div className="divide-y divide-hairline text-sm">
          {data.items.map(item => <section key={item.id} className="space-y-3 py-3">
            {item.heads.length > 1 && <Notice tone="warn">多端修改冲突，请核对全部分支后选择一版修订。</Notice>}
            {item.heads.map(h => <div className="space-y-2 break-words" key={h.revision}>
              <p className="text-xs text-muted">{categories[h.category]} · {h.inferred ? '推断 · 尚不确定' : '本人确认'} · {scopes[h.purpose]} · {h.goal ? goals.find(g => g.id === h.goal)?.goal.title || '目标暂不可用' : '不限目标'}</p>
              <p className="whitespace-pre-wrap font-medium">{h.text}</p>
              <p className="whitespace-pre-wrap">来源 · {h.source}</p>
              <p className="text-xs text-muted">复核于 {new Date(h.reviewed * 1000).toLocaleDateString()} · {h.expires * 1000 <= Date.now() ? '已过期' : '有效至 ' + new Date(h.expires * 1000).toLocaleString()}</p>
              {!!h.records?.length && item.heads.length === 1 && <MemorySources key={data.access.revision + h.revision} rev={rev} busy={busy || !!edit}
                refs={h.records} allowed={item.allowed ?? []} valid={item.valid ?? []} insight={item.insight} expired={h.expires * 1000 <= Date.now()}
                act={(action, stamp) => send(action, { id: item.id, version: item.version, stamp }, action === 'grant' ? '本机依据许可已更新。' : '已撤回这条依据的本机许可，旧预览已失效。')} />}
              {!!h.records?.length && item.heads.length > 1 && <p>这一版关联了 {h.records.length} 条记录。请先合并分支，再确认可用依据。</p>}
              <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => revise(item, h)}>复核并更正</button>
            </div>)}
            <details><summary className="cursor-pointer">本机使用记录 · 最近 {item.uses.length} 次</summary>
              {item.uses.map((u,i) => <p className="py-1 text-xs" key={i}>{new Date(u.at * 1000).toLocaleString()} · {u.model} · {scopes[u.purpose]} · {u.version === (item.selection || item.version) ? '当前版本' : '历史版本'} · {u.state === 'done' ? '已收到回复' : '可能已发送，请核对调用记录'}</p>)}
            </details>
            {remove?.id === item.id ? <div className="space-y-2">
              <Notice tone="warn">删除后无法恢复。选择禁止时还会永久保留内容摘要，阻止相同陈述再次入库。</Notice>
              <div className="flex flex-wrap gap-2">{(['delete', 'ban'] as const).map(action => <button className="ui-btn ui-btn-sm" disabled={busy} key={action} onClick={() => send(action, { id: remove.id, version: remove.version }, '记忆已清除，原始学习记录保留。')}>{action === 'ban' ? '删除并禁止再次记忆' : '确认删除记忆'}</button>)}
                <button className="ui-btn ui-btn-sm" onClick={() => setRemove(undefined)}>取消</button></div>
            </div> : <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setRemove(item)}>删除或禁止</button>}
          </section>)}
        </div>
      </Card>
    </>}
  </Page>
}
