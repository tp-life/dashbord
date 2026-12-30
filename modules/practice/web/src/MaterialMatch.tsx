/** 资料查重只展示工作台已授权的书目。用户逐对核对，不根据标题自动替换定位、进度或关联。 */
import { ScopedTutor } from './ScopedTutor'
import { useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { errText } from './shared'
import { formats, keyOf, locationOf, progress, targetTitle, type Item, type Shelf } from './materials'

type Pair = { keep: Item; other: Item; manual?: boolean }
type Props = { scope: string; shelf: Shelf; close: () => void; reload: () => void }

/** CompareSource 接收书目快照和侧栏标题，返回版本、个人进度、定位及引用概览。链接作为普通文本展示，不发起网络请求。 */
function CompareSource({ item, label }: { item: Item; label: string }) {
  const v = item.value
  return <div className="min-w-0 space-y-1 rounded-lg bg-canvas p-3 text-xs">
    <p className="text-muted">{label} · {formats[v.source.format]} · {item.material.slice(0,8)}</p>
    <strong className="block text-sm">{v.title}</strong>
    <p>{[v.subject, ...v.tags.map(t => '#' + t)].filter(Boolean).join(' · ') || '未设置学科和标签'}</p>
    <p>{locationOf(v.source) || '没有版本或定位说明'}</p>
    {v.source.url && <p className="break-all">{v.source.url}</p>}
    <p>{progress[v.progress.state]}　{v.progress.resume}</p>
    {v.outline && <p>课程目录 · {v.outline.chapters.length} 章</p>}
    <p>{v.links.length} 处目标关联 · {item.citations?.length || 0} 张引用卡片</p>
  </div>
}

/** MaterialMatch 接收当前工作区范围、目录、关闭与重载回调，返回跨来源对照和撤销面板。失败保留已选的两个版本，禁止静默切换新内容。 */
export function MaterialMatch({ scope, shelf, close, reload }: Props) {
  const [left, first] = useState('')
  const [right, second] = useState('')
  const [checked, confirm] = useState(false)
  const [pair, setPair] = useState<Pair>()
  const [mode, setMode] = useState<'review' | 'history'>('review')
  const [undo, setUndo] = useState('')
  const [tags, setTags] = useState(false)
  const [subject, setSubject] = useState(false)
  const [links, setLinks] = useState(false)
  const [remove, setRemove] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [limit, setLimit] = useState(20)
  const lock = useRef(false)
  const books = new Map(shelf.items.map(s => [s.material,s]))
  const targets = new Map(shelf.targets.map(t => [keyOf(t), t]))
  const history = shelf.comparisons ?? []
  // 按无方向的资料对过滤，不从整组剔除任一成员，否则会吞掉第三份资料与它们的独立线索。
  const hidden = new Set(history.flatMap(h => h.hidden_pair ? [h.hidden_pair.join('/')] : []))
  const groups = (shelf.candidates ?? []).filter(g => g.members.length !== 2 || !hidden.has([...g.members].sort().join('/')))
  const a = pair?.keep.value, b = pair?.other.value
  const stale = pair && [pair.keep,pair.other].some(s => books.get(s.material)?.heads.join() !== s.heads.join())
  const missingTags = b?.tags.filter(t => !a?.tags.includes(t)) ?? []
  const missingLinks = b?.links.filter(l => !a?.links.some(i => keyOf(i) === keyOf(l))) ?? []
  const invalid = missingLinks.some(l => !targets.has(keyOf(l)))
  const protectedSource = !!pair?.other.citations?.length || b?.progress.state !== 'new' || !!b.progress.resume || !!b.progress.point || !!b.outline
  const incompatible = !!(b?.subject && a?.subject && b.subject !== a.subject)
  const editionsDiffer = !!(a?.source.edition && b?.source.edition && a.source.edition !== b.source.edition)
  const possibleTranslation = pair && a?.title !== b?.title && shelf.candidates?.some(g =>
    g.alias && g.members.includes(pair.keep.material) && g.members.includes(pair.other.material))
  const missing = !!((missingTags.length && !tags) || (missingLinks.length && !links) || (b?.subject && !a?.subject && !subject))
  const pending = history.find(h => h.id === undo && !h.undone && !h.reason)

  /** choose 接收可选的一对资料快照，重置所有字段授权，无返回值。交换主次或变更其中一份都须再次勾选。 */
  function choose(next?: Pair) {
    confirm(false); setPair(next); setTags(false); setLinks(false); setSubject(false); setRemove(false)
    setError(''); setMessage(''); setUndo('')
  }
  /** submit 接收是否拒绝候选的布尔值 reject，异步确认核对或撤销，返回空。同步锁避免连点，失败刷新目录，版本已变化时只允许重新选择。 */
  async function submit(reject = false) {
    if (lock.current || (!pending && (!pair || stale))) return
    lock.current = true; setBusy(true); setError(''); setMessage('')
    try {
      const body = pending ? { undo: pending.id } : pair && { keep: pair.keep.material, heads: pair.keep.heads, manual: !!pair.manual && checked,
        choice: { source: pair.other.material, heads: pair.other.heads, ...(reject ? { reject: true } : { tags, links, subject, remove }) } }
      const result = await api<{ saved: number }>('/api/practice/materials/match', {
        method: 'POST', headers: { 'X-Practice-Scope': scope }, body: JSON.stringify({ ...body, confirm: true }),
      })
      choose()
      setMessage(!result.saved ? '该操作已完成，未重复写入。' : reject ? '已拒绝这对候选，两份资料均保留。' : pending ? '已撤销资料整理' : '已保存整理结果，可在整理记录中撤销。')
      setMode('history')
    } catch (e) { setError(errText(e, '资料核对失败，请重新核对版本')) }
    finally { lock.current = false; setBusy(false); reload() }
  }
  return <Dialog open wide mobileFullscreen title="核对相似资料" description="只比较已登记的标题、学科标签、书名别名、链接、标记和仓库定位。相同线索可能对应不同版本或不同内容。"
    onClose={() => { if (!busy) close() }} footer={<>
      <button className="ui-btn" disabled={busy} onClick={close}>关闭</button>
      {pair && !pair.manual && <button className="ui-btn" disabled={busy || stale || tags || links || subject || remove}
        onClick={() => submit(true)}>拒绝这对候选</button>}
      {pair && <button className="ui-btn ui-btn-primary" disabled={busy || stale || (!!pair.manual && !checked) || !(tags || links || subject || remove) || (links && invalid) || (remove && missing)} onClick={() => submit()}>确认整理</button>}
      {pending && <button className="ui-btn ui-btn-primary" disabled={busy} onClick={() => submit()}>确认撤销整理</button>}
    </>}>
    <fieldset className="min-w-0 space-y-3 break-words text-sm" disabled={busy}>
      <div className="flex flex-wrap gap-2">
        <button className={'ui-btn ' + (mode === 'review' ? 'ui-btn-primary' : '')} onClick={() => { choose(); setMode('review') }}>相似线索 · {groups.length}</button>
        <button className={'ui-btn ' + (mode === 'history' ? 'ui-btn-primary' : '')} onClick={() => { choose(); setMode('history') }}>整理记录</button>
      </div>
      {error && <Notice tone="error">{error}</Notice>}
      {message && <p role="status">{message}</p>}
      {shelf.match_missing && <Notice tone="warn">部分整理记录尚未同步完整，请先同步后再核对。</Notice>}
      {mode === 'history' ? <>
        {!history.length && <p>还没有整理记录</p>}
        {history.map(h => <section key={h.id} className="space-y-2 rounded-lg bg-canvas p-3">
          <p><strong>{h.keep}</strong> · {h.rejected ? '已拒绝候选' : h.removed ? '已移除重复项' : '保留两份'} · {h.source || '等待同步'} · {h.id.slice(0,8)}</p>
          {h.undone ? <p>已撤销</p> : h.reason ? <p className="text-xs text-muted">{h.reason}</p> : pending?.id === h.id ?
            <p>{h.rejected ? '撤销后允许再次提示这对资料。' : '将恢复整理前的书目和关联。'}{h.removed && '另一份资料将恢复到目录。'}<button className="underline" onClick={() => setUndo('')}>取消撤销</button></p> :
            <button className="ui-btn ui-btn-sm" onClick={() => setUndo(h.id)}>撤销整理</button>}
        </section>)}
      </> : pair && a && b ? <>
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-sm" onClick={() => choose()}>返回线索</button>
          <button className="ui-btn ui-btn-sm" onClick={() => choose({ keep:pair.other, other:pair.keep, manual:pair.manual })}>交换主次</button>
        </div>
        {!stale && <ScopedTutor key={JSON.stringify([pair.keep.material, pair.other.material, pair.keep.heads, pair.other.heads])}
          scope={scope} input={{ purpose: 'material_compare', compare: [pair.keep, pair.other].map(({ material, heads }) => ({ material, heads })) }} />}
        {pair.manual && <label><input type="checkbox" checked={checked} onChange={e => confirm(e.target.checked)} /> 我已独立核对这两份资料的出处和版次，确认可以整理。</label>}
        {stale && <Notice tone="warn">资料已变化，请返回线索重新核对。</Notice>}
        <div className="grid min-w-0 gap-2 sm:grid-cols-2">
          <CompareSource item={pair.keep} label="主资料"/><CompareSource item={pair.other} label="另一份资料"/>
        </div>
        <p className="text-xs text-muted">只向主资料补齐勾选字段。各自的标题、来源、版本和个人进度保持不变。</p>
        {!a.subject && b.subject && <label className="flex gap-2"><input type="checkbox" checked={subject} onChange={e => { setSubject(e.target.checked); setRemove(false) }}/>补齐学科　{b.subject}</label>}
        {!!missingTags.length && <label className="flex gap-2"><input type="checkbox" checked={tags} onChange={e => { setTags(e.target.checked); setRemove(false) }}/>补齐标签　{missingTags.join('、')}</label>}
        {!!missingLinks.length && <label className="flex gap-2"><input type="checkbox" disabled={invalid} checked={links} onChange={e => { setLinks(e.target.checked); setRemove(false) }}/>
          复制目标关联　{missingLinks.map(l => targetTitle(l,targets.get(keyOf(l)))).join('、')}</label>}
        {!pair.manual && <p className="text-xs text-muted">拒绝后不再提示这对当前版本。两份资料均保留，可在整理记录中撤销。</p>}
        {editionsDiffer || possibleTranslation ? <p>版次不同或可能是译本，请保留两份资料。</p> : protectedSource || incompatible ? <p>另一份资料已有进度、卡片引用或不同学科，须保留两份。</p> :
          <label className="flex gap-2"><input type="checkbox" disabled={missing} checked={remove} onChange={e => setRemove(e.target.checked)}/>将另一份移至「已移除」{missing && '（需先保留全部学科、标签和目标关联）'}</label>}
        {remove && <Notice tone="warn">另一份的定位和历史留在已移除目录。依赖该资料的原有入口可能暂时不可用。请确认不是不同版本或位置。</Notice>}
      </> : <>
        <details className="space-y-2"><summary>手动选择任意两份书目，按需请导师比对语义</summary>
          {[left, right].map((value, i) => <select key={i} aria-label={i ? '另一份资料' : '保留资料'} value={value} className="ui-select w-full" onChange={e => (i ? second : first)(e.target.value)}>
            <option value="">{i ? '选择另一份资料' : '选择保留的资料'}</option>
            {shelf.items.filter(s => s.status === 'active').map(item => <option key={item.material} value={item.material}>{item.value.title} · {item.value.source.edition} · {item.material.slice(0, 8)}</option>)}
          </select>)}
          <button className="ui-btn" disabled={left === right || !books.has(left) || !books.has(right)} onClick={() => choose({ keep: books.get(left)!, other: books.get(right)!, manual: true })}>核对这两份资料</button>
        </details>
        {!groups.length && <p>当前可用书目中没有相同线索。</p>}
        {groups.slice(0,limit).map(group => <MatchGroup key={group.reason + group.members.join()} items={group.members.map(id => books.get(id)!)} reason={group.reason} hidden={hidden} choose={choose}/>)}
        {groups.length > limit && <button className="ui-btn" onClick={() => setLimit(n => n + 20)}>更多线索</button>}
      </>}
    </fieldset>
  </Dialog>
}

/** MatchGroup 接收同组资料、线索说明、已拒绝配对集合 hidden 及选择回调，返回两份资料的选择器。组内成员变化时外层重新挂载，防止下标串用。 */
function MatchGroup({ items, reason, hidden, choose }: { hidden: Set<string>; items: Item[]; reason: string; choose: (pair: Pair) => void }) {
  const [first, setFirst] = useState(0)
  const [second, setSecond] = useState(1)
  const declined = hidden.has([items[first].material, items[second].material].sort().join('/'))
  return <section className="space-y-2 rounded-lg bg-canvas p-3">
    <strong>{reason} · {items.length} 份</strong>
    <div className="grid gap-2 sm:grid-cols-2">
      {[first, second].map((index,i) => <select className="ui-select min-w-0 w-full" key={i} aria-label={i ? '另一份资料' : '主资料'} value={index}
        onChange={e => (i ? setSecond : setFirst)(Number(e.target.value))}>
        {items.map((b,n) => <option key={b.material} value={n}>{b.value.title} · {formats[b.value.source.format]} · {b.value.source.edition} · {b.material.slice(0,8)}</option>)}
      </select>)}
    </div>
    <button className="ui-btn ui-btn-sm" disabled={declined || first === second} onClick={() => choose({ keep:items[first],other:items[second] })}>{declined ? '已拒绝这对候选，请换一份' : '对照这两份'}</button>
  </section>
}
