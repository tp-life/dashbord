// 独立资料目录与目标页共用同一投影。筛选、检索和待确认表单仅在本页面保留，离线可用性不根据资料类型或链接猜测。
import { useCallback, useEffect, useState } from 'react'
import { ExternalLink, Plus } from 'lucide-react'
import { api, Card, Dialog, Notice, useFeatures } from './runtime'
import type { Goal, Attachment } from './GoalsView'
import { errText, newID } from './shared'
import { useCitationSave } from './CardCitations'
import { ChapterTasks } from './ChapterTasks'
import { ChapterIntake } from './ChapterIntake'
import type { ReviewContext } from './chapters'
import type { ReviewAccess } from './api'
import { localKey } from './localCopy'
import { alignOffline } from './offlineAccess'
import { lockEvent, type StudyIdentity } from './studyWorkspace'
import { useReading } from './useReading'
import { sameEdition } from './readingCopy'
import { ReadingPanel } from './ReadingLibrary'
import { PrepareText, TextReader } from './ReadingText'
import { ReadingCards } from './ReadingCards'
import { MediaStudy } from './MediaStudy'
import { clockText } from './mediaTimeline'
import { MaterialCard } from './MaterialCard'
import { MaterialExchange, type BatchScope } from './MaterialExchange'
import { MaterialMatch } from './MaterialMatch'
import { CodePosition } from './CodePosition'
import { OpenMark, MarkBatch } from './ReadingMark'
import { MaterialEditor } from './MaterialEditor'
import { externalLink, group, formats, keyOf, locationOf, progress, targetTitle, type Item, type Seed, type Shelf } from './materials'

type Props = { concepts?: ReviewContext['concepts']; draft?: (goal: Goal, refs: Attachment[]) => void; rev: number; goalID?: string; seed?: Seed; clearSeed?: () => void; openGoal?: (id: string) => void }
const statuses = { active: '已保存', removed: '已移除', conflict: '分支待核对', incomplete: '等待同步' }

/** MaterialShelf 接收刷新号、可选的目标范围、草案交付、路线预填及导航回调，返回可检索资料目录。断网保留本次页面输入，权限失效立即清空。 */
export function MaterialShelf({ rev, goalID, draft, concepts, seed, clearSeed, openGoal }: Props) {
  const [owner, identify] = useState<StudyIdentity>()
  const [preparing, prepare] = useState<Item>()
  const [opened, showText] = useState('')
  const [accessError, warn] = useState('')
  const [availability, filterOffline] = useState('')
  const [seedLine, setSeedLine] = useState<number>()
  const [shelf, setShelf] = useState<Shelf>()
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const { enabled } = useFeatures()
  const readingEnabled = enabled('rss') || enabled('collect')
  const [marks, setMarks] = useState(false)
  const [matching, setMatching] = useState(false)
  const [scope, setScope] = useState('')
  const [exchange, setExchange] = useState<'import' | 'export' | 'history'>()
  const [batch, setBatch] = useState<BatchScope>()
  const [selection, setSelection] = useState<Item[]>([])
  const [query, setQuery] = useState('')
  const [format, setFormat] = useState('')
  const [goal, setGoal] = useState(goalID ?? '')
  const [state, setState] = useState('')
  const [mode, setMode] = useState('live')
  const [limit, setLimit] = useState(20)
  const [intake, setIntake] = useState<Item>()
  const [jobRefresh, setJobRefresh] = useState(0)
  const [card, setCard] = useState<Item>()
  const [edit, setEdit] = useState<{ original?: Item }>()
  const [locked, setLocked] = useState(false)
  // 注销、撤权或切换工作区后立即销毁目录和编辑器。旧请求返回时由 effect 的失效检查拦截。
  const lock = useCallback(() => {
    setLocked(true); setScope(''); setMatching(false); setMarks(false); identify(undefined); prepare(undefined); showText(''); setSeedLine(undefined)
    setShelf(undefined); setEdit(undefined); setSelection([]); setBatch(undefined); setExchange(undefined); setCard(undefined); setIntake(undefined)
    setError('当前阅读身份已失效，请回到原工作区重新读取。')
  }, [])
  const library = useReading({ owner, lock, items:shelf?.items, changed: reload })
  useEffect(() => {
    window.addEventListener(lockEvent, lock)
    window.addEventListener('dashbord:logout', lock)
    return () => { window.removeEventListener(lockEvent, lock); window.removeEventListener('dashbord:logout', lock) }
  }, [lock])
  useEffect(() => {
    if (locked) return
    let stale = false
    api<Shelf & { access?: ReviewAccess }>('/api/practice/materials?protect=1').then(async ({ access, ...result }) => {
      if (stale) return
      if (access) alignOffline(access.scope)
      if ((scope && scope !== access?.scope) || (owner && access?.scope !== owner.scope)) { lock(); return }
      setScope(access?.scope ?? ''); setShelf(result); setError('')
      if (!access || !crypto.subtle) { warn('本机未启用设备保护，暂不能保存离线选段。'); return }
      if (!owner) {
        try {
          const key = await localKey(access.key)
          if (!stale) { identify({ scope:access.scope, key }); warn('') }
        } catch { if (!stale) warn('无法解锁离线阅读，书目仍可在线使用。') }
      }
    }).catch(e => {
      if (stale) return
      if (e?.status === 401 || e?.status === 403) { lock(); return }
      setError(errText(e, '暂时无法读取学习资料'))
    })
    return () => { stale = true }
  }, [rev, retry, locked, lock, owner, scope])
  useEffect(() => { setLimit(20) }, [query, format, goal, state, mode, availability])

  /** makeCard 接收当前版本与输入行号，打开独立的待确认卡片。只预填问题和定位，正文不会作为答案带出，无写入。 */
  function makeCard(item: Item, line: number) { showText(''); setSeedLine(line); setCard(item) }
  /** reload 无参数，触发一次重新核对，无返回值。请求错误交给读取逻辑展示。 */
  function reload() { setRetry(n => n + 1) }
  const citation = useCitationSave(reload, scope)
  /** close 无参数，关闭编辑器和一次性路线预填，无写入和外部错误。 */
  function close() { setEdit(undefined); clearSeed?.() }
  /** reset 无参数，恢复当前页面范围，保留目标详情的固有过滤，无返回值或错误。 */
  function reset() { filterOffline(''); setBatch(undefined); setQuery(''); setFormat(''); setGoal(goalID ?? ''); setState(''); setMode('live') }

  /** showBatch 接收已确认的批次编号和修订号，切换到本批全部状态并刷新资料，无返回值。网络错误保留筛选供重试。 */
  function showBatch(scope: BatchScope) {
    // 返回目录时一并清掉上一批勾选，避免用户误将无关书目导出或用于生成目标。
    reset(); setBatch(scope); setMode('batch'); setSelection([]); setLimit(20); setExchange(undefined); reload()
  }
  if (!shelf) return error ? <Notice tone="error">{error} <button className="underline" onClick={() => { setLocked(false); reload() }}>重试读取资料</button></Notice>
    : <div className="ui-skeleton h-24 rounded-xl" />
  const byID = new Map(library.files.map(file => [file.book.material,file]))
  const openedFile = byID.get(opened)
  const current = shelf.items.find(i => i.material === opened)
  const targets = new Map(shelf.targets.map(t => [keyOf(t), t]))
  // 批次成员按历史操作号匹配。缺少修订可能是另一端尚未同步，也可能是资料刚提交、目录请求仍在途中。
  const operations = new Set(batch?.operations)
  const members = batch ? shelf.items.filter(item => item.history.some(r => operations.has(r.id))) : shelf.items
  const pending = members.filter(item => item.status === 'conflict' || item.status === 'incomplete').length
  const terms = query.trim().toLowerCase().split(/\s+/)
  const visible = members.filter(item => {
    const copy = byID.get(item.material)?.book
    const available = !!copy?.range && !copy.suspended && sameEdition(copy, item)
    if (availability && available !== (availability === 'local')) return false
    if (mode !== 'batch' && (mode === 'removed' ? item.status !== 'removed' : item.status === 'removed')) return false
    if (mode === 'pending' && item.status === 'active') return false
    // 有争议的引用按所有当前分支匹配，不能让排序恰好居末的一个版本遮住另一端刚添加的目标。
    const choices = item.status === 'conflict' ? item.history.filter(r => item.heads.includes(r.id)).map(r => r.value) : [item.value]
    return choices.some(v => {
      if (format && v.source.format !== format || state && v.progress.state !== state) return false
      if (goal && !v.links.some(l => l.goal === goal)) return false
      const text = [v.title, v.subject, ...v.tags, v.source.url, locationOf(v.source), v.progress.resume,
        ...v.links.map(l => targetTitle(l, targets.get(keyOf(l))))].join(' ').toLowerCase()
      return terms.every(term => text.includes(term))
    })
  }).sort((a, b) => (b.history.at(-1)?.at ?? 0) - (a.history.at(-1)?.at ?? 0))
  // 选择顺序决定默认路线顺序。旧选择保留原版本，实时更新不替用户把新资料放进草案。
  const outdated = selection.some(chosen => {
    const current = shelf.items.find(item => item.material === chosen.material)
    return current?.status !== 'active' || current.heads.join() !== chosen.heads.join()
  })
  /** startGoal 无参数，交付独立目标草案。只复制可编辑的标题与定位，个人进度、卡片、原有路线和掌握度均不复制。生成标识失败时提示重试。 */
  function startGoal() {
    if (!draft || !selection.length || outdated) return
    try {
      const subjects = new Set(selection.map(item => item.value.subject).filter(Boolean))
      const nodes = selection.map(({ value }) => ({
        id: newID(), title: value.title, minutes: 15, requires: [], concept: '',
        source: [value.title, locationOf(value.source)].filter(Boolean).join(' · '),
      }))
      const refs = selection.map((item, i) => ({ material: item.material, heads: item.heads, node: nodes[i].id }))
      draft({ title: '资料研习 · ' + Array.from(nodes[0].title).slice(0, 100).join(''),
        subject: subjects.size === 1 ? [...subjects][0] : subjects.size ? '跨学科研习' : '自主学习',
        nodes, status: 'active', assessment: '', minutes: 25, accepted: [], deadline: '', template: '',
        criteria: '独立解释资料的要点，并用一个新例子验证' }, refs)
    } catch { setError('暂时无法创建步骤，请重试') }
  }
  const editing = edit || seed
  return <Card title={goalID ? '本目标的资料' : '资料库'} description={goalID ? '取消关联不会移除原件。' : '登记引用与个人续学位置。支持离线文本选段与本机音视频学习。外链需自行核对版本与访问权限。'}>
    <div className="min-w-0 space-y-3" aria-label="独立资料目录">
      {error && <Notice tone="error">{error} <button className="underline" onClick={() => { setLocked(false); reload() }}>重试读取资料</button></Notice>}
      {accessError && <p className="text-sm text-muted">{accessError}</p>}
      {owner && <ReadingPanel library={library} items={shelf.items} goal={goalID} card={makeCard} />}
      {owner && !goalID && <ReadingCards key={owner.scope} access={{ owner, lock, authorized: () => !locked, reload }} offline={false} items={shelf.items} />}
      {citation.error && <Notice tone="error">{citation.error} <button className="underline" onClick={() => { citation.clear(); reload() }}>刷新引用</button></Notice>}
      <div className="flex flex-wrap items-center gap-2">
        {!goalID && <button className="ui-btn ui-btn-primary" onClick={() => setEdit({})}><Plus className="h-4 w-4" />登记资料</button>}
        {!goalID && <>
          <button className="ui-btn" disabled={!scope || !readingEnabled} onClick={() => setMarks(true)}>批量登记标记</button>
          <button className="ui-btn" disabled={!scope} onClick={() => setMatching(true)}>资料查重</button>
          <button className="ui-btn" onClick={() => setExchange('import')}>导入资料包</button>
          <button className="ui-btn ui-btn-ghost" onClick={() => setExchange('history')}>资料导入记录</button>
        </>}
        <span className="text-sm text-muted">{visible.length} 份资料</span>
        {!goalID && <select className="ui-select ml-auto max-w-full" aria-label="资料范围" value={mode} onChange={e => setMode(e.target.value)}>
          {batch && <option value="batch">本批全部状态</option>}
          <option value="live">资料与待核对项</option><option value="pending">待核对（{pending}）</option><option value="removed">已移除</option>
        </select>}
      </div>
      {batch && <div className="flex flex-wrap items-center gap-2 rounded-lg bg-canvas p-3 text-sm">
        <strong>导入批次 {batch.id.slice(0, 8)}</strong>
        <span>已找到 {members.length} / {operations.size} 份 · 含已移除资料</span>
        {members.length < operations.size && <button className="ui-btn ui-btn-sm" onClick={reload}>刷新待同步资料</button>}
        <button className="ui-btn ui-btn-sm" onClick={reset}>查看全部资料</button>
      </div>}
      {!goalID && shelf.items.length > 0 && <div className="flex flex-wrap gap-2">
        <input className="ui-input min-w-0 flex-auto" type="search" aria-label="检索资料库" placeholder="名称、学科、来源、标签、位置" value={query} onChange={e => setQuery(e.target.value)} />
        <select className="ui-select max-w-full" aria-label="按资料类型筛选" value={format} onChange={e => setFormat(e.target.value)}>
          <option value="">全部类型</option>{Object.entries(formats).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select>
        <select className="ui-select max-w-full" aria-label="按资料目标筛选" value={goal} onChange={e => setGoal(e.target.value)}>
          <option value="">全部目标</option>{shelf.targets.filter(t => !t.node).map(t => <option value={t.goal} key={t.goal}>{t.title}</option>)}
        </select>
        <select className="ui-select max-w-full" aria-label="按个人进度筛选" value={state} onChange={e => setState(e.target.value)}>
          <option value="">全部进度</option>{Object.entries(progress).map(([id, name]) => <option value={id} key={id}>{name}</option>)}
        </select>
        <select className="ui-select max-w-full" aria-label="按离线可用性筛选" value={availability} onChange={e => filterOffline(e.target.value)}>
          <option value="">全部可用性</option><option value="local">可离线阅读</option><option value="missing">本机不可读</option>
        </select>
        <button className="ui-btn" onClick={reset}>重置资料筛选</button>
      </div>}
      {!!selection.length && <div className="space-y-2 rounded-lg bg-canvas p-3 text-sm">
        <p>已选 {selection.length} 份 · 预计 {selection.length * 15} 分钟。可导出书目，或按选择顺序生成步骤，确认目标后才会关联。</p>
        <ol className="max-h-40 list-decimal overflow-y-auto pl-5">{selection.map(item => <li className="break-words" key={item.material}>{item.value.title}</li>)}</ol>
        {outdated && <Notice tone="warn">所选资料已变化，请清空后重新选择。</Notice>}
        <div className="flex flex-wrap gap-2">
          <button className="ui-btn ui-btn-primary" disabled={outdated} onClick={startGoal}>从资料创建目标</button>
          <button className="ui-btn" disabled={outdated} onClick={() => setExchange('export')}>导出所选资料</button>
          <button className="ui-btn" onClick={() => setSelection([])}>清空资料选择</button>
        </div>
      </div>}
      {!visible.length && <p className="text-sm text-muted">{goalID ? '可在学习资料中把同一份资料关联到多个目标和步骤。' : shelf.items.length ? '没有匹配的资料。' : '可以先登记一份资料，也可以从下方的路线位置加入。'}</p>}
      <div className="grid min-w-0 gap-3 lg:grid-cols-2">
        {visible.slice(0, limit).map(item => {
          const v = item.value
          const picked = selection.some(entry => entry.material === item.material)
          const saved = byID.get(item.material)
          const readable = saved?.book.range && !saved.book.suspended && sameEdition(saved.book,item)
          const href = item.status === 'active' && externalLink(v.source)
          return <article key={item.material} className="min-w-0 space-y-2 break-words rounded-xl border border-hairline p-3 text-sm">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs text-muted">{formats[v.source.format]} · {item.status === 'active' ? progress[v.progress.state] : statuses[item.status]} {v.subject && ' · ' + v.subject}</span>
              {item.status !== 'incomplete' && <button className="ui-btn ui-btn-sm" onClick={() => setEdit({ original: item })}>
                {item.status === 'removed' ? '查看与恢复资料' : item.status === 'conflict' ? '核对资料分支' : '编辑资料'}
              </button>}
            </div>
            <h3 className="font-semibold">{v.title}</h3>
            {item.status === 'active' && <button className="ui-btn ui-btn-sm" onClick={() => setCard(item)}>从资料制卡</button>}
            {item.status === 'active' && group(v.source.format) === 'media' && <div className="flex flex-wrap items-center gap-2">
              <MediaStudy owner={owner ?? undefined} item={item} scope={scope} reload={reload} />
              {v.outline && <span className="text-xs text-muted">课程目录 · {v.outline.chapters.length} 章</span>}
              {v.progress.point && <span className="text-xs text-muted">媒体停点 · {clockText(v.progress.point.at_ms)} {v.progress.point.note}</span>}
            </div>}
            {draft && item.status === 'active' && <button className="ui-btn ui-btn-sm ml-2" onClick={() => setIntake(item)}>拆解资料</button>}
            {owner && item.status === 'active' && <div className="flex flex-wrap items-center gap-2">
              {readable && <button className="ui-btn ui-btn-sm" onClick={() => showText(item.material)}>离线阅读</button>}
              <button className="ui-btn ui-btn-sm" onClick={() => prepare(item)}>{saved?.book.range ? '更新离线选段' : '准备离线阅读'}</button>
              {!readable && <span className="text-xs text-muted">{saved?.book.range ? '选段版本已变化' : '未下载'}</span>}
            </div>}
            {draft && item.status === 'active' && <label className="flex min-h-9 items-center gap-2">
              <input type="checkbox" aria-label={'加入路线 ' + v.title} checked={picked} disabled={!picked && selection.length >= 200}
                onChange={e => setSelection(e.target.checked ? [...selection, item] : selection.filter(entry => entry.material !== item.material))} />选择用于目标或导出
            </label>}
            {item.status === 'conflict' ? <p className="text-muted">有 {item.heads.length} 个并发版本，请核对后再继续使用。</p> : <>
              {locationOf(v.source) && <p>{locationOf(v.source)}</p>}
              {item.status === 'active' && v.source.repo && <CodePosition key={[scope,rev,...item.heads].join('/')} source={v.source} scope={scope} rev={rev} />}
              {item.status === 'active' && v.source.mark && <OpenMark practice item={item} key={item.heads.join()} source={v.source} scope={scope} />}
              {v.progress.resume && <p className="text-primary">续学位置 · {v.progress.resume}</p>}
              {!!v.tags.length && <p className="text-xs text-muted">{v.tags.map(tag => '#' + tag).join(' ')}</p>}
              {href && <a className="inline-flex max-w-full items-center gap-1 text-primary hover:underline" href={href} target="_blank" rel="noopener noreferrer">
                <ExternalLink className="h-4 w-4 shrink-0" />打开外链 · {new URL(href).hostname}</a>}
              {!goalID && (item.status === 'active' || item.status === 'removed') && !!item.citations?.length && <details>
                <summary className="cursor-pointer">卡片引用 · {item.citations.length}</summary>
                {item.citations.map(c => <div className="mt-2 flex flex-wrap items-center justify-between gap-1" key={c.card}>
                  {/^[a-z0-9_.-]{1,128}$/i.test(c.card) ? <a className="text-primary" href={'#practice/cards:' + c.card}>查看卡片 · {c.card.slice(0, 8)}</a> : <span>卡片 · {c.card.slice(0, 8)}</span>}
                  {c.conflict && <span>引用待核对</span>}
                  <button className="ui-btn ui-btn-sm" disabled={citation.busy} onClick={() => citation.submit(item, c.card, true)}>解除卡片引用</button>
                </div>)}
              </details>}
              {item.status === 'active' && v.links.map(l => {
                const target = targets.get(keyOf(l))
                return <div key={keyOf(l)}>{target && openGoal
                  ? <button className="text-left text-primary hover:underline" onClick={() => openGoal(l.goal)}>{targetTitle(l, target)}</button>
                  : <span className="text-xs text-muted">{targetTitle(l, target)}</span>}</div>
              })}
            </>}
          </article>
        })}
      </div>
      {visible.length > limit && <button className="ui-btn" onClick={() => setLimit(n => n + 20)}>加载更多资料</button>}
    </div>
    {marks && scope && <MarkBatch key={scope} scope={scope} close={() => setMarks(false)} saved={() => { setMarks(false); reset(); reload() }} />}
    {matching && scope && <MaterialMatch key={scope} scope={scope} shelf={shelf} close={() => setMatching(false)} reload={reload}/>}
    {exchange && <MaterialExchange showBatch={showBatch} mode={exchange} selection={selection} outdated={outdated} rev={rev} close={() => setExchange(undefined)} reload={reload} />}
    {draft && <ChapterTasks refresh={jobRefresh} context={{items:shelf.items, concepts, draft, reload}} />}
    {intake && <ChapterIntake initial={intake} live={shelf.items.find(i => i.material === intake.material)} close={() => setIntake(undefined)}
      started={() => { setIntake(undefined); setJobRefresh(v => v + 1) }} />}
    {preparing && owner && <PrepareText initial={preparing} live={shelf.items.find(i => i.material === preparing.material)} library={library} close={() => prepare(undefined)} />}
    {openedFile?.book.range && !openedFile.book.suspended && current && sameEdition(openedFile.book,current) &&
      <TextReader key={openedFile.name + openedFile.book.range.at} file={openedFile} library={library} live={current} card={makeCard} close={() => showText('')} />}
    {card && <MaterialCard initial={card} seed={seedLine ? {question:'如何用自己的话解释第 ' + seedLine + ' 行的内容？',section:'输入第 ' + seedLine + ' 行'} : undefined} live={shelf.items.find(i => i.material === card.material)} close={() => { setCard(undefined); setSeedLine(undefined) }} reload={reload} />}
    <Dialog mobileFullscreen wide open={!!editing} title={edit?.original ? '核对资料与关联' : '登记学习资料'} onClose={close}>
      {editing && <MaterialEditor scope={scope} shelf={shelf} original={edit?.original} seed={seed} close={close} reload={reload}
        saved={() => { close(); reset(); reload() }} />}
    </Dialog>
  </Card>
}
