import { useEffect, useMemo, useRef, useState } from 'react'
import { Check, Download, Loader2, Plus, RefreshCw, Sparkles, Trash2, Upload } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { formatTime } from '../../api'
import { feedTitle, pushSlug, rssApi, type CatalogItem, type Feed, type FullTextMode, type QiaomuSource } from './api'
import { PushFeedAccess } from './PushFeed'
import { VideoSearchPanel } from './VideoSearchPanel'

type Tab = 'url' | 'video' | 'discover' | 'qiaomu' | 'push' | 'opml'

function FolderInput({ value, onChange, folders }: { value: string; onChange: (v: string) => void; folders: string[] }) {
  return (
    <>
      <input className="ui-input" value={value} onChange={(e) => onChange(e.target.value)} list="rss-folders" placeholder="不分组" maxLength={60} />
      <datalist id="rss-folders">
        {folders.map((f) => (
          <option key={f} value={f} />
        ))}
      </datalist>
    </>
  )
}

function SubscribeButton({ done, onClick }: { done: boolean; onClick: () => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  if (done)
    return (
      <span className="inline-flex h-7 shrink-0 items-center gap-1 px-2 text-[12px] text-tone-ok">
        <Check className="h-3.5 w-3.5" /> 已订阅
      </span>
    )
  return (
    <button
      type="button"
      className="ui-btn h-7 shrink-0 px-2.5 text-[12px]"
      disabled={busy}
      onClick={async () => {
        setBusy(true)
        try {
          await onClick()
        } finally {
          setBusy(false)
        }
      }}
    >
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
      订阅
    </button>
  )
}

/** Add subscriptions: by address, by searching YouTube, from the bundled catalogue, from the Qiaomu channels or OPML. */
export function SubscribeDialog({
  folders,
  onClose,
  onAdded,
  onVideoAdded,
}: {
  folders: string[]
  onClose: () => void
  onAdded: (f?: Feed) => void
  onVideoAdded?: (articleId: string) => void
}) {
  const { notify } = useShell()
  const [tab, setTab] = useState<Tab>('url')
  const [url, setUrl] = useState('')
  const [folder, setFolder] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  // catalogue
  const [q, setQ] = useState('')
  const [tag, setTag] = useState('')
  const [cat, setCat] = useState<{ items: CatalogItem[]; total: number; tags: { tag: string; count: number }[] } | null>(null)
  const [added, setAdded] = useState<Record<string, boolean>>({})
  useEffect(() => {
    if (tab !== 'discover') return
    const t = setTimeout(() => rssApi.discover(q, tag).then(setCat, (e) => notify('读取目录失败：' + e.message, true)), 200)
    return () => clearTimeout(t)
  }, [tab, q, tag, notify])

  // qiaomu
  const [sources, setSources] = useState<QiaomuSource[] | null>(null)
  const [srcErr, setSrcErr] = useState('')
  const [srcQ, setSrcQ] = useState('')
  const [srcCat, setSrcCat] = useState('')
  useEffect(() => {
    if (tab !== 'qiaomu' || sources) return
    rssApi.qiaomuSources().then(setSources, (e) => setSrcErr(e.message))
  }, [tab, sources])
  const shownSources = useMemo(() => {
    const k = srcQ.trim().toLowerCase()
    return (sources || []).filter((s) => (!srcCat || s.category === srcCat) && (!k || (s.name + ' ' + s.description + ' ' + s.id).toLowerCase().includes(k)))
  }, [sources, srcQ, srcCat])

  // push feed
  const [pushName, setPushName] = useState('')
  const [slug, setSlug] = useState('')
  const [pushed, setPushed] = useState<Feed | null>(null)
  const slugOk = /^[a-z0-9][a-z0-9_-]{0,47}$/.test(slug)
  const createPush = async () => {
    setBusy(true)
    setErr('')
    try {
      const f = await rssApi.subscribe({ kind: 'push', url: slug, title: pushName.trim(), folder })
      notify('已创建推送源：' + feedTitle(f))
      setPushed(f)
      onAdded(f)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  // opml
  const fileRef = useRef<HTMLInputElement | null>(null)
  const [opmlResult, setOpmlResult] = useState('')

  const addOne = async (body: Parameters<typeof rssApi.subscribe>[0], key: string) => {
    try {
      const f = await rssApi.subscribe(body)
      setAdded((m) => ({ ...m, [key]: true }))
      notify('已订阅：' + feedTitle(f))
      onAdded(f)
    } catch (e: any) {
      if (e.status === 409) setAdded((m) => ({ ...m, [key]: true }))
      notify('订阅失败：' + e.message, true)
    }
  }

  const submitUrl = async () => {
    setBusy(true)
    setErr('')
    try {
      const f = await rssApi.subscribe({ url: url.trim(), folder })
      notify('已订阅：' + feedTitle(f))
      onAdded(f)
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const importFile = async (file: File) => {
    setBusy(true)
    setOpmlResult('')
    try {
      const r = await rssApi.importOPML(await file.text())
      setOpmlResult(`新增 ${r.added} 个订阅${r.skipped ? `，跳过已订阅的 ${r.skipped} 个` : ''}${r.errors?.length ? `；失败：${r.errors.join('；')}` : ''}。新订阅会在后台陆续抓取。`)
      onAdded()
    } catch (e: any) {
      setOpmlResult('导入失败：' + e.message)
    } finally {
      setBusy(false)
    }
  }

  const tabs: [Tab, string][] = [
    ['url', '输入地址'],
    ['video', '搜视频 / 频道'],
    ['discover', '发现'],
    ['qiaomu', '乔木精选'],
    ['push', '推送源'],
    ['opml', 'OPML'],
  ]
  const srcCats = [...new Set((sources || []).map((s) => s.category).filter(Boolean))]
  const CAT_LABEL: Record<string, string> = { article: '文章', podcast: '播客', news: '新闻', community: '社区' }

  return (
    <Dialog
      title="添加订阅"
      wide
      onClose={onClose}
      footer={
        tab === 'url' ? (
          <>
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !url.trim()} onClick={submitUrl}>
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              订阅
            </button>
          </>
        ) : tab === 'push' && !pushed ? (
          <>
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !slugOk} onClick={createPush}>
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              创建
            </button>
          </>
        ) : (
          <button type="button" className="ui-btn" onClick={onClose}>
            完成
          </button>
        )
      }
    >
      <div className="no-scrollbar -mt-2 flex gap-1 overflow-x-auto border-b border-hairline" role="tablist">
        {tabs.map(([id, label]) => (
          <button
            key={id}
            type="button"
            role="tab"
            aria-selected={tab === id}
            onClick={() => setTab(id)}
            className={`-mb-px shrink-0 whitespace-nowrap border-b-2 px-3 py-2 text-[13px] ${tab === id ? 'border-primary font-medium text-ink' : 'border-transparent text-muted hover:text-ink'}`}
          >
            {label}
          </button>
        ))}
      </div>

      {tab === 'url' && (
        <>
          <Field
            label="订阅地址、网站或视频频道地址"
            hint="支持 RSS / Atom、网站首页、YouTube 频道（如 youtube.com/@handle、/channel/UC...、播放列表）。"
          >
            <input
              className="ui-input"
              autoFocus
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && url.trim() && submitUrl()}
              placeholder="https://www.youtube.com/@Fireship 或 https://www.ruanyifeng.com/blog/"
            />
          </Field>
          <Field label="分组">
            <FolderInput value={folder} onChange={setFolder} folders={folders} />
          </Field>
          {err && <div className="rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">{err}</div>}
        </>
      )}

      {tab === 'push' &&
        (pushed ? (
          <PushFeedAccess slug={pushSlug(pushed)} title={feedTitle(pushed)} />
        ) : (
          <>
            <p className="text-[12px] text-muted">
              推送源不抓取网址，而是由外部程序（如 AI 每日要闻、脚本、爬虫）通过接口把文章写进来。创建后生成接入令牌交给程序使用；文章和正文会随阅读模块同步到其他设备。
            </p>
            <Field label="名称">
              <input className="ui-input" autoFocus value={pushName} onChange={(e) => setPushName(e.target.value)} placeholder="AI 每日要闻" maxLength={300} />
            </Field>
            <Field label="标识" hint="出现在接口地址里，创建后不能修改。只能用小写字母、数字、- 和 _。">
              <input
                className="ui-input font-mono"
                value={slug}
                onChange={(e) => setSlug(e.target.value.toLowerCase().replace(/\s+/g, '-'))}
                onKeyDown={(e) => e.key === 'Enter' && slugOk && createPush()}
                placeholder="ai-daily"
                maxLength={48}
              />
            </Field>
            <Field label="分组">
              <FolderInput value={folder} onChange={setFolder} folders={folders} />
            </Field>
            {err && <div className="rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">{err}</div>}
          </>
        ))}

      {tab === 'video' && (
        <VideoSearchPanel
          folders={folders}
          defaultType="channel"
          onSubscribed={(f) => onAdded(f)}
          onVideoAdded={(aid) => {
            onVideoAdded?.(aid)
            onClose()
          }}
        />
      )}

      {tab === 'discover' && (
        <div className="space-y-3">
          <input className="ui-input" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索博客、播客名称或地址" />
          <div className="flex flex-wrap gap-1.5">
            {[{ tag: '', count: 0 }, ...(cat?.tags || []).slice(0, 24)].map((t) => (
              <button
                key={t.tag || 'all'}
                type="button"
                onClick={() => setTag(t.tag)}
                className={`rounded-full border px-2.5 py-0.5 text-[12px] ${tag === t.tag ? 'border-primary bg-primary-soft text-primary-ink' : 'border-hairline text-muted hover:text-ink'}`}
              >
                {t.tag || '全部'}
                {t.tag && <span className="ml-1 text-muted-soft">{t.count}</span>}
              </button>
            ))}
          </div>
          <div className="text-[12px] text-muted">
            共 {cat?.total ?? '…'} 个{cat && cat.total > cat.items.length ? `，显示前 ${cat.items.length} 个` : ''}。包含中文独立博客、播客与 YouTube 技术视频频道。
          </div>
          <ul className="divide-y divide-hairline-soft rounded-md border border-hairline">
            {(cat?.items || []).map((it) => (
              <li key={it.url} className="flex items-center gap-3 px-3 py-2">
                <div className="min-w-0 flex-1">
                  <div className="truncate text-[13px] font-medium text-ink">{it.name}</div>
                  <div className="truncate text-[11px] text-muted-soft">
                    {it.kind === 'podcast' ? '播客' : it.kind === 'youtube' ? `YouTube · ${it.tags.join(' · ')}` : it.tags.join(' · ')} · {it.url}
                  </div>
                </div>
                <SubscribeButton
                  done={it.subscribed || !!added[it.url]}
                  onClick={() =>
                    addOne(
                      {
                        url: it.url,
                        kind: it.kind === 'youtube' ? 'youtube' : undefined,
                        title: it.name,
                        folder: it.kind === 'podcast' ? '播客' : it.kind === 'youtube' ? '技术视频' : '',
                      },
                      it.url,
                    )
                  }
                />
              </li>
            ))}
          </ul>
        </div>
      )}

      {tab === 'qiaomu' && (
        <div className="space-y-3">
          <p className="text-[12px] leading-relaxed text-muted">
            乔木精选读取 <span className="font-mono">rss.qiaomu.ai</span> 的公开接口：海外优质博客、通讯与播客，很多文章带现成的中文改写或译文，阅读时可以切换。
          </p>
          <div className="flex gap-2">
            <input className="ui-input" value={srcQ} onChange={(e) => setSrcQ(e.target.value)} placeholder="搜索频道" />
            <select className="ui-select w-32" value={srcCat} onChange={(e) => setSrcCat(e.target.value)}>
              <option value="">全部类型</option>
              {srcCats.map((c) => (
                <option key={c} value={c}>
                  {CAT_LABEL[c] || c}
                </option>
              ))}
            </select>
          </div>
          {srcErr ? (
            <div className="rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">读取乔木频道失败：{srcErr}</div>
          ) : !sources ? (
            <div className="flex justify-center py-8">
              <Loader2 className="h-5 w-5 animate-spin text-muted" />
            </div>
          ) : (
            <ul className="divide-y divide-hairline-soft rounded-md border border-hairline">
              {shownSources.map((s) => (
                <li key={s.id} className="flex items-center gap-3 px-3 py-2">
                  <Sparkles className="h-4 w-4 shrink-0 text-tone-warn" strokeWidth={1.8} />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium text-ink">{s.name}</div>
                    {s.description && <div className="truncate text-[11px] text-muted-soft">{s.description}</div>}
                  </div>
                  <SubscribeButton done={s.subscribed || !!added['q:' + s.id]} onClick={() => addOne({ kind: 'qiaomu', url: s.id }, 'q:' + s.id)} />
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {tab === 'opml' && (
        <div className="space-y-4">
          <div className="rounded-md border border-hairline p-4">
            <div className="text-[13px] font-medium text-ink">导入</div>
            <p className="mt-1 text-[12px] text-muted">从 Feedly、Inoreader、NetNewsWire 等阅读器导出的 .opml 文件；文件里的分组会保留。</p>
            <input ref={fileRef} type="file" accept=".opml,.xml,text/xml,application/xml" className="hidden" onChange={(e) => e.target.files?.[0] && importFile(e.target.files[0])} />
            <button type="button" className="ui-btn mt-3" disabled={busy} onClick={() => fileRef.current?.click()}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
              选择 OPML 文件
            </button>
            {opmlResult && <p className="mt-2 text-[12px] text-body">{opmlResult}</p>}
          </div>
          <div className="rounded-md border border-hairline p-4">
            <div className="text-[13px] font-medium text-ink">导出</div>
            <p className="mt-1 text-[12px] text-muted">导出所有 RSS 订阅（乔木精选频道没有通用订阅地址，不包含在内）。</p>
            <a className="ui-btn mt-3" href="/api/rss/opml" download>
              <Download className="h-3.5 w-3.5" /> 下载 OPML
            </a>
          </div>
        </div>
      )}
    </Dialog>
  )
}

const FULL_TEXT_OPTIONS: { value: FullTextMode; label: string; hint: string }[] = [
  { value: 'auto', label: '自动', hint: '订阅源只给摘要时，打开文章会去原网页提取全文' },
  { value: 'always', label: '总是提取', hint: '总是从原网页提取正文（订阅源的正文不完整时用）' },
  { value: 'never', label: '不提取', hint: '只显示订阅源提供的内容' },
]

/** Subscriptions whose last fetch failed: why, try again, or unsubscribe several at once. */
export function FailedFeedsDialog({ feeds, onClose, onChanged }: { feeds: Feed[]; onClose: () => void; onChanged: () => void }) {
  const { notify, confirm } = useShell()
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState('')
  const chosen = feeds.filter((f) => picked.has(f.id))
  const retry = async (list: Feed[]) => {
    setBusy(list.length === 1 ? list[0].id : 'all')
    let ok = 0
    for (const f of list) await rssApi.refresh(f.id).then((r) => void (r.failed || ok++), () => {})
    setBusy('')
    notify(ok === list.length ? '已恢复正常' : `${ok} 个恢复正常，${list.length - ok} 个仍然失败`, ok < list.length)
    onChanged()
  }
  const remove = () =>
    confirm({
      title: `取消订阅选中的 ${chosen.length} 个来源？`,
      description: '它们的文章会一起删除，包括收藏的文章，其他设备也会同步取消订阅。',
      impactItems: chosen.slice(0, 8).map(feedTitle),
      confirmLabel: '取消订阅',
      danger: true,
      onConfirm: async () => {
        let failed = 0
        for (const f of chosen) await rssApi.removeFeed(f.id).catch(() => void failed++)
        notify(failed ? `${failed} 个取消失败` : '已取消订阅', failed > 0)
        setPicked(new Set())
        onChanged()
      },
    })
  return (
    <Dialog
      title="抓取失败的订阅"
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn ui-btn-danger mr-auto" disabled={!chosen.length || !!busy} onClick={remove}>
            <Trash2 className="h-3.5 w-3.5" /> 取消订阅{chosen.length ? ` (${chosen.length})` : ''}
          </button>
          <button type="button" className="ui-btn" onClick={onClose}>
            关闭
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!feeds.length || !!busy} onClick={() => void retry(chosen.length ? chosen : feeds)}>
            <RefreshCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin' : ''}`} /> {chosen.length ? '重试选中' : '全部重试'}
          </button>
        </>
      }
    >
      {feeds.length === 0 ? (
        <p className="py-6 text-center text-[13px] text-muted">没有抓取失败的订阅了。</p>
      ) : (
        <ul className="divide-y divide-hairline-soft rounded-md border border-hairline">
          {feeds.map((f) => (
            <li key={f.id}>
              <label className="flex cursor-pointer items-start gap-2.5 px-3 py-2.5 hover:bg-surface">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={picked.has(f.id)}
                  onChange={() =>
                    setPicked((p) => {
                      const n = new Set(p)
                      if (!n.delete(f.id)) n.add(f.id)
                      return n
                    })
                  }
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-[13px] text-ink">{feedTitle(f)}</span>
                  <span className="block truncate font-mono text-[11px] text-muted-soft">{f.url}</span>
                  <span className="mt-0.5 block break-words text-[12px] text-tone-error">
                    连续失败 {f.error_count} 次：{f.last_error}
                  </span>
                </span>
                {busy === f.id && <Loader2 className="mt-1 h-3.5 w-3.5 animate-spin text-muted" />}
              </label>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}

/** Feed settings: title, folder, full-text strategy; refresh and unsubscribe. */
export function FeedDialog({ feed, folders, onClose, onChanged, onRemoved }: { feed: Feed; folders: string[]; onClose: () => void; onChanged: () => void; onRemoved: () => void }) {
  const { notify, confirm } = useShell()
  const [title, setTitle] = useState(feed.title)
  const [folder, setFolder] = useState(feed.folder)
  const [mode, setMode] = useState<FullTextMode>(feed.full_text)
  const [busy, setBusy] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const isPush = feed.kind === 'push'
  const save = async () => {
    setBusy(true)
    try {
      await rssApi.updateFeed(feed.id, { title, folder, full_text: mode })
      notify('已保存')
      onChanged()
      onClose()
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const refresh = async () => {
    setRefreshing(true)
    try {
      const r = await rssApi.refresh(feed.id)
      notify(r.failed ? '刷新失败，详见错误信息' : `已刷新，新文章 ${r.added} 篇`, r.failed > 0)
      onChanged()
    } finally {
      setRefreshing(false)
    }
  }
  const backfill = async () => {
    setRefreshing(true)
    try {
      const r = await rssApi.backfill(feed.id)
      notify(r.failed ? '补抓失败，详见错误信息' : r.added ? `补抓到 ${r.added} 篇文章` : '没有更多可补抓的文章', r.failed > 0)
      onChanged()
    } catch (e: any) {
      notify('补抓失败：' + e.message, true)
    } finally {
      setRefreshing(false)
    }
  }
  const remove = () =>
    confirm({
      title: `${isPush ? '删除推送源' : '取消订阅'}「${feedTitle(feed)}」？`,
      description: isPush
        ? `它的 ${feed.total} 篇文章会一起删除（其他设备也会删除），推送过来的正文无法恢复。令牌需要另外撤销。`
        : `它的 ${feed.total} 篇文章会一起删除，包括收藏的文章。可以之后重新订阅，但阅读状态不会恢复。`,
      confirmLabel: '取消订阅',
      danger: true,
      onConfirm: async () => {
        try {
          await rssApi.removeFeed(feed.id)
          notify('已取消订阅')
          onRemoved()
          onClose()
        } catch (e: any) {
          notify('操作失败：' + e.message, true)
        }
      },
    })

  return (
    <Dialog
      title={isPush ? '推送源设置' : '订阅设置'}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn ui-btn-danger mr-auto" onClick={remove}>
            <Trash2 className="h-3.5 w-3.5" /> {isPush ? '删除推送源' : '取消订阅'}
          </button>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={busy}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <Field label="名称">
        <input className="ui-input" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={300} />
      </Field>
      <Field label="分组">
        <FolderInput value={folder} onChange={setFolder} folders={folders} />
      </Field>
      {isPush ? (
        <PushFeedAccess slug={pushSlug(feed)} title={feedTitle(feed)} />
      ) : (
      <Field label="全文" hint={FULL_TEXT_OPTIONS.find((o) => o.value === mode)?.hint}>
        <select className="ui-select" value={mode} onChange={(e) => setMode(e.target.value as FullTextMode)}>
          {FULL_TEXT_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </Field>
      )}
      {isPush ? (
        <div className="rounded-md bg-surface px-3 py-2.5 text-[12px] text-muted">
          推送源 <span className="font-mono text-body">{pushSlug(feed)}</span> · {feed.total} 篇，{feed.unread} 篇未读
        </div>
      ) : (
      <div className="space-y-1 rounded-md bg-surface px-3 py-2.5 text-[12px] text-muted">
        <div className="break-all">
          {feed.kind === 'qiaomu' ? '乔木频道：' : '地址：'}
          <span className="font-mono text-body">{feed.url}</span>
        </div>
        {feed.site_url && (
          <div className="break-all">
            网站：
            <a href={feed.site_url} target="_blank" rel="noopener noreferrer" className="text-primary hover:underline">
              {feed.site_url}
            </a>
          </div>
        )}
        <div className="flex items-center justify-between gap-2">
          <span>
            上次抓取：{feed.last_fetched_at ? formatTime(feed.last_fetched_at) : '尚未抓取'} · {feed.total} 篇，{feed.unread} 篇未读
          </span>
          <button type="button" className="inline-flex items-center gap-1 text-primary hover:underline" onClick={refresh} disabled={refreshing}>
            <RefreshCw className={`h-3 w-3 ${refreshing ? 'animate-spin' : ''}`} /> 立即刷新
          </button>
        </div>
        <div className="flex items-center justify-between gap-2">
          <span>默认只收录保留天数以内发布的文章。</span>
          <button type="button" className="shrink-0 text-primary hover:underline disabled:opacity-50" onClick={backfill} disabled={refreshing} title="不受保留天数限制，收录订阅里最新的 20 篇">
            补抓历史文章
          </button>
        </div>
        {feed.last_error && <div className="text-tone-error">抓取失败（连续 {feed.error_count} 次）：{feed.last_error}</div>}
      </div>
      )}
    </Dialog>
  )
}

/** Rename a folder or dissolve it (feeds move to the top level). */
export function FolderDialog({ folder, onClose, onChanged }: { folder: string; onClose: () => void; onChanged: (to: string) => void }) {
  const { notify } = useShell()
  const [name, setName] = useState(folder)
  const [busy, setBusy] = useState(false)
  const run = async (to: string) => {
    setBusy(true)
    try {
      await rssApi.renameFolder(folder, to)
      notify(to ? '已重命名' : '已取消分组')
      onChanged(to)
      onClose()
    } catch (e: any) {
      notify('操作失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={`分组「${folder}」`}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn mr-auto" disabled={busy} onClick={() => run('')}>
            取消分组
          </button>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !name.trim() || name.trim() === folder} onClick={() => run(name.trim())}>
            重命名
          </button>
        </>
      }
    >
      <Field label="分组名称" hint="取消分组时，里面的订阅移到顶层，不会被删除。">
        <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} autoFocus />
      </Field>
    </Dialog>
  )
}

/** Reader settings: refresh interval, retention, appearance, Qiaomu service address. */
