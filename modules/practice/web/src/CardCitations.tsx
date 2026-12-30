// 学习卡片与资料库之间的引用。弹窗打开才读取资料，列表不逐卡请求。引用从独立修订回放，普通编辑和资料回滚均不重写卡片出处。
import { CodePosition } from './CodePosition'
import { MediaStudy } from './MediaStudy'
import { intervalText } from './mediaTimeline'
import { OpenMark } from './ReadingMark'
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText, newID } from './shared'
import { externalLink, formats, locationOf, type Item, type Material, type Shelf } from './materials'

/** Position 接收一份资料快照和可跳转标志，返回用户登记的定位。地址解析失败或尚未确认时只展示文字，不向原站发起请求。 */
function Position({ value, link, scope, rev = 0 }: { value: Material; link?: boolean; scope?: string; rev?: number }) {
  const href = link && externalLink(value.source)
  return <div className="min-w-0 space-y-1 break-words">
    <p>{value.title} · {formats[value.source.format]}</p>
    <p className="text-muted">{locationOf(value.source) || '未填写详细定位'}</p>
    {value.source.url && <p className="break-all text-xs text-muted">{value.source.url}</p>}
    {link && value.source.repo && scope && <CodePosition key={[scope,rev].join('/')} source={value.source} scope={scope} rev={rev} />}
    {link && value.source.mark && <OpenMark source={value.source} scope={scope || ''} />}
    {href && <a href={href} target="_blank" rel="noopener noreferrer" className="inline-flex min-h-9 items-center text-primary hover:underline">打开引用位置</a>}
  </div>
}

/** useCitationSave 接收完成通知与工作区标识，返回提交函数、锁状态和失败说明。相同内容的网络重试复用操作号，版本变化后只允许重新核对。 */
export function useCitationSave(saved: () => void, scope: string) {
  const pending = useRef({ body: '', id: '' })
  const lock = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  /** submit 接收资料、普通卡号和解绑标记，返回异步提交任务。只提交已见版本，接口错误保留现场，禁止重复点击产生第二次声明。 */
  async function submit(item: Item, card: string, detach: boolean) {
    if (lock.current) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      const data = { material: item.material, value: item.value, parents: item.heads, removed: item.status === 'removed', citation: { card, detach } }
      const body = JSON.stringify(data)
      if (body !== pending.current.body) pending.current = { body, id: newID() }
      // 绑定和解绑也会提交当前资料快照。已有个人停点时按保存该停点的相同规则核对工作区。
      await api('/api/practice/materials', { method: 'POST', headers: item.value.progress.point || item.value.outline ? { 'X-Practice-Scope': scope } : undefined, body: JSON.stringify({ ...data, id: pending.current.id }) })
      saved()
    } catch (e) {
      setError(errText(e, '卡片引用保存失败，请重试'))
    } finally { lock.current = false; setBusy(false) }
  }
  return { submit, busy, error, clear: () => setError('') }
}

/** CardCitations 接收普通卡号、刷新次数及可选只读标记，返回按需加载的出处弹窗。读失败时清除旧链接，未揭晓的复习卡不挂载此组件。 */
export function CardCitations({ card, rev, readOnly }: { card: string; rev: number; readOnly?: boolean }) {
  const [scope, setScope] = useState('')
  const [open, setOpen] = useState(false)
  const [items, setItems] = useState<Item[]>()
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [chosen, setChosen] = useState<Item>()
  const [query, setQuery] = useState('')
  const [fresh, setFresh] = useState(-1)
  /** reload 无参数，丢弃已提交的选择并重新读取，无返回值。详情只在新请求完成后恢复可操作状态，读取错误由下方统一展示。 */
  function reload() { setItems(undefined); setChosen(undefined); setRetry(v => v + 1) }
  const action = useCitationSave(reload, scope)
  // 父页面接收实时通知时立即隐藏旧链接，异步结果只能写回本次打开的弹窗。
  useEffect(() => {
    if (!open) return
    let stale = false
    api<Shelf & { access?: { scope: string } }>('/api/practice/materials?protect=1').then(data => {
      if (stale) return
      setScope(data.access?.scope || ''); setItems(data.items); setFresh(rev); setError('')
    }).catch(e => {
      if (stale) return
      setItems(undefined); setChosen(undefined); setError(errText(e, '暂时无法核对出处'))
    })
    return () => { stale = true }
  }, [open, rev, retry])
  const visible = fresh === rev ? items : undefined
  const refs = visible?.filter(item => item.citations?.some(c => c.card === card)) ?? []
  const available = visible?.filter(item => item.status === 'active' && !refs.includes(item) &&
    [item.value.title, item.value.subject, locationOf(item.value.source), ...item.value.tags].join(' ').toLowerCase().includes(query.trim().toLowerCase())) ?? []
  const pick = available.find(i => i.material === chosen?.material && i.heads.join() === chosen.heads.join())
  /** close 无参数，关闭时丢弃查询、候选和旧版本。提交进行中不能提前关闭，无返回值及外部错误。 */
  function close() {
    if (action.busy) return
    setOpen(false); setQuery(''); setItems(undefined); setChosen(undefined); setError(''); action.clear()
  }
  return <>
    <button type="button" className="ui-btn ui-btn-sm" onClick={() => setOpen(true)}>{readOnly ? '查看资料出处' : '关联资料'}</button>
    {open && <Dialog mobileFullscreen wide open title="卡片的资料出处" onClose={close}>
      <div className="min-w-0 space-y-3 break-words text-sm">
        <p className="text-muted">仅核对资料库中登记的位置。外部原件的可用性与版本需自行确认。</p>
        {(error || action.error) && <Notice tone="error">{error || action.error} <button className="underline" onClick={() => { action.clear(); reload() }}>重新核对</button></Notice>}
        {!visible && !error && <p>正在核对出处…</p>}
        {visible && <>
          <h3 className="font-medium">已引用 · {refs.length}</h3>
          {!refs.length && <p className="text-muted">尚未关联资料库中的资料。</p>}
          {refs.map(item => {
            const ref = item.citations!.find(c => c.card === card)!
            const anchors = item.history.filter(r => ref.heads.includes(r.id))
            const active = item.status === 'active'
            // 完整来源字段逐项核对。标签、书名和个人回读停点变化不构成换版，任何定位变化都暂停跳转。
            const old = anchors[0].value.source
            const changed = ref.conflict || old.repo !== item.value.source.repo || old.mark !== item.value.source.mark || old.stamp !== item.value.source.stamp || (Object.keys(old) as (keyof typeof old)[]).some(k => old[k] !== item.value.source[k])
            return <section key={item.material} className="space-y-2 rounded-lg border border-hairline p-3">
              {!active ? <p>{item.status === 'removed' ? '资料已移除' : '资料待核对'} · {item.material.slice(0, 8)}</p> : <>
                {changed && <Notice tone="warn">{ref.conflict ? '多端引用选择不一致，请核对。' : '资料定位已变化，请核对后再跳转。'}</Notice>}
                {(ref.conflict ? anchors : anchors.slice(0, 1)).map(r => <div key={r.id}>
                  {r.citation?.detach ? <p>另一设备已请求解绑</p> : <><p className="text-xs text-muted">引用时的位置{r.citation?.section && ' · ' + r.citation.section}</p><Position value={r.value} rev={rev} link={!changed && !r.citation?.clip} scope={scope} />
                    {r.citation?.clip && <div className="mt-2 space-y-1">
                      {r.citation.clip.chapter && <p>引用时章节 · {r.value.outline?.chapters.find(c => c.id === r.citation?.clip?.chapter)?.title}
                        {!item.value.outline?.chapters.some(c => c.id === r.citation?.clip?.chapter &&
                          c.start_ms <= r.citation.clip!.start_ms && c.end_ms >= r.citation.clip!.end_ms) && ' · 目录已变化，按原时间回放'}</p>}
                      <p>片段 · {intervalText(r.citation.clip)}{r.citation.clip.cue && ' · 字幕第 ' + r.citation.clip.cue + ' 段'}</p>
                      {!changed && <MediaStudy item={item} scope={scope} fixed={r.citation.clip} />}
                    </div>}
                  </>}
                </div>)}
                {changed && <><p className="text-xs text-muted">资料库当前位置</p><Position value={item.value} />
                  {!readOnly && <button className="ui-btn ui-btn-sm" disabled={action.busy} onClick={() => action.submit(item, card, false)}>{anchors.some(r => r.citation?.clip) ? '已核对，解除片段定位并改用当前资料' : '已核对，改用当前位置'}</button>}</>}
              </>}
              {!readOnly && (active || item.status === 'removed') && <button className="ui-btn ui-btn-sm" disabled={action.busy} onClick={() => action.submit(item, card, true)}>解除此引用</button>}
            </section>
          })}
          {!readOnly && <div className="space-y-2 border-t border-hairline pt-3">
            <input className="ui-input w-full" aria-label="查找卡片出处" placeholder="搜索资料、标签或定位" value={query} onChange={e => { setQuery(e.target.value); setChosen(undefined) }} />
            <select className="ui-select w-full" aria-label="选择卡片出处" value={pick?.material ?? ''} onChange={e => setChosen(available.find(i => i.material === e.target.value))}>
              <option value="">选择未引用的资料</option>
              {available.map(i => <option key={i.material} value={i.material}>{i.value.title} · {locationOf(i.value.source)} · {i.material.slice(0, 8)}</option>)}
            </select>
            {chosen && !pick && <Notice tone="warn">所选版本已变化，请重新选择。</Notice>}
            {pick && <><Position value={pick.value} /><button className="ui-btn ui-btn-primary" disabled={action.busy} onClick={() => action.submit(pick, card, false)}>引用此位置</button></>}
            <a href="#practice/materials" className="block text-primary">管理资料库</a>
          </div>}
        </>}
        <button className="ui-btn" disabled={action.busy} onClick={close}>关闭出处</button>
      </div>
    </Dialog>}
  </>
}
