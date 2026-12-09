import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Cloud, Globe, KeyRound, Loader2, Trash2 } from 'lucide-react'
import { api } from '../../api'
import { emitSettingsChanged, useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import type { CloudflareConfig, CloudflareZone } from '../../types'
import { Field, Switch } from '../../ui/forms'
import { Pill } from '../../ui/kit'

/** Global Cloudflare API token & default DNS zone settings shared by Deploy (Caddy/Headscale/DNS) and FRP. */
export function CloudflareSettingsPanel({ open }: { open: boolean }) {
  const { notify, confirm } = useShell()
  const [cfg, setCfg] = useState<CloudflareConfig | null>(null)
  const [apiToken, setApiToken] = useState('')
  const [defaultZoneId, setDefaultZoneId] = useState('')
  const [defaultZoneName, setDefaultZoneName] = useState('')
  const [defaultProxied, setDefaultProxied] = useState(false)
  const [zones, setZones] = useState<CloudflareZone[]>([])
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const c = await api<CloudflareConfig>('/api/cloudflare/config')
      setCfg(c)
      setDefaultZoneId(c.default_zone_id || '')
      setDefaultZoneName(c.default_zone_name || '')
      setDefaultProxied(Boolean(c.default_proxied))
      if (c.configured) {
        api<CloudflareZone[]>('/api/cloudflare/zones')
          .then((z) => setZones(Array.isArray(z) ? z : []))
          .catch(() => {})
      } else {
        setZones([])
      }
    } catch (e: any) {
      notify('读取 Cloudflare 配置失败：' + e.message, true)
    } finally {
      setLoading(false)
    }
  }, [notify])

  useEffect(() => {
    if (!open) return
    setApiToken('')
    load()
  }, [open, load])

  useLiveEvent((ev) => {
    if (open && ev.type === 'preferences.changed') load()
  })

  const testToken = async () => {
    setTesting(true)
    try {
      const res = await api<{ ok: boolean; zones: CloudflareZone[] }>('/api/cloudflare/test', {
        method: 'POST',
        body: JSON.stringify({ api_token: apiToken }),
      })
      const list = res.zones || []
      setZones(list)
      if (list.length > 0 && !defaultZoneId) {
        setDefaultZoneId(list[0].id)
        setDefaultZoneName(list[0].name)
      }
      notify(`连接成功！发现 ${list.length} 个托管域名 Zone`)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setTesting(false)
    }
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const chosen = zones.find((z) => z.id === defaultZoneId)
      const updated = await api<CloudflareConfig>('/api/cloudflare/config', {
        method: 'PUT',
        body: JSON.stringify({
          api_token: apiToken,
          default_zone_id: defaultZoneId,
          default_zone_name: chosen?.name || defaultZoneName,
          default_proxied: defaultProxied,
        }),
      })
      setCfg(updated)
      setApiToken('')
      emitSettingsChanged('cloudflare')
      notify('Cloudflare 配置已加密保存')
      if (updated.configured) {
        api<CloudflareZone[]>('/api/cloudflare/zones')
          .then((z) => setZones(Array.isArray(z) ? z : []))
          .catch(() => {})
      }
    } catch (err: any) {
      notify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const clearToken = () => {
    confirm({
      title: '清除 Cloudflare API Token？',
      description: '清除后将无法在部署 Caddy / Headscale 或安装 FRP 时自动写入 DNS 解析记录。',
      confirmLabel: '确认清除',
      danger: true,
      onConfirm: async () => {
        setSaving(true)
        try {
          const updated = await api<CloudflareConfig>('/api/cloudflare/config', {
            method: 'PUT',
            body: JSON.stringify({ clear_token: true }),
          })
          setCfg(updated)
          setApiToken('')
          setZones([])
          emitSettingsChanged('cloudflare')
          notify('已清除 Cloudflare Token')
        } catch (err: any) {
          notify(err.message, true)
        } finally {
          setSaving(false)
        }
      },
    })
  }

  if (loading && !cfg) {
    return <div className="ui-skeleton h-40 rounded-xl" />
  }

  return (
    <form onSubmit={save} className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
          <Globe className="h-4 w-4 text-primary" />
          <span>Cloudflare API Token 与默认解析</span>
        </div>
        <Pill tone={cfg?.configured ? 'ok' : 'warn'} dot>
          {cfg?.configured ? `已配置（${cfg.token_masked || '已加密'}）` : '未配置'}
        </Pill>
      </div>

      <div className="text-[12px] leading-relaxed text-muted">
        供远程部署（Caddy 域名绑定、Headscale、DNS 记录管理）与 FRP 内网穿透（泛域名自动解析）共用。在 Cloudflare 控制台创建具有
        <code className="mx-1 rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">Zone:DNS:Edit</code> 与
        <code className="mx-1 rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">Zone:Zone:Read</code> 权限的 API Token。
      </div>

      <Field
        label="API Token"
        hint={cfg?.configured ? '已加密保存；留空表示保持当前 Token 不变' : '以面板主密钥 AES-256-GCM 加密存储'}
      >
        <div className="flex flex-wrap gap-2">
          <input
            type="password"
            autoComplete="new-password"
            value={apiToken}
            onChange={(e) => setApiToken(e.target.value)}
            placeholder={cfg?.configured ? '••••••••（留空保持不变）' : '粘贴 Cloudflare API Token'}
            className="ui-input flex-1 font-mono"
          />
          <button
            type="button"
            disabled={testing || (!apiToken.trim() && !cfg?.configured)}
            onClick={testToken}
            className="ui-btn shrink-0"
          >
            {testing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
            测试连接
          </button>
        </div>
      </Field>

      <Field label="默认根域名（Zone）" hint="自动创建解析记录时优先匹配或默认选中的域名">
        {zones.length > 0 ? (
          <select
            value={defaultZoneId}
            onChange={(e) => {
              const id = e.target.value
              setDefaultZoneId(id)
              setDefaultZoneName(zones.find((z) => z.id === id)?.name || '')
            }}
            className="ui-select"
          >
            <option value="">自动按域名后缀匹配</option>
            {zones.map((z) => (
              <option key={z.id} value={z.id}>
                {z.name} ({z.status})
              </option>
            ))}
          </select>
        ) : (
          <div className="flex items-center gap-2 rounded-lg border border-hairline-soft bg-canvas px-3 py-2 text-[12px] text-muted">
            <Cloud className="h-3.5 w-3.5 shrink-0" />
            {defaultZoneName ? `当前默认：${defaultZoneName}（点击「测试连接」拉取完整域名列表）` : '测试连接或保存有效 Token 后可选择默认 Zone'}
          </div>
        )}
      </Field>

      <div className="flex items-center justify-between gap-3 rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
        <div>
          <div className="text-[13px] font-medium text-ink">新建 DNS 记录默认开启小黄云代理（Proxied）</div>
          <div className="text-[12px] text-muted">FRP 泛解析与 Headscale 始终强制「仅 DNS 直连」，不受此项影响</div>
        </div>
        <Switch checked={defaultProxied} onChange={setDefaultProxied} label="默认开启小黄云代理" />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <div>
          {cfg?.configured && (
            <button type="button" disabled={saving} onClick={clearToken} className="ui-btn ui-btn-ghost text-tone-error">
              <Trash2 className="h-3.5 w-3.5" /> 清除 Token
            </button>
          )}
        </div>
        <button type="submit" disabled={saving} className="ui-btn ui-btn-primary">
          {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
          保存 Cloudflare 设置
        </button>
      </div>
    </form>
  )
}
