import { useEffect, useRef, useState } from 'react'
import { ArrowUpRight, CheckSquare, Copy, Loader2, MessageSquare, NotebookPen, RefreshCw, Sparkles } from 'lucide-react'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { Drawer } from '../../ui/forms'
import { Card, Pill, Tag } from '../../ui/kit'
import { CollectButton } from '../collect/Button'
import { agoUnix, discussionOf, fmtHeat, hotApi, sourceLabel, webUrl, type HotCluster } from './api'
import { SparkSVG } from './SparkSVG'

/** One AI answer: cached text, or streamed on request. Closing the drawer stops it. */
function useAnswer(onError: (msg: string) => void) {
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const ctl = useRef<AbortController | null>(null)
  useEffect(() => () => ctl.current?.abort(), [])
  const run = async (stream: (onDelta: (t: string) => void, signal: AbortSignal) => Promise<unknown>) => {
    ctl.current?.abort()
    const c = new AbortController()
    ctl.current = c
    const before = text
    let acc = ''
    setBusy(true)
    try {
      await stream((d) => {
        acc += d
        if (!c.signal.aborted) setText(acc)
      }, c.signal)
    } catch (e: any) {
      if (c.signal.aborted) return
      setText(before)
      onError(e.message)
    } finally {
      if (ctl.current === c) setBusy(false)
    }
  }
  return { text, setText, busy, run }
}

interface Props {
  id: string
  /** Shown while the details load. */
  initial?: HotCluster
  onClose: () => void
  onSeen?: (id: string) => void
}

/** Details of one topic. Mount it with key={id}, so every topic starts clean. */
export function ClusterDetailDrawer({ id, initial, onClose, onSeen }: Props) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [cluster, setCluster] = useState<HotCluster | null>(initial || null)
  const [error, setError] = useState('')
  const why = useAnswer((m) => notify(`AI 解读失败：${m}`, true))
  const comments = useAnswer((m) => notify(`评论总结失败：${m}`, true))
  const [busyAction, setBusyAction] = useState('')
  const [cardsOpen, setCardsOpen] = useState(false)
  const seenCb = useRef(onSeen)
  seenCb.current = onSeen

  useEffect(() => {
    let alive = true
    hotApi.markSeen([id]).then(
      () => seenCb.current?.(id),
      () => {},
    )
    hotApi.cluster(id).then(
      (res) => {
        if (!alive) return
        setCluster(res.cluster)
        // An answer already being streamed is newer than the cached one.
        if (res.why) why.setText((t) => t || res.why!.content)
        if (res.comments) comments.setText((t) => t || res.comments!.content)
      },
      (e) => alive && setError(e.message),
    )
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  if (!cluster) {
    return (
      <Drawer title={error ? '无法打开热点' : '正在加载…'} onClose={onClose}>
        {error ? <p className="text-body">{error}</p> : <div className="ui-skeleton h-40 rounded-xl" />}
      </Drawer>
    )
  }

  const url = webUrl(cluster.url)
  const platforms = cluster.platforms.map(sourceLabel)

  const act = async (name: string, label: string, fn: () => Promise<void>) => {
    setBusyAction(name)
    try {
      await fn()
    } catch (e: any) {
      notify(`${label}失败：${e.message}`, true)
    } finally {
      setBusyAction('')
    }
  }
  const saveNote = () =>
    act('note', '存为笔记', async () => {
      const n = await hotApi.toNote({ title: cluster.title, url: cluster.url, desc: cluster.desc, why: why.text, comments: comments.text, platforms })
      notify(`已存为笔记「${n.title}」`, { link: { module: 'notes', tab: n.id }, actionLabel: '打开笔记' })
    })
  const saveTodo = () =>
    act('todo', '加入待办', async () => {
      await hotApi.toTodo({ title: cluster.title, url: cluster.url })
      notify('已加入日程待办（稍后读）')
    })

  return (
    <>
      <Drawer
        title={cluster.title}
        description={
          <>
            {platforms.map((p) => (
              <Tag key={p}>{p}</Tag>
            ))}
            {cluster.rising && <Pill tone="error">上升 {cluster.rank_delta > 0 ? `↑${cluster.rank_delta}` : ''}</Pill>}
            {cluster.is_new && <Pill tone="ok">新上榜</Pill>}
            {cluster.persistent && <Pill tone="warn">持续霸榜</Pill>}
            {cluster.off_list && <Pill>已下榜 · {agoUnix(cluster.last_seen)}</Pill>}
          </>
        }
        onClose={onClose}
        footer={
          <>
            <div className="flex flex-wrap items-center gap-1.5">
              {enabled('notes') && (
                <button type="button" disabled={busyAction === 'note' || why.busy || comments.busy} onClick={saveNote} className="ui-btn ui-btn-sm">
                  {busyAction === 'note' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <NotebookPen className="h-3.5 w-3.5" />}
                  存为笔记
                </button>
              )}
              {enabled('schedule') && (
                <button type="button" disabled={busyAction === 'todo'} onClick={saveTodo} className="ui-btn ui-btn-sm">
                  {busyAction === 'todo' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckSquare className="h-3.5 w-3.5" />}
                  加入待办
                </button>
              )}
              {url && (
                <CollectButton
                  source={`hot:${cluster.id}`}
                  request={{ url, title: cluster.title, text: cluster.desc, source_label: `热点 · ${platforms.join('、')}` }}
                  className="ui-btn ui-btn-sm"
                  iconClass="h-3.5 w-3.5"
                  label="收藏"
                />
              )}
              {enabled('practice') && (
                <button type="button" onClick={() => setCardsOpen(true)} className="ui-btn ui-btn-sm">
                  <Sparkles className="h-3.5 w-3.5" />
                  生成卡片
                </button>
              )}
            </div>
            {url && (
              <div className="flex items-center gap-1.5">
                <button type="button" onClick={() => copyText(url).then((ok) => notify(ok ? '已复制链接' : COPY_FAILED, !ok))} className="ui-btn ui-btn-sm">
                  <Copy className="h-3.5 w-3.5" /> 复制链接
                </button>
                <a href={url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-primary ui-btn-sm">
                  原站打开 <ArrowUpRight className="h-3.5 w-3.5" />
                </a>
              </div>
            )}
          </>
        }
      >
        {cluster.desc && <p className="leading-relaxed text-body">{cluster.desc}</p>}

        {cluster.sparkline && cluster.sparkline.length >= 2 && (
          <div className="rounded-xl border border-hairline-soft bg-surface p-4">
            <div className="mb-2 flex items-center justify-between text-[12px] text-muted">
              <span>24 小时排名走势（越高排名越靠前）</span>
              <span className="font-mono tabular-nums">{cluster.sparkline.length} 次采样</span>
            </div>
            <SparkSVG points={cluster.sparkline} width={440} height={54} />
          </div>
        )}

        <Card
          title={
            <span className="inline-flex items-center gap-1.5">
              <Sparkles className="h-4 w-4 text-primary" />
              为什么火（AI 解读）
            </span>
          }
          actions={
            <button type="button" disabled={why.busy} onClick={() => why.run((d, s) => hotApi.streamWhy(cluster.id, Boolean(why.text), d, s))} className="ui-btn ui-btn-sm">
              {why.busy && <Loader2 className="h-3 w-3 animate-spin" />}
              {why.text ? '重新生成' : '生成解读'}
            </button>
          }
        >
          {why.text ? (
            <Markdown text={why.text} />
          ) : (
            <div className="text-[12px] text-muted">{why.busy ? '正在阅读原文…' : '点击「生成解读」，AI 会读取原文并说明背景与讨论焦点（缓存 24 小时）。'}</div>
          )}
        </Card>

        {cluster.hn_item_id && (
          <Card
            title={
              <span className="inline-flex items-center gap-1.5">
                <MessageSquare className="h-4 w-4 text-tone-info" />
                Hacker News 评论总结
              </span>
            }
            actions={
              <button
                type="button"
                disabled={comments.busy}
                onClick={() => comments.run((d, s) => hotApi.streamComments(cluster.hn_item_id!, cluster.title, Boolean(comments.text), d, s))}
                className="ui-btn ui-btn-sm"
              >
                {comments.busy && <Loader2 className="h-3 w-3 animate-spin" />}
                {comments.text ? '重新总结' : '总结评论'}
              </button>
            }
          >
            {comments.text ? (
              <Markdown text={comments.text} />
            ) : (
              <div className="text-[12px] text-muted">{comments.busy ? '正在读取评论…' : '读取最多 60 条评论，由 AI 提炼主要观点与争议（缓存 6 小时）。'}</div>
            )}
          </Card>
        )}

        <div>
          <div className="ui-eyebrow mb-2">各平台原始条目（{cluster.items.length}）</div>
          <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline-soft bg-surface">
            {cluster.items.map((it) => {
              const talk = discussionOf(it)
              return (
                <div key={it.id} className="px-3.5 py-2.5 text-[13px]">
                  <a href={webUrl(it.url)} target="_blank" rel="noopener noreferrer" className="block text-ink hover:text-primary">
                    {it.title}
                  </a>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[12px] text-muted">
                    <Tag mono>
                      {sourceLabel(it.source)} #{it.last_rank}
                    </Tag>
                    {it.last_heat > 0 && <span className="tabular-nums">热度 {fmtHeat(it.last_heat)}</span>}
                    <span>首次上榜 {agoUnix(it.first_seen)}</span>
                    {talk && talk.url !== it.url && (
                      <a href={talk.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
                        <MessageSquare className="h-3 w-3" />
                        {talk.comments !== undefined ? `${talk.comments} 条评论` : '讨论区'}
                      </a>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      </Drawer>

      <GenerateCardsModal
        open={cardsOpen}
        onClose={() => setCardsOpen(false)}
        title={cluster.title}
        text={[cluster.title, cluster.desc || '', why.text, comments.text].filter(Boolean).join('\n\n')}
        sourceKind="hot"
        sourceId={cluster.id}
        sourceUrl={cluster.url}
      />
    </>
  )
}

/** Today's AI briefing. Nothing is generated until asked. */
export function BriefingDrawer({ category, onClose }: { category: 'all' | 'tech' | 'general'; onClose: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [loaded, setLoaded] = useState(false)
  const [at, setAt] = useState(0)
  const answer = useAnswer((m) => notify(`生成简报失败：${m}`, true))
  const load = () =>
    hotApi.briefing(category).then((b) => {
      if (!b) return
      answer.setText(b.content)
      setAt(b.created_at)
    })
  useEffect(() => {
    load()
      .catch((e) => notify(`读取简报失败：${e.message}`, true))
      .finally(() => setLoaded(true))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [category])
  const label = { all: '', tech: ' · 技术', general: ' · 综合' }[category]
  const title = `热点简报 ${new Date().toLocaleDateString('sv-SE')}${label}`
  const generate = () =>
    answer.run(async (d, s) => {
      await hotApi.streamBriefing(category, d, s)
      // The stored text has its source numbers turned into links.
      await load()
    })
  const save = async () => {
    try {
      const n = await hotApi.toNote({ title, desc: answer.text, platforms: [] })
      notify(`已存为笔记「${n.title}」`, { link: { module: 'notes', tab: n.id }, actionLabel: '打开笔记' })
    } catch (e: any) {
      notify(`存为笔记失败：${e.message}`, true)
    }
  }
  return (
    <Drawer
      title={title}
      description={at > 0 && !answer.busy ? <Tag>生成于 {agoUnix(at)}</Tag> : undefined}
      onClose={onClose}
      footer={
        <div className="flex flex-wrap items-center gap-1.5">
          <button type="button" disabled={answer.busy || !loaded} onClick={generate} className="ui-btn ui-btn-primary ui-btn-sm">
            {answer.busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : answer.text ? <RefreshCw className="h-3.5 w-3.5" /> : <Sparkles className="h-3.5 w-3.5" />}
            {answer.busy ? '生成中…' : answer.text ? '重新生成' : '生成今日简报'}
          </button>
          {enabled('notes') && answer.text && !answer.busy && (
            <button type="button" onClick={save} className="ui-btn ui-btn-sm">
              <NotebookPen className="h-3.5 w-3.5" /> 存为笔记
            </button>
          )}
        </div>
      }
    >
      {answer.text ? (
        <Markdown text={answer.text} />
      ) : (
        <p className="text-[13px] leading-relaxed text-muted">{answer.busy ? '正在整理当前热点…' : '根据当前排名前 60 的热点整理一份简报，每条附来源链接。点击「生成今日简报」后才会调用 AI。'}</p>
      )}
    </Drawer>
  )
}
