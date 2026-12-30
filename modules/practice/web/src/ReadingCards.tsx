/** 阅读中随手制卡。表单放在专注面板内部，避免弹窗被沉浸层遮挡。恢复列表也可在清理选段后独立使用。 */
import { useEffect, useRef, useState, type ReactNode } from 'react'
import type { PracticeDeck } from './api'
import { MaterialCardFields, cardFields, type CardFields } from './MaterialCard'
import { locationOf, type Item } from './materials'
import { cardDraftEvent, cardPrefix, loadCards, writeCard, type CardCopy, type ReadingCard } from './readingCardDraft'
import { sameEdition } from './readingCopy'
import { api, Notice } from './runtime'
import { errText, newID } from './shared'
import type { StudyIdentity } from './studyWorkspace'

export type CardAccess = { owner: StudyIdentity; lock: () => void; authorized: () => boolean; reload: () => void }
type Props = {
  access: CardAccess
  items?: Item[]
  offline: boolean
  children?: (start?: (copy: CardCopy) => void) => ReactNode
}

/** ReadingCards 接收工作区授权、当前目录、连接状态和可选阅读区，返回阅读区和可独立恢复的制卡编辑器。
 * 切换标签时重读列表。已打开的表单保留原基线，另一标签的写入不能直接替换当前输入。
 */
export function ReadingCards({ access, items, offline, children }: Props) {
  const { owner } = access
  const current = useRef(access)
  current.current = access
  const [opened, edit] = useState<CardCopy>()
  const [files, show] = useState<CardCopy[]>([])
  const [error, warn] = useState('')
  const [revision, refresh] = useState(0)
  const [notice, report] = useState('')
  useEffect(() => {
    if (opened) return
    let stale = false
    /** changed 接收其他页面的存储事件 e，命中本工作区或清空存储时刷新。无返回值，不处理无关页面。 */
    function changed(e: StorageEvent) {
      if (!e.key || e.key.startsWith(cardPrefix(owner))) refresh(n => n + 1)
    }
    /** local 无参数，前一编辑器离开后异步写入完成时重读列表，无返回值，不接受事件提供的数据。 */
    function local() { refresh(n => n + 1) }
    window.addEventListener('storage', changed)
    window.addEventListener(cardDraftEvent, local)
    loadCards(owner).then(result => {
      if (stale) return
      show(result.copies)
      warn(result.broken ? result.broken + ' 份制卡草稿无法解锁，已保留原副本。' : '')
    }).catch(() => { if (!stale) warn('无法读取制卡草稿，请检查浏览器权限。') })
    return () => {
      stale = true
      window.removeEventListener('storage', changed)
      window.removeEventListener(cardDraftEvent, local)
    }
  }, [owner, opened, revision])

  // 选段已清理但草稿尚在时，只有打开草稿才需要重新查询书目。一次失败不能造成持续轮询。
  useEffect(() => {
    if (opened && !items && !offline) current.current.reload()
  }, [opened, items, offline])

  /** open 接收所选或新建的副本 copy，打开独立编辑器，无返回值。清空旧提示和列表，避免短暂展示已提交的副本。 */
  function open(copy: CardCopy) { show([]); report(''); edit(copy) }
  /** finish 接收可选完成提示 message，关闭表单并触发列表重读，无返回值。不会导致专注页跳转。 */
  function finish(message = '') { edit(undefined); report(message) }

  return <>
    {children?.(opened ? undefined : open)}
    {notice && <p role="status">{notice}</p>}
    {error && <Notice tone="warn">{error}</Notice>}
    {opened ? <Editor key={opened.draft.id} access={access} initial={opened} offline={offline}
      live={items?.find(i => i.material === opened.draft.material)} finish={finish} /> :
      !!files.length && <div className="space-y-2 rounded-lg border border-hairline p-3 text-sm">
        <p className="font-medium">本机制卡草稿 · {files.length}</p>
        {files.map(file => <div key={file.draft.id} className="flex flex-wrap items-center justify-between gap-2">
          <span className="min-w-0 break-words">{file.draft.title} · 第 {file.draft.line} 行 · {file.draft.request ? '回执待确认' : '未入库'}</span>
          <button className="ui-btn ui-btn-sm" onClick={() => open(file)}>继续制卡</button>
        </div>)}
      </div>}
  </>
}

type EditorProps = Pick<Props, 'access' | 'offline'> & { initial: CardCopy; live?: Item; finish: (message?: string) => void }

/** Editor 接收当前身份、连接状态、初稿、在线资料和结束回调，返回手写问答表单。存储失败保留输入，未确认回执时冻结请求内容。 */
function Editor({ initial, access, offline, live, finish }: EditorProps) {
  const { owner } = access
  const [draft, edit] = useState(initial.draft)
  const [decks, list] = useState<PracticeDeck[]>([])
  const [retry, refresh] = useState(0)
  const [deckError, warn] = useState('')
  const [error, report] = useState('')
  const [saved, checkpoint] = useState<ReadingCard | undefined>(initial.cipher ? initial.draft : undefined)
  const [busy, wait] = useState(false)
  const copy = useRef(initial)
  const tail = useRef(Promise.resolve())
  const active = useRef(false)
  const locked = useRef(false)
  const panel = useRef<HTMLElement>(null)
  const current = useRef(access)
  current.current = access
  const same = sameEdition(draft, live)
  const matches = same && live?.heads.join() === draft.parents.join()
  const data = cardFields(draft)
  const ready = !offline && !busy && (!!draft.request || matches && data.front && data.back && decks.some(d => d.id === draft.deck))

  useEffect(() => {
    active.current = true
    panel.current?.focus()
    return () => { active.current = false }
  }, [])
  useEffect(() => {
    list([]); warn('')
    if (offline || draft.request || !current.current.authorized()) return
    let stale = false
    // 牌组不放进恢复副本。重新联网需先核实当前身份，旧牌组消失时由用户重新指定。
    api<{ items: PracticeDeck[] }>('/api/practice/decks', {
      headers: { 'X-Practice-Scope': owner.scope }, cache: 'no-store', timeoutMs: 8000,
    }).then(result => {
      if (!stale && current.current.authorized()) list(result.items ?? [])
    }).catch(e => {
      if (stale) return
      if (e?.status === 401 || e?.status === 403) current.current.lock()
      else warn(errText(e, '无法核对牌组。'))
    })
    return () => { stale = true }
  }, [owner, offline, retry, draft.request])

  /** persist 接收下一版 next，异步按输入顺序持久化并更新已保存标识。失败向调用方报告，后续重试从最后成功的密文开始。 */
  function persist(next: ReadingCard) {
    const writing = tail.current.then(async () => {
      const cipher = await writeCard(owner, copy.current, next)
      copy.current = { draft: next, cipher }
      checkpoint(next)
    })
    tail.current = writing.catch(e => report(errText(e, '本机保存失败，请检查空间和存储权限。')))
    return writing
  }

  /** change 接收手写字段或明确核对的版本 patch，无返回值。每次输入都排入密文写入队列，切走专注页也能完成已发起的保存。 */
  function change(patch: Partial<CardFields> | Pick<ReadingCard, 'parents' | 'title'>) {
    if (locked.current || draft.request) return
    const next = { ...draft, ...patch }
    edit(next); report('')
    void persist(next)
  }

  /** close 接收是否删除 discard，异步等待本机保存或明确丢弃。删除只作用于当前基线，失败时保留编辑器。 */
  async function close(discard: boolean) {
    if (locked.current || discard && !window.confirm('删除本机这份问答草稿？')) return
    locked.current = true; wait(true)
    try {
      await tail.current
      if (discard) await writeCard(owner, copy.current)
      else if (copy.current.draft !== draft || !copy.current.cipher) await persist(draft)
      finish(discard ? '本机草稿已删除。' : '已加密保存在本机，可在资料库继续制卡。')
    } catch (e) { report(errText(e, '未能处理草稿，请保留当前输入。')) }
    finally { locked.current = false; wait(false) }
  }

  /** reread 无参数，明确放弃未保存的编辑状态，回到本机最新列表。不会删除、覆盖或重发其他标签页已经保存的操作。 */
  function reread() {
    if (!locked.current && window.confirm('放弃本页未保存的输入并重新读取本机草稿？')) finish()
  }

  /** submit 无参数，异步确认入库。先把完整请求身份落盘，网络中断后只能按原请求重试，不能把未知结果作为另一张新卡提交。 */
  async function submit() {
    if (!ready || locked.current || !access.authorized()) return
    locked.current = true; wait(true); report('')
    const frozen = { ...draft, request: draft.request ?? newID() }
    try {
      await persist(frozen)
      edit(frozen)
      if (!active.current || !current.current.authorized()) return
      try {
        // 只发送已确认字段。资料标题、正文和本机下载信息都不在接口载荷中，父版本由服务端事务核对。
        const receipt = await api<{ id: string }>('/api/practice/materials/card', {
          method: 'POST', headers: { 'X-Practice-Scope': owner.scope }, timeoutMs: 12000,
          body: JSON.stringify({ ...data, id: frozen.request, material: draft.material, parents: draft.parents, section: '输入第 ' + draft.line + ' 行' }),
        })
        if (!receipt.id) throw new Error('未收到卡片编号，请重试原提交。')
      } catch (e) {
        const status = (e as { status?: number }).status
        if (status === 401 || status === 403) { if (active.current) current.current.lock(); return }
        // 只有接口明确拒绝才允许改稿。超时、无响应、服务故障及回执不完整时保留原操作号。
        if (status === 409 || status === 400) {
          const restored = { ...draft, request: undefined }
          await persist(restored)
          edit(restored)
        }
        throw e
      }
      await writeCard(owner, copy.current)
      finish('问答卡与第 ' + draft.line + ' 行的出处已保存。')
    } catch (e) { report(errText(e, '制卡尚未确认，请重试。')) }
    finally {
      if (active.current) current.current.reload()
      locked.current = false; wait(false)
    }
  }

  return <section ref={panel} tabIndex={-1} aria-label="专注制卡" className="min-w-0 space-y-3 break-words rounded-lg border border-hairline p-3 text-sm">
    <p className="font-medium">{draft.title} · 输入第 {draft.line} 行</p>
    <p className="break-all text-xs text-muted">{locationOf(draft.source)} {draft.source.url}</p>
    {draft.request ? <Notice tone="warn">回执待确认。请联网重试原提交，系统会核对原卡号。</Notice> :
      offline ? <p>正在离线编辑。联网后核对出处与牌组，再确认入库。</p> :
        !matches && <Notice tone="warn">{same && live ? <>
          <p>资料已更新，请核对「{live.value.title}」与第 {draft.line} 行。</p>
          <button disabled={busy} className="underline" onClick={() => change({ parents: live.heads, title: live.value.title })}>已核对，使用最新资料</button>
        </> : <>来源已换版或暂不可用。请在资料库核对，原稿可保留。 <button className="underline" onClick={access.reload}>重新核对出处</button></>}</Notice>}
    <MaterialCardFields value={draft} busy={busy || !!draft.request} decks={decks} change={change} />
    {deckError && <Notice tone="error">{deckError} <button className="underline" onClick={() => refresh(n => n + 1)}>重新读取牌组</button></Notice>}
    {error && <Notice tone="error">{error} <button className="underline" disabled={busy} onClick={reread}>重新读取本机草稿</button></Notice>}
    <p role="status" className="text-xs text-muted">{saved === draft ? '已加密保存在本机' : '本机尚未保存'} · 只提交手写问答、标签、牌组和出处，不附原文。</p>
    <div className="flex flex-wrap justify-end gap-2">
      {!draft.request && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void close(true)}>删除本机草稿</button>}
      <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void close(false)}>保留草稿并收起</button>
      <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={!ready} onClick={() => void submit()}>{draft.request ? '重试原提交' : '保存卡片与出处'}</button>
    </div>
  </section>
}
