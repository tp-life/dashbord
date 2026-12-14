import { useCallback, useEffect, useState } from 'react'
import { Copy, Download, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { formatTime } from '../../api'
import { emitSettingsChanged, useSettingsChanged, useShell } from '../../shell/context'
import { copyText } from '../../ui/clipboard'
import { useFeatures } from '../../shell/features'
import { Card } from '../../ui/kit'
import { EXTENSION_SCOPES, extensionScopeLabel, tokenApi, type APIToken } from '../../ui/apiTokens'

/**
 * 设置 › 接入令牌 › 浏览器扩展: download the bundled extension and mint the scoped token it uses.
 * The scopes default to the ones whose modules are enabled (docs/plans/clipper.md §2.5); tokens are
 * local to this device and never synced.
 */
export function ExtensionAccess() {
  const { notify, confirm } = useShell()
  const { enabled } = useFeatures()
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const available = EXTENSION_SCOPES.filter((s) => !s.later && (s.scope === 'collect:write' || enabled(s.feature)))
  const [picked, setPicked] = useState<Set<string> | null>(null)
  const scopes = picked ?? new Set(available.map((s) => s.scope))
  const toggle = (scope: string) => {
    const next = new Set(scopes)
    if (next.has(scope)) next.delete(scope)
    else next.add(scope)
    next.add('collect:write')
    setPicked(next)
  }
  const load = useCallback(
    () =>
      tokenApi.list().then(
        (all) => setTokens(all.filter((t) => t.scopes.includes('collect:write'))),
        () => setTokens([]),
      ),
    [],
  )
  useEffect(() => {
    void load()
  }, [load])
  // Tokens minted or revoked elsewhere (设置 › 接入令牌 lists all of them).
  useSettingsChanged('tokens', () => void load())

  const copy = (v: string) => copyText(v).then((ok) => notify(ok ? '已复制' : '复制失败，请手动选择', !ok))
  const create = async () => {
    setBusy(true)
    try {
      const r = await tokenApi.create('浏览器扩展', available.map((s) => s.scope).filter((s) => scopes.has(s)))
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
      title: `撤销令牌「${t.name}」（${t.hint}…）？`,
      description: '用这个令牌的浏览器扩展会立即无法收藏，需要重新生成令牌填进扩展设置。',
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
    <Card title="浏览器扩展" description="在 Chrome / Edge 里收藏网页、划线摘抄、闪记到今日笔记、抓取图片，发现 RSS 时可以直接订阅到阅读。">
      <div className="space-y-3 text-[12.5px]">
        <ol className="list-decimal space-y-1 pl-5 text-body">
          <li>
            <a className="ui-btn ui-btn-sm mr-1.5 align-middle" href="/api/collect/extension.zip" download>
              <Download className="h-3.5 w-3.5" /> 下载扩展
            </a>
            解压到一个固定位置（之后不要删除这个文件夹）。
          </li>
          <li>
            打开 <code className="rounded bg-surface-strong px-1">chrome://extensions</code>，开启右上角「开发者模式」，点「加载已解压的扩展程序」，选择解压出的
            <code className="rounded bg-surface-strong px-1">dashbord-extension</code> 文件夹。
          </li>
          <li>生成下面的扩展令牌，和面板地址一起填进扩展的设置页。扩展更新时重新下载解压覆盖原文件夹，再在扩展页点「重新加载」。</li>
        </ol>
        <div className="flex items-center gap-2">
          <span className="w-16 shrink-0 text-muted">面板地址</span>
          <code className="min-w-0 flex-1 break-all rounded bg-surface-strong px-2 py-1 font-mono text-[11.5px]">{window.location.origin}</code>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => copy(window.location.origin)} title="复制">
            <Copy className="h-3.5 w-3.5" />
          </button>
        </div>
        {secret && (
          <div className="space-y-2 rounded-md border border-tone-warn-line bg-tone-warn-soft p-3">
            <div className="font-medium text-ink">新令牌只显示这一次，请立即复制到扩展设置里</div>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 break-all rounded bg-surface-strong px-2 py-1 font-mono text-[11.5px]">{secret}</code>
              <button type="button" className="ui-btn ui-btn-sm" onClick={() => copy(secret)} title="复制">
                <Copy className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}
        <div>
          <div className="mb-1.5 flex items-center justify-between">
            <span className="font-medium text-ink">扩展令牌（只开放勾选的权限；仅本机有效，不会同步）</span>
            <button type="button" className="ui-btn ui-btn-sm" onClick={create} disabled={busy}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
              生成扩展令牌
            </button>
          </div>
          <div className="mb-2 grid gap-1 sm:grid-cols-2">
            {available.map((s) => (
              <label key={s.scope} className="flex items-start gap-2 rounded px-1 py-0.5 hover:bg-surface-strong" title={s.hint}>
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={scopes.has(s.scope)}
                  disabled={s.scope === 'collect:write'}
                  onChange={() => toggle(s.scope)}
                />
                <span>
                  <span className="text-body">{s.label}</span>
                  <span className="block text-[11.5px] text-muted-soft">{s.hint}</span>
                </span>
              </label>
            ))}
          </div>
          {tokens && tokens.length > 0 && (
            <ul className="divide-y divide-hairline rounded-md border border-hairline">
              {tokens.map((t) => (
                <li key={t.id} className="flex items-center gap-2 px-3 py-2">
                  <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-body">
                      {t.name} <span className="font-mono text-muted-soft">{t.hint}…</span>
                    </div>
                    <div className="text-muted-soft">
                      创建于 {formatTime(t.created_at)} · {t.last_used_at ? '最近使用 ' + formatTime(t.last_used_at) : '从未使用'}
                    </div>
                    <div className="mt-0.5 flex flex-wrap gap-1">
                      {t.scopes.map((sc) => (
                        <span key={sc} className="rounded bg-surface-strong px-1.5 text-[11px] text-muted">
                          {extensionScopeLabel(sc) ?? sc}
                        </span>
                      ))}
                    </div>
                  </div>
                  <button type="button" className="ui-btn ui-btn-sm text-tone-error" title="撤销" onClick={() => revoke(t)}>
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </Card>
  )
}
