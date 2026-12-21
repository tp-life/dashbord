import { useCallback, useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, KeyRound, Loader2, Plus, Trash2, Webhook } from 'lucide-react'
import { formatTime } from '../../api'
import { emitSettingsChanged, moduleSettingsTab, useSettingsChanged, useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { Field } from '../../ui/forms'
import { Card, Notice } from '../../ui/kit'
import { extensionScopeLabel, tokenApi, type APIToken } from '../../ui/apiTokens'
import { feedTitle, pushSlug, rssApi, type Feed } from '@workbench-modules/rss/api'
import { PushFeedAccess } from '@workbench-modules/rss/PushFeed'
import { ExtensionAccess } from '@workbench-modules/collect/ExtensionAccess'

const SLUG_RE = /^[a-z0-9][a-z0-9_-]{0,47}$/

/**
 * 设置 › 接入令牌: everything that lets another program write into this panel. Push feeds (阅读)
 * with their endpoints and tokens, the browser extension (收藏), and every token on this device.
 * Tokens are machine-local and never synced; push feeds and their articles sync with 阅读.
 */
export function APITokensPanel({ open }: { open: boolean }) {
  const { enabled } = useFeatures()
  const { openPanelSettings } = useShell()
  const rssOn = enabled('rss')
  const collectOn = enabled('collect')
  const [feeds, setFeeds] = useState<Feed[] | null>(null)

  const loadFeeds = useCallback(() => {
    if (!rssOn) return
    rssApi.feeds().then(
      (all) => setFeeds(all.filter((f) => f.kind === 'push')),
      () => setFeeds([]),
    )
  }, [rssOn])
  useEffect(() => {
    if (open) loadFeeds()
  }, [open, loadFeeds])
  useSettingsChanged(moduleSettingsTab('rss'), loadFeeds)

  return (
    <div className="space-y-4">
      <p className="text-[12.5px] leading-relaxed text-muted">
        外部程序（AI 每日要闻、脚本、浏览器扩展）用接入令牌把内容写进这台面板。每个令牌只开放它被授予的接口，不能登录面板；令牌只在签发它的设备上有效，不会同步，其他设备需要各自生成。
      </p>
      {rssOn ? (
        <PushFeedsCard feeds={feeds} onCreated={loadFeeds} />
      ) : (
        <Notice tone="info" action={<button type="button" className="ui-btn ui-btn-sm" onClick={() => openPanelSettings('features')}>功能模块</button>}>
          推送源属于「阅读」模块，启用阅读后可以创建。
        </Notice>
      )}
      {collectOn && <ExtensionAccess />}
      <AllTokensCard feeds={feeds} />
    </div>
  )
}

function PushFeedsCard({ feeds, onCreated }: { feeds: Feed[] | null; onCreated: () => void }) {
  const { notify } = useShell()
  const [openId, setOpenId] = useState('')
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [slug, setSlug] = useState('')
  const [busy, setBusy] = useState(false)
  const slugOk = SLUG_RE.test(slug)

  const create = async () => {
    if (!slugOk) return
    setBusy(true)
    try {
      const f = await rssApi.subscribe({ kind: 'push', url: slug, title: name.trim() })
      notify('已创建推送源：' + feedTitle(f))
      setAdding(false)
      setName('')
      setSlug('')
      setOpenId(f.id)
      emitSettingsChanged(moduleSettingsTab('rss'))
      onCreated()
    } catch (e: any) {
      notify('创建失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card
      title="推送源"
      description="外部程序通过接口把文章推送到「阅读」。文章和正文随阅读模块同步；令牌只在本机有效。"
      actions={
        !adding && (
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => setAdding(true)}>
            <Plus className="h-3.5 w-3.5" /> 新建推送源
          </button>
        )
      }
    >
      <div className="space-y-3">
        {adding && (
          <div className="space-y-3 rounded-lg border border-hairline bg-surface p-3">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="名称">
                <input className="ui-input" autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="AI 每日要闻" maxLength={300} />
              </Field>
              <Field label="标识" hint="出现在接口地址里，创建后不能修改。小写字母、数字、- 和 _。">
                <input
                  className="ui-input font-mono"
                  value={slug}
                  onChange={(e) => setSlug(e.target.value.toLowerCase().replace(/\s+/g, '-'))}
                  onKeyDown={(e) => e.key === 'Enter' && void create()}
                  placeholder="ai-daily"
                  maxLength={48}
                />
              </Field>
            </div>
            <div className="flex justify-end gap-2">
              <button type="button" className="ui-btn ui-btn-sm" onClick={() => setAdding(false)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary ui-btn-sm" disabled={!slugOk || busy} onClick={() => void create()}>
                {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                创建
              </button>
            </div>
          </div>
        )}
        {feeds === null ? (
          <div className="ui-skeleton h-12 rounded-lg" />
        ) : feeds.length === 0 ? (
          !adding && <div className="rounded-md bg-surface px-3 py-2 text-[12px] text-muted">还没有推送源。新建一个，生成令牌交给要推送内容的程序。</div>
        ) : (
          <ul className="divide-y divide-hairline-soft rounded-lg border border-hairline">
            {feeds.map((f) => {
              const expanded = openId === f.id
              return (
                <li key={f.id}>
                  <button type="button" onClick={() => setOpenId(expanded ? '' : f.id)} className="flex w-full items-center gap-2 px-3 py-2.5 text-left hover:bg-surface">
                    {expanded ? <ChevronDown className="h-3.5 w-3.5 text-muted" /> : <ChevronRight className="h-3.5 w-3.5 text-muted" />}
                    <Webhook className="h-3.5 w-3.5 text-muted" />
                    <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{feedTitle(f)}</span>
                    <span className="font-mono text-[11.5px] text-muted-soft">{pushSlug(f)}</span>
                  </button>
                  {expanded && (
                    <div className="border-t border-hairline-soft px-3 py-3">
                      <PushFeedAccess slug={pushSlug(f)} title={feedTitle(f)} />
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </Card>
  )
}

function scopeLabel(scope: string, feedBySlug: Map<string, Feed>): string {
  if (scope === 'inbound:*') return '所有推送源'
  if (scope.startsWith('inbound:')) {
    const slug = scope.slice(8)
    const f = feedBySlug.get(slug)
    return '推送源 · ' + (f ? feedTitle(f) : slug)
  }
  const ext = extensionScopeLabel(scope)
  if (ext) return ext
  return scope
}

function AllTokensCard({ feeds }: { feeds: Feed[] | null }) {
  const { notify, confirm } = useShell()
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const load = useCallback(
    () =>
      tokenApi.list().then(setTokens, (e) => {
        setTokens([])
        notify('读取令牌失败：' + e.message, true)
      }),
    [notify],
  )
  useEffect(() => {
    void load()
  }, [load])
  useSettingsChanged('tokens', () => void load())
  const feedBySlug = useMemo(() => new Map((feeds || []).map((f) => [pushSlug(f), f])), [feeds])

  const revoke = (t: APIToken) =>
    confirm({
      title: `撤销令牌「${t.name}」？`,
      description: '使用这个令牌的程序或扩展会立即失效，需要换成新令牌。',
      confirmLabel: '撤销',
      danger: true,
      onConfirm: async () => {
        try {
          await tokenApi.remove(t.id)
          notify('已撤销')
          emitSettingsChanged('tokens')
        } catch (e: any) {
          notify('撤销失败：' + e.message, true)
        }
      },
    })

  return (
    <Card title="本机全部令牌" description="新令牌在上面的推送源或浏览器扩展里生成；这里集中查看与撤销。">
      {tokens === null ? (
        <div className="ui-skeleton h-12 rounded-lg" />
      ) : tokens.length === 0 ? (
        <div className="rounded-md bg-surface px-3 py-2 text-[12px] text-muted">本机还没有签发令牌。</div>
      ) : (
        <ul className="divide-y divide-hairline-soft rounded-lg border border-hairline text-[12px]">
          {tokens.map((t) => (
            <li key={t.id} className="flex items-center gap-2 px-3 py-2">
              <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted" />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="truncate text-[13px] text-body">{t.name}</span>
                  <span className="font-mono text-muted-soft">{t.hint}…</span>
                  {t.scopes.map((sc) => (
                    <span key={sc} className={`rounded-full px-2 py-px text-[11px] ${sc === 'inbound:*' ? 'bg-tone-warn-soft text-tone-warn' : 'bg-surface-strong text-muted'}`}>
                      {scopeLabel(sc, feedBySlug)}
                    </span>
                  ))}
                </div>
                <div className="text-muted-soft">
                  创建于 {formatTime(t.created_at)} · {t.last_used_at ? '最近使用 ' + formatTime(t.last_used_at) : '从未使用'}
                </div>
              </div>
              <button type="button" className="ui-btn h-7 px-2 text-tone-error" title="撤销" aria-label={`撤销 ${t.name}`} onClick={() => revoke(t)}>
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </Card>
  )
}
