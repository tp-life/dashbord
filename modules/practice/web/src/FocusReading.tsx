/** 专注中的资料来自学习模块已获授权的文本选段与用户本次选择的音视频。在线按当前目录核对，断网仅使用解锁的设备副本。
 * 阅读排版、打开的选段与遮挡状态属于本次页面运行态，不落盘、不同步。确认的行号及笔记沿用资料和专注各自的同步与备份。
 */
import { useEffect, useMemo, useState } from 'react'
import type { ReadingChoice } from './FocusTutor'
import { api, Notice } from './runtime'
import { ReadingCards, type CardAccess } from './ReadingCards'
import { startCard } from './readingCardDraft'
import { ReadingBody } from './ReadingText'
import { sameEdition, savedLine, type LocalReading } from './readingCopy'
import { useReading, type ReadingLibrary } from './useReading'
import { group, formats, type Item, type Shelf } from './materials'
import { MediaRoom } from './MediaStudy'
import { clockText } from './mediaTimeline'
import type { FocusBookmark, Task } from './study'
import type { StudyIdentity } from './studyWorkspace'

export type FocusLibrary = {
  cards?: CardAccess
  library: ReadingLibrary
  items?: Item[]
  offline: boolean
  failed?: boolean
  retry?: () => void
  activate?: () => void
}

/** useFocusLibrary 接收解锁身份 owner、联网状态 offline、刷新序号 rev 和撤权回调 lock。
 * 返回当前专注可用的目录与设备队列。离开专注后如仍有待交行号，沿用本次打开的队列处理回执；注销时销毁明文。
 */
export function useFocusLibrary(owner: StudyIdentity | undefined, offline: boolean, rev: number, lock: () => void): FocusLibrary {
  const [shelf, setShelf] = useState<{ owner: StudyIdentity; items: Item[] }>()
  const [failed, fail] = useState(false)
  const [revision, update] = useState(0)
  const items = owner && shelf?.owner === owner ? shelf.items : undefined
  /** retry 无参数，重新读取当前目录，无返回值。只刷新书目，不重开会话或替换停点。 */
  function retry() { update(n => n + 1) }
  const library = useReading({ owner, lock, items, changed: retry, authorized: () => !offline })
  useEffect(() => {
    if (!owner) { setShelf(undefined); fail(false); return }
    // 打开资料面板即允许读取本工作区目录。音视频按次选取，不要求事先下载过文本。
    // 离线时仍须参考上次得知的撤回信息，防止已知失效的旧文本因清空目录而重新可见。
    if (offline) { fail(true); return }
    let stale = false
    // 需要在线时核对实际工作区，不能在新账号下复用原书目。回执或推送比请求更晚到达时丢弃旧响应。
    api<Shelf>('/api/practice/materials', { headers: { 'X-Practice-Scope': owner.scope }, cache: 'no-store', timeoutMs: 8000 })
      .then(data => {
        if (stale) return
        setShelf({ owner, items: data.items })
        fail(false)
      })
      .catch(error => {
        if (stale) return
        if (error?.status === 401 || error?.status === 403) { lock(); return }
        fail(true)
      })
    return () => { stale = true }
  }, [owner, offline, rev, revision, lock])
  const cards = owner ? { owner, lock, authorized: () => !offline, reload: retry } : undefined
  return { library, items, offline, failed, retry, cards }
}

type Props = {
  positions: FocusBookmark[]
  pin: (value: FocusBookmark) => void
  reading: FocusLibrary
  task: Task
  ask?: (choice: ReadingChoice) => boolean
  excerpt: (value: string) => boolean
  markQuestion: (title: string, line: number) => void
  visible: boolean
  disabled: boolean
}

/** rank 接收任务 task、可选的设备副本 file 与可选在线目录项 live，返回按步骤、目标、其他资料排列的优先级。
 * 离线副本只记录目标号，不能由同名标题推断步骤引用。排序不写回资料、任务或目标，无外部错误。
 */
function rank(task: Task, file: LocalReading | undefined, live?: Item) {
  if (!task.goal) return 2
  if (!live) return file?.book.goals.includes(task.goal) ? 1 : 2
  const links = live.value.links.filter(l => l.goal === task.goal)
  if (links.some(l => l.node && l.node === task.ref)) return 0
  return links.length ? 1 : 2
}

/** matchesEdition 接收会话位置和在线目录项，返回原修订是否仍对应当前来源。未同步的修订、撤回或冲突都不能匹配。
 * 标题和标签不参与版本比较，避免资料整理后无法回读；即使标题相同，也不能跨资料或跨版本跳转。
 */
function matchesEdition(mark: FocusBookmark, item: Item) {
  const old = item.history.find(row => row.id === mark.revision)
  return !!old && !old.removed && sameEdition({ material: mark.material, source: old.value.source }, item)
}

/** positionKey 接收已核对的定位 mark（FocusBookmark），返回与对象字段顺序无关的本机键。允许媒体零秒，不读取原件，不抛出外部错误。 */
function positionKey(mark: FocusBookmark) {
  return JSON.stringify([mark.material, mark.revision, mark.line, mark.version, mark.at_ms ?? 0])
}

/** FocusReading 接收已授权目录、任务、按新到旧的定位数组与登记回调、标疑、按次提问及授权摘录回调、面板显隐及笔记锁，返回资料列表和内嵌阅读器或播放器。
 * 当前选段被清理、换版或暂停时立即卸载阅读器，禁止暗中切换到另一份内容；只有用户选择才展开原文。
 */
export function FocusReading({ reading, positions, pin, task, markQuestion, excerpt, ask, disabled, visible }: Props) {
  const { library, items, offline, failed, retry, cards } = reading
  const [opened, open] = useState('')
  const [chosen, choose] = useState('')
  // 相同版本回读同一行只列一次。待交重试可能已在服务端落盘，先出现的最新位置优先。
  const options = useMemo(() => {
    const unique = new Map<string, FocusBookmark>()
    for (const mark of positions) unique.set(positionKey(mark), mark)
    return unique
  }, [positions])
  const bookmark = chosen ? options.get(chosen) : positions[0]
  const [resume, restore] = useState<FocusBookmark>()
  const [hidden, conceal] = useState(false)
  const [size, resize] = useState(17)
  const [spacing, space] = useState(0)
  const [height, adjust] = useState(1.8)
  const [width, limit] = useState(64)
  const catalog = new Map(items?.map(i => [i.material, i]))
  const copies = library.files.filter(f => f.book.range)
  const titles = new Map(copies.map(f => [f.book.material, f.book.title]))
  const rows = copies.flatMap(file => {
    const live = catalog.get(file.book.material)
    if (file.book.suspended || (items || !offline) && !sameEdition(file.book, live)) return []
    const last = file.book.pending.at(-1)?.line ?? (live ? savedLine(live) : file.book.confirmed)
    return [{ file, live, last, rank: rank(task, file, live) }]
  })
  // 同名副本重新下载后必须再次点开。旧行号与暂时遮挡的内容不能沿用到另一份原文。
  const active = rows.find(row => row.file.name + ':' + row.file.book.range?.at === opened)
  // 媒体只取在线核对过的有效版本。只变更笔记、目录或标签时保留同一授权，改版、撤回或分支冲突后卸载旧播放器。
  const courses = offline || failed ? [] : (items ?? [])
    .filter(i => i.status === 'active' && group(i.value.source.format) === 'media')
    .map(item => ({ item, key: JSON.stringify([item.material, item.value.source]), rank: rank(task, undefined, item) }))
  // 两种资料共用顺序，避免未关联的课程排在本步骤的文字选段之前。
  const choices = [...courses, ...rows].sort((a,b) => a.rank - b.rank ||
    ('item' in a ? a.item.value.title : a.file.book.title).localeCompare('item' in b ? b.item.value.title : b.file.book.title, 'zh-CN'))
  const course = courses.find(row => row.key === opened)
  const checking = !offline && !items
  // 离线时只能匹配下载时核对的修订。换选段后必须重新检查实际行号范围，不能把超界行号挪到第一行。
  const line = bookmark?.line
  const text = bookmark && line ? rows.find(({ file, live }) => {
    const { book } = file
    const range = book.range!
    return book.material === bookmark.material && line >= range.from &&
      line < range.from + range.text.split('\n').length &&
      (live ? matchesEdition(bookmark, live) : book.editionRevision === bookmark.revision)
  }) : undefined
  const media = bookmark?.version ? courses.find(({ item }) => {
    const version = item.value.progress.point?.version ?? item.value.outline?.version
    return matchesEdition(bookmark, item) && (!version || version === bookmark.version)
  }) : undefined
  /** select 接收本机文件名或课程版本键 name 及可选的会话位置，切换或关闭资料，无返回值。普通打开仍使用全局进度。 */
  function select(name: string, mark?: FocusBookmark) {
    open(name)
    if (!name) choose('')
    restore(mark)
    conceal(task.kind === 'recall')
  }
  if (!cards) return null
  if (course) return <MediaRoom key={course.key} item={course.item} scope={cards.owner.scope} reload={retry}
    inline={{ visible, disabled, append: excerpt,
      resume: resume?.version ? { version: resume.version, at: resume.at_ms ?? 0 } : undefined,
      pin: (version, at_ms) => pin({ material: course.item.material, revision: course.item.heads[0], version, at_ms }),
    }} close={() => select('')} />
  return <div className="min-w-0 space-y-3 text-sm">
    {!opened && !checking && bookmark && <div className="rounded-lg bg-surface-subtle p-3">
      {options.size > 1 && <label className="mb-2 block text-xs">本次专注的资料位置
        <select className="ui-select mt-1 block min-h-11 w-full max-w-full" aria-label="专注历史位置"
          value={chosen} onChange={e => choose(e.target.value)}>
          {[...options].map(([key, mark], i) => <option key={key} value={i ? key : ''}>
            {i ? '之前 ' + i : '最新'} · {catalog.get(mark.material)?.value.title || titles.get(mark.material) || '待核对资料'} · {mark.line ? '第 ' + mark.line + ' 行' : clockText(mark.at_ms ?? 0)}
          </option>)}
        </select>
        {chosen && <span className="mt-1 block">回看不会修改停点。再次选择记住位置后才更新。</span>}
      </label>}
      {text ? <button className="ui-btn ui-btn-sm" onClick={() => select(text.file.name + ':' + text.file.book.range?.at, bookmark)}>
        继续本次专注 · 第 {bookmark.line} 行
      </button> : media ? <button className="ui-btn ui-btn-sm" onClick={() => select(media.key, bookmark)}>
        继续本次专注 · {clockText(bookmark.at_ms ?? 0)}
      </button> : <p>本次专注的原资料、版本或选段暂不可用。请同步后核对来源，并在本机准备对应范围。</p>}
      {(text || media) && <p className="mt-1 break-words text-xs text-muted">{text?.live?.value.title || text?.file.book.title || media?.item.value.title} · 不改变资料库进度</p>}
    </div>}
    {!checking && !courses.length && !copies.length && !opened && !library.broken && !library.message &&
      <p className="text-sm text-muted">本机暂无选段。可在资料库用「准备离线阅读」保存有权阅读的文本。{offline ? '联网后可选择课程。' : '也可登记音视频后在这里选取本机文件。'}</p>}
    {library.message && <Notice tone="warn">{library.message} <button className="underline" onClick={library.refresh}>重试读取</button></Notice>}
    {!!library.broken && <Notice tone="warn">有 {library.broken} 份副本无法解锁，请回到资料库核对。</Notice>}
    {failed && !offline && <Notice tone="warn">暂时无法核对最新目录。{items && '文本沿用上次核对的版本。'}课程需重新核对后打开。 <button className="underline" onClick={retry}>重试读取书目</button></Notice>}
    {checking && !failed && <p role="status">正在核对资料版本…</p>}
    {!checking && rows.length < copies.length && <p className="text-muted">有选段已换版或不可用，请在资料库重新核对。</p>}
    {opened && !active && !checking && <Notice tone="warn">当前资料不可用，未更换为其他资料。<button className="underline" onClick={() => select('')}>返回资料列表</button></Notice>}
    <ReadingCards key={cards.owner.scope} access={cards} offline={offline} items={items}>
      {start => active ? <>
        <strong className="block break-words">{active.live?.value.title || active.file.book.title}</strong>
        <details>
          <summary className="cursor-pointer text-muted">本次阅读排版</summary>
          <div className="mt-2 grid grid-cols-2 gap-3">
            <label>字号 · {size} px<input className="block w-full" aria-label="阅读字号" type="range" min={14} max={30} value={size} onChange={e => resize(Number(e.target.value))} /></label>
            <label>字距 · {spacing} px<input className="block w-full" aria-label="阅读字距" type="range" min={0} max={4} step={0.5} value={spacing} onChange={e => space(Number(e.target.value))} /></label>
            <label>行高 · {height} 倍<input className="block w-full" aria-label="阅读行高" type="range" min={1.3} max={2.5} step={0.1} value={height} onChange={e => adjust(Number(e.target.value))} /></label>
            <label>行宽 · {width} 字<input className="block w-full" aria-label="阅读行宽" type="range" min={20} max={80} value={width} onChange={e => limit(Number(e.target.value))} /></label>
          </div>
        </details>
        <ReadingBody key={active.file.name + ':' + active.file.book.range?.at} file={active.file} live={active.live} library={library} close={() => select('')}
          focus={{ markQuestion, excerpt, ask, disabled, initialLine: resume?.line,
            pin: line => pin({ material: active.file.book.material, revision: active.file.book.editionRevision ?? active.file.book.parents[0], line }),
            makeCard: start && (line => start(startCard(active.file.book, line, active.live))), concealed: hidden, toggle: () => conceal(!hidden),
            style: { fontSize: size, letterSpacing: spacing, lineHeight: height, maxWidth: width + 'em' } }} />
      </> : <div className="max-h-72 space-y-2 overflow-auto">
        {choices.map(choice => {
          const { rank } = choice
          if ('item' in choice) {
            const { item, key } = choice
            return <button key={key} className="block w-full break-words rounded-lg border border-hairline p-3 text-left hover:bg-primary/5" onClick={() => select(key)}>
              <span className="mr-2 text-xs text-muted">{['本步骤', '本目标', '资料库'][rank]} · {formats[item.value.source.format]}</span>{item.value.title}
              <span className="block text-xs text-muted">{item.value.progress.point ? '继续播放 · ' + clockText(item.value.progress.point.at_ms) : '选择本机音视频'}</span>
            </button>
          }
          const { file, live, last } = choice
          return <button key={file.name} className="block w-full break-words rounded-lg border border-hairline p-3 text-left hover:bg-primary/5" onClick={() => select(file.name + ':' + file.book.range?.at)}>
            <span className="mr-2 text-xs text-muted">{['本步骤', '本目标', '本机选段'][rank]}</span>{live?.value.title || file.book.title}
            <span className="ml-2 text-xs text-muted">{file.book.source.edition}</span>
            {last && <span className="block text-xs text-muted">上次停在第 {last} 行{file.book.pending.length ? ' · 待确认' : ''}</span>}
          </button>
        })}
      </div>}
    </ReadingCards>
  </div>
}
