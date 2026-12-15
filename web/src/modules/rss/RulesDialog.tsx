import { useEffect, useState } from 'react'
import { ArrowLeft, Loader2, Pencil, Plus, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Dialog, Field } from '../../ui/forms'
import { articleTitle, feedTitle, type Article, type Feed } from './api'
import { readingApi, type Rule } from './reading'

const FIELD: Record<Rule['field'], string> = { title: '标题', author: '作者', content: '正文', any: '标题、作者或正文' }
const ACTION: Record<Rule['action'], string> = { read: '标为已读（静音）', later: '加入稍后查看' }
const feedKey = (f: { kind: string; url: string }) => f.kind + '|' + f.url

const blank = (feed?: Feed): Rule => ({
  id: '',
  enabled: true,
  scope: feed ? 'feed' : 'all',
  folder: '',
  feed_kind: feed?.kind || '',
  feed_url: feed?.url || '',
  field: 'title',
  match: 'contains',
  pattern: '',
  action: 'read',
})

/** 订阅规则: mute new articles or queue them for later, by what they contain. */
export function RulesDialog({ feeds, folders, feed, onClose }: { feeds: Feed[]; folders: string[]; feed?: Feed; onClose: () => void }) {
  const { notify, confirm } = useShell()
  const [rules, setRules] = useState<Rule[] | null>(null)
  const [edit, setEdit] = useState<Rule | null>(feed ? blank(feed) : null)
  const [busy, setBusy] = useState(false)
  const [preview, setPreview] = useState<{ scanned: number; matched: number; articles: Article[] } | null>(null)

  const load = () => readingApi.rules().then(setRules, (e) => (setRules((r) => r ?? []), notify('读取规则失败：' + e.message, true)))
  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'rss.changed' || m.type === 'reset') void load()
  })

  const set = (p: Partial<Rule>) => {
    setEdit((r) => r && { ...r, ...p })
    setPreview(null)
  }
  const run = async (f: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await f()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const save = (r: Rule) =>
    run(async () => {
      await readingApi.saveRule(r)
      await load()
      setEdit(null)
      setPreview(null)
    })
  const scopeLabel = (r: Rule) => {
    if (r.scope === 'all') return '全部订阅'
    if (r.scope === 'folder') return folders.includes(r.folder) ? `分组「${r.folder}」` : `分组「${r.folder}」（已不存在）`
    const f = feeds.find((x) => x.kind === r.feed_kind && x.url === r.feed_url)
    return f ? feedTitle(f) : '已取消的订阅'
  }

  if (edit)
    return (
      <Dialog
        title={edit.id ? '编辑规则' : '新建规则'}
        description="只作用于之后新抓取或推送来的文章，已有的文章不变，也不会删除文章。"
        onClose={onClose}
        footer={
          <>
            <button type="button" className="ui-btn mr-auto" onClick={() => (setEdit(null), setPreview(null))}>
              <ArrowLeft className="h-3.5 w-3.5" /> 返回
            </button>
            <button type="button" className="ui-btn" disabled={busy || !edit.pattern.trim()} onClick={() => void run(async () => setPreview(await readingApi.previewRule(edit)))}>
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 预览
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !edit.pattern.trim()} onClick={() => void save(edit)}>
              保存
            </button>
          </>
        }
      >
        <div className="space-y-3">
          <Field label="范围">
            <select
              className="ui-input"
              aria-label="范围"
              value={edit.scope === 'all' ? 'all' : edit.scope === 'folder' ? 'folder:' + edit.folder : 'feed:' + feedKey({ kind: edit.feed_kind, url: edit.feed_url })}
              onChange={(e) => {
                const v = e.target.value
                const f = v.startsWith('feed:') && feeds.find((x) => 'feed:' + feedKey(x) === v)
                if (f) set({ scope: 'feed', feed_kind: f.kind, feed_url: f.url, folder: '' })
                else if (v.startsWith('folder:')) set({ scope: 'folder', folder: v.slice(7) })
                else set({ scope: 'all', folder: '' })
              }}
            >
              <option value="all">全部订阅</option>
              {edit.scope === 'folder' && !folders.includes(edit.folder) && <option value={'folder:' + edit.folder}>{scopeLabel(edit)}</option>}
              {edit.scope === 'feed' && !feeds.some((f) => feedKey(f) === feedKey({ kind: edit.feed_kind, url: edit.feed_url })) && <option value={'feed:' + feedKey({ kind: edit.feed_kind, url: edit.feed_url })}>{scopeLabel(edit)}</option>}
              {folders.length > 0 && (
                <optgroup label="分组">
                  {folders.map((f) => (
                    <option key={f} value={'folder:' + f}>
                      {f}
                    </option>
                  ))}
                </optgroup>
              )}
              <optgroup label="订阅">
                {feeds.map((f) => (
                  <option key={f.id} value={'feed:' + feedKey(f)}>
                    {feedTitle(f)}
                  </option>
                ))}
              </optgroup>
            </select>
          </Field>
          <Field label="条件" hint={edit.match === 'regex' ? '正则表达式，不区分大小写，例如 广告|推广' : '不区分大小写。正文按订阅源提供的内容匹配。'}>
            <div className="flex flex-wrap gap-2">
              <select className="ui-input w-auto" aria-label="匹配位置" value={edit.field} onChange={(e) => set({ field: e.target.value as Rule['field'] })}>
                {Object.entries(FIELD).map(([k, v]) => (
                  <option key={k} value={k}>
                    {v}
                  </option>
                ))}
              </select>
              <select className="ui-input w-auto" aria-label="匹配方式" value={edit.match} onChange={(e) => set({ match: e.target.value as Rule['match'] })}>
                <option value="contains">包含</option>
                <option value="regex">匹配正则</option>
              </select>
              <input autoFocus className="ui-input min-w-[140px] flex-1" aria-label="匹配内容" value={edit.pattern} onChange={(e) => set({ pattern: e.target.value })} />
            </div>
          </Field>
          <Field label="处理">
            <select className="ui-input" aria-label="处理" value={edit.action} onChange={(e) => set({ action: e.target.value as Rule['action'] })}>
              {Object.entries(ACTION).map(([k, v]) => (
                <option key={k} value={k}>
                  {v}
                </option>
              ))}
            </select>
          </Field>
          {preview && (
            <div className="rounded-md border border-hairline">
              <p className="border-b border-hairline-soft px-3 py-2 text-[12px] text-muted">
                最近 {preview.scanned} 篇里命中 {preview.matched} 篇{preview.matched > preview.articles.length ? `，显示前 ${preview.articles.length} 篇` : ''}
              </p>
              <ul className="max-h-[220px] divide-y divide-hairline-soft overflow-y-auto">
                {preview.articles.map((a) => (
                  <li key={a.id} className="px-3 py-1.5">
                    <span className="block truncate text-[12.5px] text-ink">{articleTitle(a)}</span>
                    <span className="block truncate text-[11px] text-muted-soft">{a.feed_title}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </Dialog>
    )

  return (
    <Dialog
      title="订阅规则"
      description="新文章到达时按内容自动处理。同一篇文章同时命中两种处理时，以「加入稍后查看」为准。"
      onClose={onClose}
      footer={
        <button type="button" className="ui-btn ui-btn-primary" onClick={() => setEdit(blank())}>
          <Plus className="h-3.5 w-3.5" /> 新建规则
        </button>
      }
    >
      {rules === null ? (
        <div className="ui-skeleton h-16 w-full" />
      ) : rules.length === 0 ? (
        <p className="py-6 text-center text-[13px] text-muted">还没有规则。比如把标题含「广告」的文章直接标为已读。</p>
      ) : (
        <ul className="divide-y divide-hairline-soft rounded-md border border-hairline">
          {rules.map((r) => (
            <li key={r.id} className="flex items-center gap-2.5 px-3 py-2">
              <input type="checkbox" checked={r.enabled} disabled={busy} aria-label={r.enabled ? '停用规则' : '启用规则'} onChange={() => void save({ ...r, enabled: !r.enabled })} />
              <div className={`min-w-0 flex-1 ${r.enabled ? '' : 'opacity-50'}`}>
                <div className="truncate text-[13px] text-ink">
                  {FIELD[r.field]}
                  {r.match === 'regex' ? '匹配' : '包含'}「{r.pattern}」→ {ACTION[r.action]}
                </div>
                <div className="truncate text-[11.5px] text-muted-soft">{scopeLabel(r)}</div>
              </div>
              <button type="button" className="ui-icon-btn" aria-label="编辑" title="编辑" onClick={() => setEdit(r)}>
                <Pencil className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                className="ui-icon-btn"
                aria-label="删除"
                title="删除"
                onClick={() =>
                  confirm({
                    title: '删除这条规则？',
                    description: '已经处理过的文章保持原样。',
                    confirmLabel: '删除',
                    danger: true,
                    onConfirm: () => run(async () => (await readingApi.deleteRule(r.id), await load())),
                  })
                }
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}
