import { useCallback, useEffect, useState } from 'react'
import {
  CheckCircle2,
  Cloud,
  CloudOff,
  Globe,
  KeyRound,
  Loader2,
  Plus,
  RefreshCw,
  Search,
  Server,
  Trash2,
} from 'lucide-react'
import { api, isPrivateIP } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import type {
  CloudflareConfig,
  CloudflareDNSRecord,
  CloudflareUpsertResult,
  CloudflareZone,
  Host,
} from '../../../types'
import { PageHeader, Pill, Tag } from '../../../ui/kit'

interface Props {
  hosts: Host[]
  cfConfig: CloudflareConfig | null
  onConfigUpdated: () => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function CloudflarePage({ hosts, cfConfig, onConfigUpdated, onRequestConfirm, onNotify }: Props) {
  // Credential & default config form
  const [apiToken, setApiToken] = useState('')
  const [defaultZoneId, setDefaultZoneId] = useState('')
  const [defaultZoneName, setDefaultZoneName] = useState('')
  const [defaultProxied, setDefaultProxied] = useState(false)
  const [savingCfg, setSavingCfg] = useState(false)
  const [testingCfg, setTestingCfg] = useState(false)

  // Zones & Records
  const [zones, setZones] = useState<CloudflareZone[]>([])
  const [activeZoneId, setActiveZoneId] = useState('')
  const [records, setRecords] = useState<CloudflareDNSRecord[]>([])
  const [loadingZones, setLoadingZones] = useState(false)
  const [loadingRecords, setLoadingRecords] = useState(false)
  const [search, setSearch] = useState('')

  // Quick Upsert Record form
  const [recDomain, setRecDomain] = useState('')
  const [recType, setRecType] = useState<'A' | 'AAAA' | 'CNAME' | 'TXT'>('A')
  const [recHostId, setRecHostId] = useState('')
  const [recContent, setRecContent] = useState('')
  const [recProxied, setRecProxied] = useState(false)
  const [upserting, setUpserting] = useState(false)
  const [togglingId, setTogglingId] = useState<string | null>(null)

  useEffect(() => {
    if (!cfConfig) return
    setDefaultZoneId(cfConfig.default_zone_id || '')
    setDefaultZoneName(cfConfig.default_zone_name || '')
    setDefaultProxied(Boolean(cfConfig.default_proxied))
    setRecProxied(Boolean(cfConfig.default_proxied))
  }, [cfConfig])

  useEffect(() => {
    if (hosts.length > 0 && !recHostId && !recContent) {
      setRecHostId(hosts[0].id)
      setRecContent(hosts[0].host)
    }
  }, [hosts, recHostId, recContent])

  const loadZones = useCallback(async () => {
    if (!cfConfig?.configured) return
    setLoadingZones(true)
    try {
      const list = await api<CloudflareZone[]>('/api/cloudflare/zones')
      setZones(list)
      setActiveZoneId((cur) => {
        if (cur && list.some((z) => z.id === cur)) return cur
        if (cfConfig.default_zone_id && list.some((z) => z.id === cfConfig.default_zone_id)) {
          return cfConfig.default_zone_id
        }
        return list[0]?.id || ''
      })
    } catch (e: any) {
      onNotify('拉取 Cloudflare 域名列表失败: ' + e.message, true)
    } finally {
      setLoadingZones(false)
    }
  }, [cfConfig?.configured, cfConfig?.default_zone_id, onNotify])

  const loadRecords = useCallback(
    async (zoneId: string) => {
      if (!zoneId) {
        setRecords([])
        return
      }
      setLoadingRecords(true)
      try {
        const list = await api<CloudflareDNSRecord[]>(`/api/cloudflare/zones/${zoneId}/records`)
        setRecords(list)
      } catch (e: any) {
        onNotify('拉取 DNS 记录失败: ' + e.message, true)
      } finally {
        setLoadingRecords(false)
      }
    },
    [onNotify],
  )

  useEffect(() => {
    if (cfConfig?.configured) {
      loadZones()
    } else {
      setZones([])
      setRecords([])
    }
  }, [cfConfig?.configured, loadZones])

  useEffect(() => {
    if (activeZoneId) {
      loadRecords(activeZoneId)
    }
  }, [activeZoneId, loadRecords])

  const testToken = async () => {
    setTestingCfg(true)
    try {
      const res = await api<{ ok: boolean; zones: CloudflareZone[] }>('/api/cloudflare/test', {
        method: 'POST',
        body: JSON.stringify({ api_token: apiToken }),
      })
      setZones(res.zones || [])
      if (res.zones?.length > 0 && !defaultZoneId) {
        setDefaultZoneId(res.zones[0].id)
        setDefaultZoneName(res.zones[0].name)
        setActiveZoneId(res.zones[0].id)
      }
      onNotify(`连接成功！发现 ${res.zones?.length || 0} 个托管域名 Zone`)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setTestingCfg(false)
    }
  }

  const saveConfig = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingCfg(true)
    try {
      const chosenZone = zones.find((z) => z.id === defaultZoneId)
      await api<CloudflareConfig>('/api/cloudflare/config', {
        method: 'PUT',
        body: JSON.stringify({
          api_token: apiToken,
          default_zone_id: defaultZoneId,
          default_zone_name: chosenZone?.name || defaultZoneName,
          default_proxied: defaultProxied,
        }),
      })
      setApiToken('')
      onConfigUpdated()
      onNotify('Cloudflare 配置已加密保存')
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSavingCfg(false)
    }
  }

  const clearToken = () => {
    onRequestConfirm({
      title: '清除 Cloudflare API Token',
      description: '确定清除本地已加密保存的 Cloudflare API Token 吗？清除后将无法自动同步域名 DNS 记录。',
      confirmLabel: '确认清除',
      danger: true,
      onConfirm: async () => {
        await api('/api/cloudflare/config', {
          method: 'PUT',
          body: JSON.stringify({ clear_token: true }),
        })
        setApiToken('')
        setZones([])
        setRecords([])
        onConfigUpdated()
        onNotify('已清除 Cloudflare Token')
      },
    })
  }

  const upsertRecord = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!recDomain.trim() || !recContent.trim()) {
      onNotify('请填写域名与目标 IP/值', true)
      return
    }
    setUpserting(true)
    try {
      const res = await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
        method: 'POST',
        body: JSON.stringify({
          zone_id: activeZoneId,
          domain: recDomain.trim(),
          type: recType,
          content: recContent.trim(),
          proxied: recProxied,
        }),
      })
      onNotify(
        `DNS ${res.action === 'created' ? '已创建' : '已更新'}：${res.record.name} (${res.record.type}) → ${res.record.content}`,
      )
      setRecDomain('')
      if (res.zone?.id) {
        setActiveZoneId(res.zone.id)
        loadRecords(res.zone.id)
      }
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setUpserting(false)
    }
  }

  const toggleProxied = async (rec: CloudflareDNSRecord) => {
    if (!rec.proxiable) return
    setTogglingId(rec.id)
    try {
      await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
        method: 'POST',
        body: JSON.stringify({
          zone_id: activeZoneId || rec.zone_id,
          domain: rec.name,
          type: rec.type,
          content: rec.content,
          proxied: !rec.proxied,
          ttl: rec.ttl,
        }),
      })
      onNotify(`${rec.name} 已切换为 ${!rec.proxied ? '小黄云代理 (Proxied)' : '仅 DNS 直连 (灰云)'}`)
      loadRecords(activeZoneId || rec.zone_id)
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setTogglingId(null)
    }
  }

  const deleteRecord = (rec: CloudflareDNSRecord) => {
    onRequestConfirm({
      title: `删除 DNS 记录 · ${rec.name}`,
      description: `确定从 Cloudflare 删除记录 ${rec.name} (${rec.type} → ${rec.content}) 吗？`,
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/cloudflare/zones/${activeZoneId || rec.zone_id}/records/${rec.id}`, {
            method: 'DELETE',
          })
          onNotify(`已删除 ${rec.name}`)
          loadRecords(activeZoneId || rec.zone_id)
        } catch (err: any) {
          onNotify(err.message, true)
        }
      },
    })
  }

  const activeZone = zones.find((z) => z.id === activeZoneId)
  const hostByIP = new Map(hosts.map((h) => [h.host.trim(), h]))

  const filteredRecords = records.filter((r) => {
    const q = search.trim().toLowerCase()
    if (!q) return true
    return (
      r.name.toLowerCase().includes(q) ||
      r.content.toLowerCase().includes(q) ||
      r.type.toLowerCase().includes(q)
    )
  })

  return (
    <div className="space-y-6">
      <PageHeader
        title="Cloudflare DNS"
        description="配置 API Token 后，可以在这里管理域名解析；「快速部署」和「Caddy 编排」也会自动创建或更新 A 记录。"
        actions={
          cfConfig?.configured && (
            <Pill tone="ok" dot>
              Token 已配置 · <span className="font-mono">{cfConfig.token_masked}</span>
            </Pill>
          )
        }
      />

      {/* API Token & Default Settings */}
      <form
        onSubmit={saveConfig}
        className="ui-card overflow-hidden"
      >
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-hairline-soft px-5 py-3.5">
          <div>
            <h2 className="text-sm font-semibold text-ink">API 凭证</h2>
            <p className="mt-0.5 text-[12px] text-muted">Token 以 AES-256-GCM 加密保存在本地，不会明文落盘。</p>
          </div>
          <span className="flex items-center gap-1.5 text-[12px] text-muted">
            所需权限 <Tag mono>Zone:Zone:Read</Tag> <Tag mono>Zone:DNS:Edit</Tag>
          </span>
        </div>
        <div className="space-y-4 p-5">

        <div className="grid grid-cols-1 items-end gap-3 lg:grid-cols-12">
          <div className="lg:col-span-5">
            <label className="ui-label">
              API Token {cfConfig?.configured ? '（留空保持当前 Token）' : '*'}
            </label>
            <input
              type="password"
              value={apiToken}
              onChange={(e) => setApiToken(e.target.value)}
              placeholder={cfConfig?.configured ? `已配置 ${cfConfig.token_masked}` : '粘贴 Cloudflare API Token'}
              className="ui-input font-mono"
            />
          </div>

          <div className="lg:col-span-3">
            <label className="ui-label">默认主域名 Zone</label>
            <select
              value={defaultZoneId}
              onChange={(e) => {
                const zid = e.target.value
                setDefaultZoneId(zid)
                setDefaultZoneName(zones.find((z) => z.id === zid)?.name || '')
              }}
              className="ui-select"
            >
              <option value="">自动按域名后缀匹配</option>
              {zones.map((z) => (
                <option key={z.id} value={z.id}>
                  {z.name}
                </option>
              ))}
            </select>
          </div>

          <div className="lg:col-span-4">
            <label className="ui-btn ui-btn-lg w-full cursor-pointer">
              <input
                type="checkbox"
                checked={defaultProxied}
                onChange={(e) => setDefaultProxied(e.target.checked)}
                className="shrink-0"
              />
              <span className="truncate">默认开启 Cloudflare 小黄云 (Proxied)</span>
            </label>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <div className="text-[12px] text-muted">
            提示：开启小黄云可隐藏源站 IP 并提供 CDN/HTTPS；如需直连或 8443 端口可关闭小黄云（灰云仅 DNS）。
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {cfConfig?.configured && (
              <button
                type="button"
                onClick={clearToken}
                className="ui-btn !text-tone-error whitespace-nowrap"
              >
                清除 Token
              </button>
            )}
            <button
              type="button"
              disabled={testingCfg || (!apiToken && !cfConfig?.configured)}
              onClick={testToken}
              className="ui-btn whitespace-nowrap disabled:opacity-40"
            >
              {testingCfg ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              测试连接并拉取域名
            </button>
            <button
              type="submit"
              disabled={savingCfg}
              className="ui-btn ui-btn-primary"
            >
              {savingCfg && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存配置
            </button>
          </div>
        </div>
        </div>
      </form>

      {/* Quick Bind Domain -> Managed Host */}
      {cfConfig?.configured && (
        <>
          <form
            onSubmit={upsertRecord}
            className="ui-card space-y-4 p-5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 font-semibold text-ink">
                
                <span>快速新增 / 更新 DNS 解析记录（可一键关联平台已托管机器 IP）</span>
              </div>
              {activeZone && (
                <span className="font-mono text-[12px] text-tone-warn">当前根域名：{activeZone.name}</span>
              )}
            </div>

            <div className="grid grid-cols-1 items-end gap-2.5 lg:grid-cols-12">
              <div className="lg:col-span-3">
                <label className="ui-label">域名 / 子域名前缀 *</label>
                <input
                  required
                  value={recDomain}
                  onChange={(e) => setRecDomain(e.target.value)}
                  placeholder={activeZone ? `如 api 或 api.${activeZone.name}` : '如 coin.tping.life'}
                  className="ui-input font-mono"
                />
              </div>

              <div className="lg:col-span-2">
                <label className="ui-label">记录类型</label>
                <select
                  value={recType}
                  onChange={(e) => setRecType(e.target.value as any)}
                  className="ui-select font-mono"
                >
                  <option value="A">A (IPv4)</option>
                  <option value="AAAA">AAAA (IPv6)</option>
                  <option value="CNAME">CNAME</option>
                  <option value="TXT">TXT</option>
                </select>
              </div>

              <div className="lg:col-span-3">
                <label className="ui-label">关联平台机器（自动填 IP）</label>
                <select
                  value={recHostId}
                  onChange={(e) => {
                    const hid = e.target.value
                    setRecHostId(hid)
                    const h = hosts.find((x) => x.id === hid)
                    if (h) {
                      if (isPrivateIP(h.host) && h.jump_host_id) {
                        const jump = hosts.find((x) => x.id === h.jump_host_id)
                        if (jump && !isPrivateIP(jump.host)) {
                          setRecContent(jump.host)
                          onNotify(`检测到 ${h.name} 为内网 IP，已自动填入其跳板机 ${jump.name} 的公网 IP (${jump.host})`)
                          return
                        }
                      }
                      setRecContent(h.host)
                    }
                  }}
                  className="ui-select"
                >
                  <option value="">手动输入目标值</option>
                  {hosts.map((h) => (
                    <option key={h.id} value={h.id}>
                      {h.name} ({h.host})
                    </option>
                  ))}
                </select>
              </div>

              <div className="lg:col-span-2">
                <label className="ui-label">目标 IP / 记录值 *</label>
                <input
                  required
                  value={recContent}
                  onChange={(e) => {
                    setRecContent(e.target.value)
                    setRecHostId('')
                  }}
                  placeholder="119.28.159.107"
                  className="ui-input font-mono"
                />
              </div>

              <div className="lg:col-span-2">
                <button
                  type="submit"
                  disabled={upserting}
                  className="ui-btn ui-btn-primary w-full"
                >
                  {upserting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Globe className="h-3.5 w-3.5" />}
                  创建 / 更新
                </button>
              </div>
            </div>

            {(recType === 'A' || recType === 'AAAA' || recType === 'CNAME') && (
              <label className="inline-flex cursor-pointer items-center gap-2 text-body">
                <input
                  type="checkbox"
                  checked={recProxied}
                  onChange={(e) => setRecProxied(e.target.checked)}
                  className=""
                />
                <span>开启小黄云代理 (Cloudflare Proxy)</span>
              </label>
            )}
          </form>

          {/* Zones Tabs & DNS Records Table */}
          <div className="ui-card overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-hairline-soft px-4 py-3">
              <div className="flex flex-wrap items-center gap-2">
                {loadingZones ? (
                  <span className="flex items-center gap-1.5 text-xs text-muted">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" /> 加载域名中...
                  </span>
                ) : zones.length === 0 ? (
                  <span className="text-xs text-muted">当前 Token 下没有可用的 Zone</span>
                ) : (
                  zones.map((z) => (
                    <button
                      key={z.id}
                      onClick={() => setActiveZoneId(z.id)}
                      className={`h-8 rounded-md px-3 text-[13px] transition-colors ${
                        activeZoneId === z.id ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:bg-surface hover:text-ink'
                      }`}
                    >
                      {z.name}
                    </button>
                  ))
                )}
              </div>

              <div className="flex items-center gap-2">
                <div className="relative">
                  <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-muted" />
                  <input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="过滤域名 / IP / 类型..."
                    className="ui-input-sm w-56 pl-8"
                  />
                </div>
                <button
                  onClick={() => activeZoneId && loadRecords(activeZoneId)}
                  disabled={loadingRecords || !activeZoneId}
                  className="ui-btn"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${loadingRecords ? 'animate-spin' : ''}`} /> 刷新
                </button>
              </div>
            </div>

            <div className="overflow-x-auto">
              <table className="ui-table min-w-[760px]">
                <thead>
                  <tr>
                    <th className="whitespace-nowrap">类型</th>
                    <th className="whitespace-nowrap">域名 (Name)</th>
                    <th className="whitespace-nowrap">目标值 (Content)</th>
                    <th className="whitespace-nowrap">代理状态 (点按切换)</th>
                    <th className="whitespace-nowrap text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {loadingRecords ? (
                    <tr>
                      <td colSpan={5} className="px-4 py-10 text-center text-muted">
                        <Loader2 className="mx-auto mb-2 h-5 w-5 animate-spin text-muted" />
                        正在拉取 Cloudflare DNS 记录...
                      </td>
                    </tr>
                  ) : filteredRecords.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="px-4 py-10 text-center text-muted">
                        暂无匹配的 DNS 记录
                      </td>
                    </tr>
                  ) : (
                    filteredRecords.map((rec) => {
                      const matchedHost = hostByIP.get(rec.content.trim())
                      return (
                        <tr key={rec.id}>
                          <td>
                            <span className="inline-block rounded border border-hairline px-1.5 font-mono text-[11px] font-medium leading-[18px] text-body">
                              {rec.type}
                            </span>
                          </td>
                          <td className="max-w-[260px] truncate font-mono text-ink" title={rec.name}>
                            {rec.name}
                          </td>
                          <td>
                            <div className="flex items-center gap-2">
                              <span className="max-w-[240px] truncate font-mono text-body" title={rec.content}>
                                {rec.content}
                              </span>
                              {matchedHost && (
                                <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-tone-ok-soft px-2 py-0.5 text-[11px] text-tone-ok">
                                  <Server className="h-2.5 w-2.5" /> {matchedHost.name}
                                </span>
                              )}
                            </div>
                          </td>
                          <td>
                            {rec.proxiable ? (
                              <button
                                disabled={togglingId === rec.id}
                                onClick={() => toggleProxied(rec)}
                                className={`inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-[12px] font-medium transition ${
                                  rec.proxied
                                    ? 'bg-tone-warn-soft text-tone-warn hover:opacity-90/30'
                                    : 'bg-surface-strong text-muted hover:bg-surface-strong hover:text-ink'
                                }`}
                              >
                                {togglingId === rec.id ? (
                                  <Loader2 className="h-3 w-3 animate-spin" />
                                ) : rec.proxied ? (
                                  <Cloud className="h-3 w-3" />
                                ) : (
                                  <CloudOff className="h-3 w-3" />
                                )}
                                {rec.proxied ? '小黄云代理' : '仅 DNS (直连)'}
                              </button>
                            ) : (
                              <span className="text-muted">—</span>
                            )}
                          </td>
                          <td className="text-right">
                            <button
                              onClick={() => deleteRecord(rec)}
                              className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
                              title="删除记录"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </td>
                        </tr>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </div>
  )
}
