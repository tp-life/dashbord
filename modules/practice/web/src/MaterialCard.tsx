// 从资料位置直接创建手写问答卡。此入口的草稿只存在当前弹窗，提交前不复制原文、不写卡库、不安排复习。
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Field, Notice } from './runtime'
import { practiceApi, type PracticeDeck } from './api'
import { locationOf, type Item } from './materials'
import { errText, newID } from './shared'

import { intervalText, type MediaClip } from './mediaTimeline'

export type CardFields = { front: string; back: string; deck: string; tags: string }

/** cardFields 接收表单值 value，返回供创建接口核对的字段。只清理首尾空白与空标签，重复和长度限制交给领域校验。 */
export function cardFields(value: CardFields) {
  return { deck: value.deck, front: value.front.trim(), back: value.back.trim(),
    tags: value.tags.split(/[,，]/).map(t => t.trim()).filter(Boolean) }
}

type FieldsProps = { value: CardFields; decks: PracticeDeck[]; busy: boolean; change: (patch: Partial<CardFields>) => void }

/** MaterialCardFields 接收当前问答、牌组列表、编辑锁和字段更新回调，返回在线与专注共用表单。未核对牌组时只读该选项，仍可编写问答。 */
export function MaterialCardFields({ value, busy, decks, change }: FieldsProps) {
  const { front, back, deck, tags } = value
  return (
    <fieldset disabled={busy} className="min-w-0 space-y-3">
      <Field label="问题"><textarea className="ui-input h-auto w-full" rows={3} aria-label="资料卡问题" value={front} onChange={e => change({ front: e.target.value })} /></Field>
      <Field label="答案"><textarea className="ui-input h-auto w-full" rows={5} aria-label="资料卡答案" value={back} onChange={e => change({ back: e.target.value })} /></Field>
      <Field label="牌组"><select disabled={!decks.length} className="ui-select w-full" aria-label="资料卡牌组" value={deck} onChange={e => change({ deck: e.target.value })}>
        {!decks.some(d => d.id === deck) && <option value={deck}>{decks.length ? '请重新选择牌组' : '联网后选择牌组'}</option>}
        {decks.map(d => <option key={d.id} value={d.id}>{d.name}{d.suspended && '（已暂停）'}</option>)}
      </select></Field>
      <Field label="标签"><input className="ui-input w-full" aria-label="资料卡标签" placeholder="可选，多个标签用逗号分隔" value={tags} onChange={e => change({ tags: e.target.value })} /></Field>
    </fieldset>
  )
}

/** MaterialCard 接收打开时的资料、当前投影、可选题目、文本章节或本机媒体片段、工作区与关闭回调与刷新回调，返回手写制卡弹窗。失败保留输入，换版需要重新核对。 */
export function MaterialCard({ initial, live, close, reload, seed, scope }: { scope?: string; seed?: {question: string; section?: string; clip?: MediaClip}; initial: Item; live?: Item; close: () => void; reload: () => void }) {
  const [item, setItem] = useState(initial)
  const [value, edit] = useState({ front: seed?.question ?? '', back: '', tags: '', deck: 'default' })
  const { deck } = value
  const [decks, setDecks] = useState<PracticeDeck[]>([])
  const [retry, setRetry] = useState(0)
  const [deckError, setDeckError] = useState('')
  const [error, setError] = useState('')
  const [card, setCard] = useState('')
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  const pending = useRef({ id: '', body: '' })
  const stale = live?.status !== 'active' || live.heads.join() !== item.heads.join()
  // 牌组由学习模块管理。读取失败时禁止猜测可写牌组，保留已填文字并允许只重读列表。
  useEffect(() => {
    let closed = false
    practiceApi.listDecks().then(data => {
      if (!closed) { setDecks(data.items ?? []); setDeckError('') }
    }).catch(e => {
      if (!closed) { setDecks([]); setDeckError(errText(e, '无法读取牌组')) }
    })
    return () => { closed = true }
  }, [retry])
  const chapter = item.value.outline?.chapters.find(c => c.id === seed?.clip?.chapter)
  const data = { clip: seed?.clip, section: seed?.section, material: item.material, parents: item.heads, ...cardFields(value) }
  const body = JSON.stringify(data)
  // 丢失成功回执时原请求仍可查询结果。更改输入后不允许把过期的资料快照作为新的制卡依据。
  const canRetry = !!error && pending.current.body === body
  const enabled = (!seed?.clip || !!scope) && !busy && (!stale || canRetry) && !!data.front && !!data.back && decks.some(d => d.id === deck)

  /** submit 无参数，异步提交当前问答与资料版本。相同内容保留请求号，网络失败可以重试，服务端拒绝过期引用时允许重新选择。 */
  async function submit() {
    if (!enabled || lock.current) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      if (pending.current.body !== body) pending.current = { body, id: newID() }
      const saved = await api<{ id: string }>('/api/practice/materials/card', { method: 'POST', headers: seed?.clip ? { 'X-Practice-Scope': scope || '' } : undefined, body: JSON.stringify({ ...data, id: pending.current.id }) })
      setCard(saved.id)
    } catch (e) {
      setError(errText(e, '制卡失败，请重试'))
      setRetry(v => v + 1)
    } finally { reload(); lock.current = false; setBusy(false) }
  }

  return <Dialog mobileFullscreen wide open title="从资料制作问答卡" onClose={() => { if (!busy) close() }}>
    {card ? <div className="space-y-4 text-sm">
      <p>已保存问答卡和引用位置。复习时翻面后可查看出处。</p>
      <div className="flex gap-2"><a className="ui-btn ui-btn-primary" href={'#practice/cards:' + card}>查看新卡</a>
        <button className="ui-btn" onClick={close}>返回资料</button></div>
    </div> : <div className="min-w-0 space-y-3 break-words text-sm">
      <p className="font-medium">{item.value.title}</p>
      <p className="break-all text-muted">{locationOf(item.value.source)} {item.value.source.url}</p>
      {seed?.clip && <p>引用片段 · {chapter && chapter.title + ' · '}{intervalText(seed.clip)}{seed.clip.cue && ' · 字幕第 ' + seed.clip.cue + ' 段'}。仅保存章节编号、时间和版本等定位信息，问题和答案由自己填写。</p>}
      {seed?.section && <p>{seed.section} · 确认后章节和行号随卡片出处保存。仅预填问题，答案请自行填写。</p>}
      {stale && <Notice tone="warn">资料已变化，当前问答仍保留。
        {live?.status === 'active' && (!seed || JSON.stringify(live.value.source) === JSON.stringify(initial.value.source)) && <div className="space-y-2 break-all">
          <p>当前位置 · {live.value.title} · {locationOf(live.value.source)} {live.value.source.url}</p>
          <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => { setItem(live); setError('') }}>已核对，使用最新资料</button>
        </div>}
      </Notice>}
      <MaterialCardFields value={value} busy={busy} decks={decks} change={patch => edit({ ...value, ...patch })} />
      {deckError && <Notice tone="error">{deckError} <button className="underline" onClick={() => setRetry(v => v + 1)}>重新读取牌组</button></Notice>}
      {error && <Notice tone="error">{error}</Notice>}
      <p className="text-xs text-muted">请用自己的话填写。确认后加入所选牌组，保留当前引用位置。</p>
      <div className="flex flex-wrap justify-end gap-2">
        <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
        <button className="ui-btn ui-btn-primary" disabled={!enabled} onClick={submit}>{canRetry ? '重试原提交' : '保存卡片与出处'}</button>
      </div>
    </div>}
  </Dialog>
}
