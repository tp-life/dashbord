/**
 * 离线工作区随主入口预加载，不依赖在线鉴权外壳、编辑器的延迟分块或在线搜索服务。
 * Markdown、收件箱和本机回执共用一个已验证的设备身份，重新联网后仍需核对服务端身份。
 */
import { useCallback, useEffect, useState } from 'react'
import type { CaptureItem, Note } from './api'
import { identityChanged, lockOfflineScope, offlineScope, verifyOfflineScope } from './offlineIdentity'
import { cachedInbox, cachedPages, loadOfflinePolicy, reconcileOfflinePages, type CachedPage } from './offlineStore'
import { enqueueOfflineOp, flushOfflineOps, lastReceipt, listOfflineOps, offlineID, preserveConflict, queueChanged, type OfflineOp, type StagedFile } from './offlineQueue'

let validation: ReturnType<typeof setTimeout> | undefined

/** 合并同步事件引起的密集失效通知。无参数无返回值，断网时保留普通副本，重连后重新核对授权。 */
export function scheduleOfflineValidation(): void {
  if (!loadOfflinePolicy().lastSyncedAt) return
  clearTimeout(validation)
  validation = setTimeout(() => { void reconcileOfflinePages(offlineScope()).catch(() => {}) }, 500)
}

/** 登录成功后绑定工作区并按需重放。authenticated 是宿主鉴权结果，无返回值，离线故障由手动补交入口反馈。 */
export function handleNotesAuth(authenticated: boolean): void {
  if (!authenticated) {
    lockOfflineScope()
    return
  }
  void verifyOfflineScope().then(async scope => {
    if (loadOfflinePolicy().lastSyncedAt) await reconcileOfflinePages(scope)
    await flushOfflineOps(false)
  }).catch(() => {})
}

/**
 * 无参数，返回是否启动独立编辑器。显式离线地址及已准备的笔记入口在服务断开时可打开，
 * 收到登录拒绝时禁止回退到历史身份。其他模块启动不等待笔记接口。
 */
export async function shouldOpenOfflineNotebook(): Promise<boolean> {
  const explicit = new URLSearchParams(location.search).get('notes-offline') === '1'
  if (!explicit && (!offlineScope() || (location.hash && !/^#\/?notes(?:[/?]|$)/.test(location.hash)))) return false
  try {
    const scope = await verifyOfflineScope()
    if (explicit && loadOfflinePolicy().lastSyncedAt) await reconcileOfflinePages(scope)
    return explicit
  } catch (err) {
    return !!offlineScope() && (err instanceof TypeError || (err as Error).name === 'TimeoutError')
  }
}

/** 仅在仍绑定原身份时补交。无参数无返回值，用户登出后不得通过网络事件重新激活已锁定队列。 */
function resumeNotes(): void {
  if (offlineScope()) handleNotesAuth(true)
}

if (typeof window !== 'undefined') window.addEventListener('online', resumeNotes)

/** 以本机日历取日期，避免凌晨捕获落到 UTC 前一天。无参数，返回日期字符串，不抛错。 */
function localDate(): string {
  const now = new Date()
  return [now.getFullYear(), String(now.getMonth()+1).padStart(2,'0'),String(now.getDate()).padStart(2,'0')].join('-')
}

/** 下载本机副本原件。name 为文件名，file 为本机二进制数据；无返回值，浏览器限制下载时不改变原件。 */
function download(name: string, file: Blob): void {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(file)
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 10000)
}

type Draft = {
  note?: Note
  kind: 'edit_note' | 'create_note' | 'capture_flash'
  title: string
  content: string
  tags: string
  files: StagedFile[]
}
const button = 'ui-btn ui-btn-sm'
const input = 'w-full rounded-md border border-hairline-soft bg-canvas px-3 py-2 text-sm text-ink'
const empty: Draft = { kind:'create_note', title:'', content:'', tags:'', files:[] }

/** 离线编辑组件无参数，返回本地搜索、编辑与队列视图。读写故障在当前界面展示，保留未确认输入。 */
export function OfflineNotebook() {
  const [scope] = useState(offlineScope)
  const [locked,setLocked] = useState(!scope)
  const [pages,setPages] = useState<CachedPage[]>([])
  const [inbox,setInbox] = useState<CaptureItem[]>([])
  const [ops,setOps] = useState<OfflineOp[]>([])
  const [last,setLast] = useState(0)
  const [search,setSearch] = useState('')
  const [draft,setDraft] = useState<Draft>(empty)
  const [dirty,setDirty] = useState(false)
  const [busy,setBusy] = useState(false)
  const [message,setMessage] = useState('')

  /** 重新读取同一身份的页面、收件箱和回执，无参数，返回完成信号。身份变化时卸载编辑界面。 */
  const refresh = useCallback(async () => {
    if (!scope || scope !== offlineScope()) {
      setLocked(true)
      setPages([])
      setInbox([])
      setOps([])
      setDraft(empty)
      return
    }
    try {
      const [rows, items, pending, receipt] = await Promise.all([cachedPages(scope), cachedInbox(), listOfflineOps(scope), lastReceipt()])
      if (scope !== offlineScope()) return
      setPages(rows)
      setInbox(items)
      setOps(pending)
      setLast(receipt)
    } catch (e: any) {
      setMessage(e.message)
    }
  },[scope])
  useEffect(() => {
    void refresh()
    window.addEventListener(identityChanged,refresh)
    window.addEventListener(queueChanged,refresh)
    window.addEventListener('focus',refresh)
    return () => {
      window.removeEventListener(identityChanged,refresh)
      window.removeEventListener(queueChanged,refresh)
      window.removeEventListener('focus',refresh)
    }
  },[refresh])

  const pendingIds = ops.filter(op => op.status === 'queued').map(op => op.opId).join(',')
  useEffect(() => {
    // 服务进程重启不一定触发网络事件。仅有待交记录时做有限次数探测，失败后保留手工入口。
    if (locked || !pendingIds) return
    let attempts = 0
    const retry = setInterval(() => {
      if (++attempts >= 5) clearInterval(retry)
      if (navigator.onLine && scope === offlineScope()) void flushOfflineOps(false).catch(() => {})
    },15000)
    return () => clearInterval(retry)
  }, [pendingIds,scope,locked])

  useEffect(() => {
    if (!dirty) return
    /** e 为浏览器离开事件，无返回值。输入尚未入队时请求原生确认，防止静默丢失。 */
    const protect = (e: BeforeUnloadEvent) => { e.preventDefault(); e.returnValue = true }
    window.addEventListener('beforeunload',protect)
    return () => window.removeEventListener('beforeunload',protect)
  },[dirty])

  /** 安全执行任务 fn。返回完成信号，失败时保留编辑内容和错误原因，避免误报提交成功。 */
  const run = async (fn: () => Promise<string>) => {
    if (busy) return
    setBusy(true)
    try {
      setMessage(await fn())
      await refresh()
    } catch (e: any) {
      setMessage(e.message || '本机操作失败，请检查可用空间')
    } finally {
      setBusy(false)
    }
  }

  /** 切换到 next 草稿前校验未保存输入，无返回值。用户取消时不切换。 */
  const open = (next: Draft) => {
    if (dirty && !confirm('还有未暂存的内容，确定放弃这些修改？')) return
    setDraft(next)
    setDirty(false)
    setMessage('')
  }

  /** 按 note 打开普通页，优先恢复队列中最新的同页内容。无返回值，未保存输入由 open 提示。 */
  const edit = (note: Note) => {
    const pending = [...ops].reverse().find(o => o.kind === 'edit_note' && o.payload.note_id === note.id)
    const p = pending?.payload
    open({ kind:'edit_note', note, title:String(p?.title ?? note.title), content:String(p?.content ?? note.content),
      tags:((p?.tags as string[]) || note.tags || []).join(', '), files:pending?.files || [] })
  }

  /** patch 为增量编辑字段，返回空值，不在每个按键时创建补交操作。 */
  const change = (patch: Partial<Draft>) => {
    setDirty(true)
    setDraft({ ...draft,...patch })
  }

  /** 生成稳定操作编号并将本次正文、标签与原件一起提交本机事务。无参数，返回回执消息，失败保留输入。 */
  const save = async () => {
    if (draft.kind === 'capture_flash' && !draft.content.trim()) throw new Error('请先输入闪记正文')
    const id = offlineID()
    const payload = draft.kind === 'capture_flash'
      ? { capture_id:id, mode:'flash', source:'flash', captured_date:localDate(), content:draft.content }
      : { title:draft.title.trim(), content:draft.content, tags:draft.tags.split(/[,，\n]/).map(t => t.trim()).filter(Boolean),
          note_id:draft.note?.id, base_updated_at:draft.note?.updated_at }
    await enqueueOfflineOp(draft.kind, payload, id, draft.files)
    setDraft(empty)
    setDirty(false)
    return '已保存在本机，等待联网补交'
  }

  /** 接收 file 文件并生成本机引用，返回空值。文件过大时明确拒绝，避免补交时才发现服务端限制。 */
  const attach = (file: File) => {
    if (file.size === 0 || file.size > 100 * 1024 * 1024) return setMessage('附件不能为空，单个文件最大 100 MB')
    const id = offlineID()
    const name = file.name.replace(/[\[\]\r\n]/g,'_')
    change({ files:[...draft.files,{ id,file }], content:draft.content + '\n[' + name + '](notes-local:' + id + ')\n' })
  }

  if (locked) return <main className="p-6">离线工作区已锁定，<a href="/#notes">联网登录原工作区</a> 后可恢复。</main>
  const query = search.trim().toLowerCase()
  const filtered = pages.filter(({note:n}) => [n.title,n.content,...(n.tags || [])].join('\n').toLowerCase().includes(query))
  const selected = pages.find(p => p.note.id === draft.note?.id)
  return (
    <main className="h-dvh overflow-auto bg-canvas text-ink" data-notes-offline="">
      <div className="mx-auto max-w-6xl space-y-4 p-4 sm:p-6">
        <header className="flex flex-wrap items-center justify-between gap-2">
          <h1 className="text-lg font-semibold">离线笔记</h1>
          <div className="flex flex-wrap gap-2">
            <button className={button} disabled={busy} onClick={() => open(empty)}>新建笔记</button>
            <button className={button} disabled={busy} onClick={() => open({ ...empty,kind:'capture_flash' })}>每日闪记</button>
            <button className={button} disabled={busy} onClick={() => void run(async () => {
              const result = await flushOfflineOps()
              return '服务器已保存 ' + result.succeeded + ' 项，还有 ' + result.remaining + ' 项待处理'
            })}>立即补交</button>
            <a className={button} href="/#notes">返回工作台</a>
          </div>
        </header>
        <p className="text-xs text-muted">本机待交 {ops.length} 项 · {last ? '服务器最近保存于 ' + new Date(last).toLocaleString() : '暂无服务器回执'} · 跨端同步状态请在工作台查看</p>
        <p className="text-xs text-muted">只展示已缓存的普通笔记。离线时不能发布或调用 AI，重连不会向外部发送。清除站点数据会丢失未交内容。</p>
        {message && <div role="status" className="rounded-md border border-hairline-soft bg-surface p-2 text-sm">{message}</div>}
        <div className="grid gap-4 md:grid-cols-[16rem_1fr]">
          <aside className="min-w-0 space-y-3">
            <input className={input} placeholder="在离线范围搜索" value={search} onChange={e => setSearch(e.target.value)} />
            <p className="text-xs text-muted">匹配 {filtered.length} / {pages.length} 篇本机副本</p>
            <div className="max-h-56 overflow-auto md:max-h-96">
              {filtered.map(({ note }) => <button key={note.id} disabled={busy} className="block w-full truncate rounded p-2 text-left text-sm hover:bg-surface-strong" onClick={() => edit(note)}>
                {note.pinned ? '★ ' : ''}{note.title || '无标题'}
              </button>)}
            </div>
            <h2 className="text-sm font-medium">收件箱</h2>
            {inbox.filter(item => !ops.some(op => op.kind === 'organize_capture' && op.payload.capture_id === item.id)).map(item =>
              <div key={item.id} className="space-y-1 rounded-md bg-surface p-2 text-xs">
                <p className="line-clamp-3">{item.snippet || item.note_title || '未命名捕获'}</p>
                {(['done','archive'] as const).map(kind => <button className={button} key={kind} disabled={busy} onClick={() => void run(async () => {
                  await enqueueOfflineOp('organize_capture',{ capture_id:item.id, action_kind:kind, reopen_epoch:item.reopen_epoch })
                  return '整理操作已保存在本机'
                })}>{kind === 'done' ? '已整理' : '归档'}</button>)}
              </div>)}
          </aside>
          <section className="min-w-0 space-y-3">
            <h2 className="text-sm font-medium">{draft.kind === 'edit_note' ? '编辑普通笔记' : draft.kind === 'capture_flash' ? '每日闪记 · ' + localDate() : '新建普通笔记'}</h2>
            <fieldset className="min-w-0 space-y-3" disabled={busy}>
              {draft.kind !== 'capture_flash' && <>
                <input className={input} placeholder="标题" value={draft.title} onChange={e => change({ title:e.target.value })} />
                <input className={input} placeholder="标签，用逗号分隔" value={draft.tags} onChange={e => change({ tags:e.target.value })} />
              </>}
              <textarea className={input + ' min-h-72 font-mono leading-relaxed'} placeholder="Markdown 正文" value={draft.content} onChange={e => change({content:e.target.value})} />
              <div className="flex flex-wrap gap-2">
                <button className={button + ' ui-btn-primary'} disabled={!dirty} onClick={() => void run(save)}>保存到本机</button>
                {draft.kind !== 'capture_flash' && <label className={button + ' cursor-pointer'}>暂存附件
                  <input type="file" className="hidden" onChange={e => { const f = e.target.files?.[0]; if (f) attach(f); e.target.value = '' }} />
                </label>}
                {selected && Object.entries(selected.files).map(([url,file]) => <button className={button} key={url} onClick={() => download(url.split('/').pop() || '附件',file)}>下载 {url.split('/').pop()}</button>)}
              </div>
            </fieldset>
            {ops.map(op => <details key={op.opId} className="rounded-md border border-hairline-soft p-2 text-xs">
              <summary className="cursor-pointer break-words">#{op.sequence} {String(op.payload.title || ({ create_note:'新建',edit_note:'编辑',capture_flash:'闪记',organize_capture:'整理收件箱' })[op.kind])} · {op.lastError || '等待补交'}</summary>
              <pre className="my-2 max-h-56 overflow-auto whitespace-pre-wrap break-words">{String(op.payload.content || op.payload.action_kind || '')}</pre>
              {op.files.map(f => <button className={button} key={f.id} onClick={() => download(f.file.name,f.file)}>{f.file.name}</button>)}
              {op.status === 'conflict' && op.kind === 'edit_note' && <button className={button} disabled={busy} onClick={() => void run(async () => {
                await preserveConflict(op)
                return '最新本地编辑将另存为副本，原页面保持不变'
              })}>将该页最新编辑另存为副本</button>}
            </details>)}
          </section>
        </div>
      </div>
    </main>
  )
}
