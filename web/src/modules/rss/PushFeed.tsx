import { useCallback, useEffect, useState } from 'react'
import { Copy, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { emitSettingsChanged, useSettingsChanged, useShell } from '../../shell/context'
import { formatTime } from '../../api'
import { copyText } from '../../ui/clipboard'
import { pushEndpoint, tokenApi, type APIToken } from './api'

function CopyLine({ label, value, mono = true }: { label: string; value: string; mono?: boolean }) {
  const { notify } = useShell()
  return (
    <div className="flex items-start gap-2">
      <span className="w-14 shrink-0 pt-1 text-muted">{label}</span>
      <code className={`min-w-0 flex-1 break-all rounded bg-surface-strong px-2 py-1 text-body ${mono ? 'font-mono text-[11.5px]' : ''}`}>{value}</code>
      <button type="button" className="ui-btn h-7 shrink-0 px-2" title="复制" onClick={() => copyText(value).then((ok) => notify(ok ? '已复制' : '复制失败，请手动选择', !ok))}>
        <Copy className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

function curlExample(slug: string, token: string) {
  return `curl -X POST '${pushEndpoint(slug)}' \\
  -H 'Authorization: Bearer ${token}' \\
  -H 'Content-Type: application/json' \\
  -d '{"items":[{"external_id":"2026-12-14","title":"AI 每日要闻 · 12-14","content":"## 要点\\n\\n- ...","content_format":"markdown"}]}'`
}

/**
 * Connection details of a push feed: the endpoint, the tokens allowed to write into it
 * (scope inbound:<slug> or inbound:*), and minting / revoking tokens. Tokens are local to this
 * device; a secret is shown only once, right after it is created.
 */
export function PushFeedAccess({ slug, title }: { slug: string; title: string }) {
  const { notify, confirm } = useShell()
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const load = useCallback(
    () =>
      tokenApi.list().then(
        (all) => setTokens(all.filter((t) => t.scopes.includes('inbound:' + slug) || t.scopes.includes('inbound:*'))),
        (e) => notify('读取令牌失败：' + e.message, true),
      ),
    [slug, notify],
  )
  useEffect(() => {
    void load()
  }, [load])
  // Tokens minted or revoked elsewhere (设置 › 接入令牌 lists all of them).
  useSettingsChanged('tokens', () => void load())

  const create = async () => {
    setBusy(true)
    try {
      const r = await tokenApi.create(title || slug, ['inbound:' + slug])
      setSecret(r.secret)
      emitSettingsChanged('tokens')
    } catch (e: any) {
      notify('生成令牌失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  const revoke = (t: APIToken) =>
    confirm({
      title: `撤销令牌「${t.name}」？`,
      description: '使用这个令牌的程序会立即无法推送，需要换成新令牌。',
      confirmLabel: '撤销',
      danger: true,
      onConfirm: async () => {
        try {
          await tokenApi.remove(t.id)
          emitSettingsChanged('tokens')
          notify('已撤销')
        } catch (e: any) {
          notify('撤销失败：' + e.message, true)
        }
      },
    })

  return (
    <div className="space-y-3 text-[12px]">
      <CopyLine label="接口" value={`POST ${pushEndpoint(slug)}`} />
      {secret && (
        <div className="space-y-2 rounded-md border border-tone-warn-line bg-tone-warn-soft p-3">
          <div className="font-medium text-ink">新令牌只显示这一次，请立即复制保存</div>
          <CopyLine label="令牌" value={secret} />
          <CopyLine label="示例" value={curlExample(slug, secret)} />
        </div>
      )}
      <div>
        <div className="mb-1.5 flex items-center justify-between">
          <span className="font-medium text-ink">可写入的令牌（仅本机有效，不会同步）</span>
          <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={create} disabled={busy}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
            生成令牌
          </button>
        </div>
        {tokens === null ? (
          <div className="text-muted">读取中…</div>
        ) : tokens.length === 0 ? (
          <div className="rounded-md bg-surface px-3 py-2 text-muted">还没有令牌。生成一个，交给要推送内容的程序。</div>
        ) : (
          <ul className="divide-y divide-hairline rounded-md border border-hairline">
            {tokens.map((t) => (
              <li key={t.id} className="flex items-center gap-2 px-3 py-2">
                <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted" />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-body">
                    {t.name} <span className="font-mono text-muted-soft">{t.hint}…</span>
                    {t.scopes.includes('inbound:*') && <span className="ml-1 text-tone-warn">（所有推送源）</span>}
                  </div>
                  <div className="text-muted-soft">
                    创建于 {formatTime(t.created_at)} · {t.last_used_at ? '最近使用 ' + formatTime(t.last_used_at) : '从未使用'}
                  </div>
                </div>
                <button type="button" className="ui-btn h-7 px-2 text-tone-error" title="撤销" onClick={() => revoke(t)}>
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
      <details className="rounded-md bg-surface px-3 py-2 text-muted">
        <summary className="cursor-pointer text-body">请求格式</summary>
        <pre className="mt-2 whitespace-pre-wrap font-mono text-[11px] leading-relaxed">{`{
  "items": [{
    "external_id": "必填，同一 id 重复推送会更新原文章",
    "title": "必填",
    "content": "正文",
    "content_format": "markdown | html | text（默认 markdown）",
    "url": "可选，原文链接",
    "summary": "可选，默认取正文开头",
    "author": "可选",
    "image": "可选，默认取正文第一张图",
    "published_at": "可选，RFC 3339，如 2026-12-14T08:00:00+08:00"
  }]
}
一次最多 50 条，单条正文不超过 1 MB。也可以不包 items，直接发送单条。`}</pre>
      </details>
    </div>
  )
}
