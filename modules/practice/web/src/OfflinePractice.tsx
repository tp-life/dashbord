/** 断网重开学习模块的独立入口。静态组件随工作台入口预加载，无需登录接口、导航目录或其他业务模块。
 * 页面只持有解锁后的学习身份，只有原工作区重新确认访问权限后才允许补交，所有提交仍逐次核验身份。
 */
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { authLostEvent } from '@workbench/shell'
import { ReadingCards } from './ReadingCards'
import { checkOffline, grant, unlockOffline, revokeOffline } from './offlineAccess'
import { lockEvent, type StudyIdentity } from './studyWorkspace'
import { useStudyProgress } from './studyProgress'
import { StudyFallback } from './StudyFallback'
import { StudyFocus } from './StudyFocus'
import { GoalDownloads } from './GoalDownloads'
import { GoalRecovery } from './GoalRecovery'
import { GoalForm, type Edit, type Goal } from './GoalsView'
import { useGoalDraft, type GoalCopy } from './goalDraft'
import type { Item, Shelf } from './materials'
import { ReadingPanel } from './ReadingLibrary'
import { useReading } from './useReading'
import { OfflineDrill } from './OfflineDrill'
import { useDrillOutbox } from './drillOutbox'
import { useReviewOutbox } from './reviewOutbox'
import { deckName, loadDeck, type DeckCopy } from './reviewDownload'
import { api, Card, Notice } from './runtime'
import { OfflineReview } from './OfflineReview'
import type { Session, StudyData } from './study'

type Grant = NonNullable<ReturnType<typeof grant>>

/** OfflinePractice 无参数，返回口令锁屏或已解锁的学习页。只要原授权被撤销、替换、到期或网页进入历史缓存，立即释放页面明文。 */
export function OfflinePractice() {
  const [saved] = useState(grant)
  const [owner, identify] = useState<StudyIdentity>()
  const [message, report] = useState('')
  const [busy, wait] = useState(false)
  const version = useRef(0)
  const locking = useRef(false)
  /** lock 无参数，取消正在进行的解锁，通知所有本页队列停止使用旧密钥，保留已经保存的密文。 */
  const lock = useCallback(() => {
    // 各队列收到撤销通知会回报身份失效。每次锁屏只能广播一次，避免多个队列互相递归通知。
    if (locking.current) return
    locking.current = true
    version.current++
    identify(undefined); report('本机学习内容已锁定。')
    window.dispatchEvent(new Event(lockEvent))
  }, [])
  useEffect(() => {
    if (!saved) return
    /** verify 无参数，跨标签清理、改密与系统时间变化均需复核，无返回值。 */
    function verify() { if (grant()?.cipher !== saved?.cipher) lock() }
    /** leave 无参数，离开独立页时立即锁定并交还工作台路由，避免浏览器回退后仍显示原页内容。 */
    function leave() {
      if (!/^#practice(?:[/:?]|$)/.test(location.hash)) { lock(); location.reload() }
    }
    // 标签休眠或设备时间前移都可能让计时器与墙上时间不同步，回到前台仍需检查原授权。
    const timer = window.setTimeout(lock, Math.max(0, saved.until - Date.now()))
    window.addEventListener('hashchange', leave)
    const auth = authLostEvent()
    window.addEventListener('storage', verify)
    window.addEventListener('pageshow', verify)
    window.addEventListener('pagehide', lock)
    window.addEventListener('dashbord:logout', lock)
    window.addEventListener(auth, lock)
    document.addEventListener('visibilitychange', verify)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('hashchange', leave)
      window.removeEventListener('storage', verify)
      window.removeEventListener('pageshow', verify)
      window.removeEventListener('pagehide', lock)
      window.removeEventListener('dashbord:logout', lock)
      window.removeEventListener(auth, lock)
      document.removeEventListener('visibilitychange', verify)
    }
  }, [saved, lock])

  /** unlock 接收本机口令表单，异步验证身份与授权有效期。输入错误时不透露目标、账号、笔记或卡片信息。 */
  async function unlock(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || !saved) return
    locking.current = false
    const token = ++version.current
    const password = String(new FormData(event.currentTarget).get('secret') ?? '')
    event.currentTarget.reset()
    wait(true); report('')
    try {
      if (await checkOffline(saved) === 'denied') { lock(); return }
      const identity = await unlockOffline(saved, password)
      if (version.current === token) identify(identity)
    } catch { report('口令不正确或授权已失效，请再试或联网重新设置。') }
    finally { wait(false) }
  }

  return <main className="mx-auto h-dvh max-w-3xl space-y-5 overflow-y-auto bg-canvas p-4 text-ink sm:p-8">
    <header className="flex items-center justify-between gap-2">
      <h1 className="text-xl font-semibold">离线学习</h1>
    </header>
    {owner && saved ? <LocalWorkspace owner={owner} saved={saved} lock={lock} /> :
      <Card title="解锁本机副本" description="请使用开启离线启动时设置的独立口令。">
        {saved && grant()?.cipher === saved.cipher ? <form onSubmit={unlock} className="space-y-3">
          <input type="password" autoComplete="off" aria-label="离线口令" name="secret" required maxLength={256} className="ui-input w-full" placeholder="输入离线口令" />
          <button className="ui-btn ui-btn-primary" disabled={busy}>{busy ? '正在核对…' : '解锁学习内容'}</button>
        </form> : <p>此入口已失效，请联网回到今日学习。</p>}
        {message && <p className="mt-3 text-sm text-muted" role="status">{message}</p>}
        <button className="mt-3 text-sm underline" onClick={() => location.reload()}>联网打开工作台</button>
      </Card>}
  </main>
}

/** LocalWorkspace 接收口令解锁的身份、原设备授权和锁屏回调，返回独立学习区。每次断线收回补交许可，网络恢复后才向宿主核对。 */
function LocalWorkspace({ owner, saved, lock }: { owner: StudyIdentity; saved: Grant; lock: () => void }) {
  const workspace = useRef<StudyIdentity | undefined>(owner)
  const verified = useRef(false)
  const revision = useRef(0)
  const [online, connected] = useState(false)
  const [link, probe] = useState(0)
  const [dirty, protect] = useState(false)
  const [running, focus] = useState<{ session: Session; offset: number }>()
  const [deck, show] = useState<DeckCopy>()
  const [deckError, failed] = useState('')
  const [rev, refresh] = useState(0)
  const [dayRev, refreshDay] = useState(0)
  const [ready, enable] = useState(false)
  /** authorized 无参数，返回工作区核对和原授权是否同时有效，存储权限变化时禁止补交。 */
  const authorized = useCallback(() => verified.current && grant()?.cipher === saved.cipher, [saved])
  /** update 无参数，安排重读本机卡片，避免因计划或目标回执中断评分界面。 */
  const update = useCallback(() => refresh(n => n + 1), [])
  /** updateDay 无参数，安排核对计划，网络失败时保留原缓存。 */
  const updateDay = useCallback(() => refreshDay(n => n + 1), [])
  const [catalog, setCatalog] = useState<Item[]>()
  const [catalogRev, reread] = useState(0)
  const [readingGoal, selectGoal] = useState<{ id: string; title: string }>()
  const books = useRef<HTMLElement>(null)
  // 从路线跳转时复用同一份待交队列。筛选只在解锁期间生效，避免为每个目标重复提交停点。
  useEffect(() => { if (readingGoal) books.current?.scrollIntoView({ block:'start' }) }, [readingGoal])
  const reading = useReading({ owner, lock, authorized, items:catalog, changed: () => reread(n => n+1) })
  const sendReading = reading.drain
  const progress = useStudyProgress(workspace, updateDay, lock, authorized)
  const drafts = useGoalDraft(workspace, updateDay, lock, authorized)
  const reviews = useReviewOutbox(update, lock, authorized)
  const [drillRev, refreshDrill] = useState(0)
  // 回执只推进下载的确认基线。独立页叠加待交操作，保留当前题正在输入的回答。
  const drills = useDrillOutbox(() => {}, lock, () => refreshDrill(n => n + 1), authorized)
  const resumeDrills = drills.resume, sendDrills = drills.drain
  const [drillReady, readyDrills] = useState(false)
  useEffect(() => {
    let stale = false
    void resumeDrills(owner).then(() => { if (!stale) readyDrills(true) })
    return () => { stale = true }
  }, [resumeDrills, owner])
  const cache = progress.cache, restore = progress.restore, resume = drafts.resume, rateSession = reviews.resume
  const sendPoints = progress.drain, sendGoals = drafts.drain, sendRatings = reviews.flush

  useEffect(() => {
    workspace.current = owner
    void restore()
    resume()
    /** storage 接收本机卡片变更，其他标签清理或更新时同步刷新，保留独立评分。 */
    function storage(e: StorageEvent) { if (!e.key || e.key === deckName(owner.scope)) update() }
    window.addEventListener('storage', storage)
    return () => { window.removeEventListener('storage', storage); workspace.current = undefined }
  }, [owner, restore, resume, update])

  useEffect(() => {
    let stale = false
    // 卡片损坏不应妨碍补交先前保存的评分。读取本机队列后才允许翻面，避免再次派发待交卡。
    failed('')
    loadDeck(owner).catch(() => {
      if (!stale) failed('无法读取离线复习卡，请联网重新下载。')
      return undefined
    }).then(async copy => {
      if (stale) return
      await rateSession(owner, copy?.offset ?? 0)
      if (!stale) { show(copy); enable(true) }
    })
    return () => { stale = true }
  }, [owner, rev, rateSession])

  useEffect(() => {
    // 本机服务停机时浏览器仍可能在线，恢复服务不会派发 online。只在前台有限退避探测，避免后台持续发请求。
    let timer = 0
    let attempts = 0
    /** offline 无参数，立即停止后续补交。先前请求仍须在服务端按工作区和原始操作号匹配。 */
    function offline() {
      window.clearTimeout(timer)
      revision.current++; verified.current = false; connected(false)
    }
    /** foreground 无参数，回到页面时重新核验停用、换号与授权；隐藏时不主动联网探测。 */
    function foreground() {
      if (!document.hidden) { attempts = 0; void verify() }
    }
    /** verify 无参数，异步核对有效身份，过期响应和已撤销的授权不能重新激活队列。 */
    async function verify() {
      window.clearTimeout(timer)
      const seq = ++revision.current
      const result = await checkOffline(saved)
      if (seq !== revision.current) return
      if (result === 'denied') { lock(); return }
      if (result !== 'verified') {
        offline()
        if (navigator.onLine && !document.hidden && attempts < 3) timer = window.setTimeout(verify, [5000, 15000, 30000][attempts++])
        return
      }
      attempts = 0
      verified.current = true; connected(true)
      await Promise.all([sendPoints(), sendGoals(), sendRatings(), sendDrills(), sendReading()])
    }
    document.addEventListener('visibilitychange', foreground)
    window.addEventListener('offline', offline)
    window.addEventListener('online', verify)
    void verify()
    return () => {
      revision.current++; verified.current = false
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', foreground)
      window.removeEventListener('offline', offline)
      window.removeEventListener('online', verify)
    }
  }, [link, saved, lock, sendPoints, sendGoals, sendRatings, sendDrills, sendReading])

  useEffect(() => {
    if (!online || !authorized()) return
    let stale = false
    // 完成回执到达后重读原身份的最新投影，否则本机旧计划会在后续断网时再次显示已完成会话。
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
    api<StudyData>('/api/practice/study-day?device_zone=' + encodeURIComponent(zone), {
      headers: { 'X-Practice-Scope': owner.scope }, timeoutMs: 8000, cache: 'no-store',
    }).then(data => {
      if (!stale && authorized()) void cache(data, data.now * 1000 - Date.now())
    }).catch(error => {
      if (!stale && (error?.status === 401 || error?.status === 403)) {
        try { revokeOffline(saved) } catch { /* 存储受限时仍须释放当前页面的明文。 */ }
        lock()
      }
    })
    return () => { stale = true }
  }, [online, dayRev, authorized, owner, cache, lock, saved])

  useEffect(() => {
    if (!online || !authorized() || !reading.files.length && !catalogRev) return
    let stale = false
    // 重新验证工作区后才取书目，不取设备密钥或原文。凭据失效立即锁定，临时不可用保留已核对过的上一版。
    api<Shelf>('/api/practice/materials', { headers: { 'X-Practice-Scope': owner.scope }, timeoutMs:8000, cache:'no-store' })
      .then(result => { if (!stale && authorized()) setCatalog(result.items) })
      .catch(error => { if (!stale && (error?.status === 401 || error?.status === 403)) lock() })
    return () => { stale = true }
  }, [online, authorized, reading.files.length, catalogRev, owner, lock])

  /** leave 接收用户主动离开时的回调。当前回答未入队时明确提示，身份撤销和过期锁屏始终立即执行。 */
  function leave(action: () => void) {
    if (!dirty || window.confirm('当前专项回答尚未保存。确定放弃最新输入并离开？')) action()
  }
  const cards = { owner, authorized, lock, reload: () => reread(n => n + 1) }
  // 独立启动页仅展示同一规划日、已解锁且属于下载范围的路线。新任务须由工作台校时并确认。
  const agenda = progress.copy?.agenda
  const route = running && agenda && !agenda.merged && running.session.day.date === agenda.day.date && running.session.day.zone === agenda.day.zone
    ? { items: agenda.items, done: agenda.done } : undefined
  if (running) return <StudyFocus key={running.session.id} plan={route} noteAccess={{ scope:owner.scope, revoke:lock }} reading={{ cards, library: reading, items: catalog, offline: !online }} session={running.session} offset={running.offset} save={progress.save}
    offline={!online} lock={lock} protectedCopy waiting={progress.entries.filter(entry => entry.ticket.change.point.session === running.session.id).length} onExit={() => focus(undefined)} />
  return <>
    <div className="space-y-2 text-sm text-muted">
      <p role="status">{online ? '原工作区已核对，待交内容将自动补交。' : '当前使用加密副本。待交内容仅存在本机，清除站点数据后无法恢复。'}</p>
      <button className="ui-btn mr-2" onClick={() => leave(lock)}>锁定学习页</button>
      {online ? <button className="ui-btn" onClick={() => leave(() => location.reload())}>返回在线工作台</button> :
        <button className="ui-btn" onClick={() => probe(n => n + 1)}>重新核对连接</button>}
    </div>
    <StudyFallback progress={progress} resume={(session, offset) => leave(() => focus({ session, offset }))} />
    <OfflineReview deck={deck} ready={ready} error={deckError} reviews={reviews} />
    {drillReady && <OfflineDrill protect={protect} scope={owner.scope} queue={drills} rev={drillRev} />}
    <section ref={books} className="min-w-0 space-y-2">
      {readingGoal && <div className="flex flex-wrap items-center justify-between gap-2">
        <strong className="break-words">路线资料 · {readingGoal.title}</strong>
        <button className="ui-btn" onClick={() => selectGoal(undefined)}>查看全部离线资料</button>
      </div>}
      <ReadingPanel key={readingGoal?.id} library={reading} items={catalog} goal={readingGoal?.id} showEmpty={!!readingGoal} />
    </section>
    <ReadingCards access={cards} offline={!online} items={catalog} />
    <OfflineRoutes drafts={drafts} readGoal={(id,title) => selectGoal({id,title})} />
  </>
}

/** OfflineRoutes 接收已解锁的目标副本操作接口和按目标阅读回调，返回下载路线和原有目标编辑器。只恢复本人主动保存的版本，编辑前不创建新草稿。 */
function OfflineRoutes({ drafts, readGoal }: { readGoal: (id: string, title: string) => void; drafts: ReturnType<typeof useGoalDraft> }) {
  const [edit, set] = useState<Edit>()
  const [base, baseline] = useState<Goal>()
  const [busy, wait] = useState(false)
  const [error, report] = useState('')
  /** open 接收编辑内容及原本机副本，绑定原始修订作为核对基线，无返回值或网络操作。 */
  function open(value: Edit, entry?: GoalCopy) {
    drafts.begin(entry); baseline(entry?.copy.base ?? (value.version ? value.goal : undefined))
    set(value); report('')
  }
  /** save 接收是否确认提交，等待草稿或队列写入成功后退出。拒绝、空间不足等错误保留表单。 */
  async function save(confirm: boolean) {
    if (!edit || busy) return
    wait(true); report('')
    try {
      if (confirm) await drafts.confirm(edit, base)
      else if (!await drafts.persist(edit, base, 'draft')) return
      drafts.close(false); set(undefined)
    } catch (reason) { report(reason instanceof Error ? reason.message : '未能保存路线') }
    finally { wait(false) }
  }
  if (!drafts.identity) return null
  return <>
    {(error || drafts.notice) && <Notice tone="warn">{error || drafts.notice}</Notice>}
    {edit ? <GoalForm standalone rev={0} edit={edit} concepts={[]} busy={busy} blocked={false} status={drafts.status}
      change={next => { set(next); void drafts.persist(next, base, 'draft') }} submit={() => void save(true)} park={() => void save(false)}
      cancel={() => { if (window.confirm('删除当前编辑的本机草稿？')) { drafts.close(true); set(undefined) } }} /> : <>
      <GoalDownloads readGoal={readGoal} identity={drafts.identity} items={null} drafts={drafts.entries} busy={busy} open={open} />
      <GoalRecovery drafts={drafts} busy={busy} open={entry => open(entry.copy.edit, entry)} />
    </>}
  </>
}
