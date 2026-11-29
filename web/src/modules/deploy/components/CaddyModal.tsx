import { useEffect, useState } from 'react'
import { CheckCircle2, Cloud, Code2, Globe, Loader2, Lock, Plus, Sparkles, Trash2, X } from 'lucide-react'
import { api, getCaddyFileKey, isPrivateIP } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { CaddyConfig, CloudflareConfig, CloudflareUpsertResult, Deployment } from '../../../types'

interface Props {
  deployment: Deployment | null
  cfConfig: CloudflareConfig | null
  onClose: () => void
  onSaved: () => void
  onOpenCloudflare?: () => void
}

const defaultCaddy = (dep: Deployment): CaddyConfig => ({
  mode: dep.caddy_config?.mode || 'port',
  listen_addr: dep.caddy_config?.listen_addr || ':8080',
  enable_gzip: dep.caddy_config?.enable_gzip ?? true,
  serve_static: dep.caddy_config?.serve_static ?? dep.process_mode === 'static',
  static_sub: dep.caddy_config?.static_sub || '',
  spa_fallback: dep.caddy_config?.spa_fallback ?? true,
  browse_files: dep.caddy_config?.browse_files ?? false,
  upstreams: dep.caddy_config?.upstreams || [],
  max_body_size: dep.caddy_config?.max_body_size || '',
  enable_cors: dep.caddy_config?.enable_cors ?? false,
  enable_access_log: dep.caddy_config?.enable_access_log ?? false,
  basic_auth_user: dep.caddy_config?.basic_auth_user || '',
  basic_auth_pass: dep.caddy_config?.basic_auth_pass || '',
  custom_headers: dep.caddy_config?.custom_headers || [],
  extra_directives: dep.caddy_config?.extra_directives || '',
  use_raw: dep.caddy_config?.use_raw || false,
  raw_snippet: dep.caddy_config?.raw_snippet || '',
})

export function CaddyModal({ deployment, cfConfig, onClose, onSaved, onOpenCloudflare }: Props) {
  const [enabled, setEnabled] = useState(true)
  const [cfg, setCfg] = useState<CaddyConfig | null>(null)
  const [preview, setPreview] = useState('')
  const [applying, setApplying] = useState(false)
  const [resultMsg, setResultMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [syncCF, setSyncCF] = useState(false)
  const [cfProxied, setCFProxied] = useState(false)
  const [useJumpIP, setUseJumpIP] = useState(true)
  const [syncingDNSOnly, setSyncingDNSOnly] = useState(false)

  useEscape(Boolean(deployment) && !applying, onClose)

  useEffect(() => {
    if (!deployment) return
    setEnabled(Boolean(deployment.caddy_enabled))
    setCfg(defaultCaddy(deployment))
    setResultMsg(null)
    setSyncCF(Boolean(cfConfig?.configured) && !isPrivateIP(deployment.host_address))
    setCFProxied(Boolean(cfConfig?.default_proxied))
    setUseJumpIP(true)
  }, [deployment, cfConfig?.configured, cfConfig?.default_proxied])

  useEffect(() => {
    if (!deployment || !cfg) return
    const timer = setTimeout(() => {
      api<{ snippet: string }>(`/api/deployments/${deployment.id}/caddy/preview`, {
        method: 'POST',
        body: JSON.stringify({ caddy_config: cfg }),
      })
        .then((res) => setPreview(res.snippet))
        .catch(() => {})
    }, 150)
    return () => clearTimeout(timer)
  }, [deployment, cfg])

  if (!deployment || !cfg) return null

  const applyPreset = (kind: 'backend' | 'spa' | 'bypass443_https' | 'bypass443_http') => {
    const cleanDomain = (cfg.listen_addr || 'app.example.com')
      .replace(/^https?:\/\//, '')
      .replace(/:\d+$/, '')
    if (kind === 'backend') {
      setCfg({
        ...cfg,
        use_raw: false,
        serve_static: false,
        upstreams: [{ path: '/', target: '127.0.0.1:8080', strip_prefix: false, websocket: true }],
      })
    } else if (kind === 'spa') {
      setCfg({
        ...cfg,
        use_raw: false,
        serve_static: true,
        spa_fallback: true,
        upstreams: [{ path: '/api/*', target: '127.0.0.1:8080', strip_prefix: false, websocket: false }],
      })
    } else if (kind === 'bypass443_https') {
      setCfg({
        ...cfg,
        use_raw: false,
        mode: 'domain_custom_https',
        listen_addr: `${cleanDomain || 'app.example.com'}:8443`,
      })
    } else if (kind === 'bypass443_http') {
      setCfg({
        ...cfg,
        use_raw: false,
        mode: 'domain_http',
        listen_addr: cleanDomain || 'app.example.com',
      })
    }
  }

  const isDomainMode = cfg.mode === 'domain' || cfg.mode === 'domain_http' || cfg.mode === 'domain_custom_https'
  const cleanDomain = (cfg.listen_addr || '')
    .trim()
    .replace(/^https?:\/\//, '')
    .replace(/\/.*$/, '')
    .replace(/:\d+$/, '')

  const upsertDNSNow = async (): Promise<string> => {
    const res = await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
      method: 'POST',
      body: JSON.stringify({
        domain: cleanDomain,
        host_id: deployment.host_id,
        use_jump_ip: useJumpIP,
        proxied: cfProxied,
        comment: `Dashbord Caddy (${deployment.project_name} @ ${deployment.host_name})`,
      }),
    })
    return `Cloudflare DNS ${res.action === 'created' ? '已新建' : '已更新'}: ${res.record.name} (${res.record.type} → ${res.record.content}, ${res.record.proxied ? '小黄云代理' : '仅DNS直连'})`
  }

  const handleSyncDNSOnly = async () => {
    if (!cleanDomain) {
      setResultMsg({ ok: false, text: '请先填写监听域名' })
      return
    }
    setSyncingDNSOnly(true)
    setResultMsg(null)
    try {
      const msg = await upsertDNSNow()
      setResultMsg({ ok: true, text: msg })
    } catch (e: any) {
      setResultMsg({ ok: false, text: 'Cloudflare DNS 同步失败: ' + e.message })
    } finally {
      setSyncingDNSOnly(false)
    }
  }

  const applyCaddy = async () => {
    setApplying(true)
    setResultMsg(null)
    try {
      const steps: string[] = []
      if (enabled && syncCF && cfConfig?.configured && isDomainMode && cleanDomain) {
        const dnsMsg = await upsertDNSNow()
        steps.push(dnsMsg)
      }
      const res = await api<{ logs: string[] }>(`/api/deployments/${deployment.id}/caddy/apply`, {
        method: 'POST',
        body: JSON.stringify({ caddy_enabled: enabled, caddy_config: cfg }),
      })
      steps.push(...res.logs)
      setResultMsg({ ok: true, text: steps.join(' -> ') })
      onSaved()
    } catch (e: any) {
      setResultMsg({ ok: false, text: e.message })
    } finally {
      setApplying(false)
    }
  }

  const headers = cfg.custom_headers || []

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div className="flex max-h-[92vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-slate-900 shadow-2xl">
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-slate-800 px-5 py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Globe className="h-4 w-4 shrink-0 text-cyan-400" />
            <span className="truncate font-semibold text-slate-100">
              Caddy 站点编排 · {deployment.project_name} @ {deployment.host_name}
              {deployment.instance_name ? ` (${deployment.instance_name})` : ''}
            </span>
            <span className="hidden shrink-0 rounded bg-slate-800 px-2 py-0.5 font-mono text-[11px] text-slate-400 sm:inline-block">
              /etc/caddy/conf.d/{getCaddyFileKey(deployment)}.caddy
            </span>
          </div>
          <button onClick={onClose} className="shrink-0 rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 overflow-hidden p-5 lg:grid-cols-12">
          {/* Left: Rich Visual Form */}
          <div className="min-h-0 space-y-4 overflow-y-auto pr-1 lg:col-span-7">
            <div className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 px-3.5 py-2.5">
              <div>
                <div className="text-sm font-medium text-slate-200">启用 Caddy 托管该站点</div>
                <div className="text-[11px] text-slate-400">校验或重载失败时均自动回滚旧配置并回显详细原因</div>
              </div>
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
                className="h-4 w-4 accent-cyan-500"
              />
            </div>

            {/* Quick presets + Raw toggle */}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="flex items-center gap-1 text-[11px] text-slate-400">
                  <Sparkles className="h-3 w-3 text-cyan-400" /> 场景预设：
                </span>
                <button
                  type="button"
                  onClick={() => applyPreset('backend')}
                  className="rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:border-cyan-500/50"
                >
                  纯后端反代+WS
                </button>
                <button
                  type="button"
                  onClick={() => applyPreset('spa')}
                  className="rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:border-cyan-500/50"
                >
                  前端SPA+API
                </button>
                <button
                  type="button"
                  onClick={() => applyPreset('bypass443_https')}
                  className="rounded border border-amber-500/35 bg-amber-500/10 px-2 py-1 text-[11px] text-amber-300 hover:bg-amber-500/20"
                  title="443 被 xray/nginx 占用时，使用域名+8443端口并自动申请 HTTPS 证书"
                >
                  避开443 (域名:8443)
                </button>
                <button
                  type="button"
                  onClick={() => applyPreset('bypass443_http')}
                  className="rounded border border-amber-500/35 bg-amber-500/10 px-2 py-1 text-[11px] text-amber-300 hover:bg-amber-500/20"
                  title="仅走 80 端口 HTTP"
                >
                  避开443 (域名HTTP)
                </button>
              </div>
              <div className="flex rounded-lg border border-slate-700 bg-slate-950 p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setCfg({ ...cfg, use_raw: false })}
                  className={`rounded-md px-2.5 py-1 ${!cfg.use_raw ? 'bg-indigo-600 text-white' : 'text-slate-400'}`}
                >
                  可视化表单
                </button>
                <button
                  type="button"
                  onClick={() => setCfg({ ...cfg, use_raw: true, raw_snippet: cfg.raw_snippet || preview })}
                  className={`flex items-center gap-1 rounded-md px-2.5 py-1 ${cfg.use_raw ? 'bg-indigo-600 text-white' : 'text-slate-400'}`}
                >
                  <Code2 className="h-3 w-3" /> 手写模式
                </button>
              </div>
            </div>

            {!cfg.use_raw ? (
              <div className="space-y-3.5 text-xs">
                {/* Protocol & Listen Address */}
                <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                  <div>
                    <label className="ui-label">访问协议与端口模式</label>
                    <select
                      value={cfg.mode}
                      onChange={(e) => setCfg({ ...cfg, mode: e.target.value as any })}
                      className="ui-select"
                    >
                      <option value="domain">公网域名自动 HTTPS (占用 443)</option>
                      <option value="domain_custom_https">域名自定义 HTTPS 端口 (如 :8443，避开 443)</option>
                      <option value="domain_http">域名仅 HTTP (仅走 80，避开 443)</option>
                      <option value="port">纯端口 / 内网 IP (http://:端口)</option>
                      <option value="internal_tls">内网自签 HTTPS (tls internal)</option>
                    </select>
                  </div>
                  <div>
                    <label className="ui-label">监听域名 / 地址端口</label>
                    <input
                      value={cfg.listen_addr}
                      onChange={(e) => setCfg({ ...cfg, listen_addr: e.target.value })}
                      placeholder={
                        cfg.mode === 'domain_custom_https'
                          ? 'coin.tping.life:8443'
                          : cfg.mode === 'domain' || cfg.mode === 'domain_http'
                          ? 'coin.tping.life'
                          : ':8090'
                      }
                      className="ui-input font-mono"
                    />
                  </div>
                </div>

                {/* Cloudflare DNS Integration Strip */}
                {isDomainMode && (
                  <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5 font-medium text-amber-200">
                        <Cloud className="h-3.5 w-3.5 text-amber-400" />
                        <span>Cloudflare DNS 自动解析</span>
                        {deployment.host_address && (
                          <span className="font-mono text-[11px] text-amber-300/80">
                            → 目标机 {deployment.host_address}
                          </span>
                        )}
                      </div>
                      {cfConfig?.configured ? (
                        <button
                          type="button"
                          disabled={syncingDNSOnly || !cleanDomain}
                          onClick={handleSyncDNSOnly}
                          className="flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-[11px] font-medium text-amber-200 hover:bg-amber-500/25 disabled:opacity-40"
                        >
                          {syncingDNSOnly ? <Loader2 className="h-3 w-3 animate-spin" /> : <Cloud className="h-3 w-3" />}
                          立即同步 DNS
                        </button>
                      ) : (
                        onOpenCloudflare && (
                          <button
                            type="button"
                            onClick={() => {
                              onClose()
                              onOpenCloudflare()
                            }}
                            className="text-[11px] text-amber-300 underline hover:text-amber-200"
                          >
                            去配置 Cloudflare Token →
                          </button>
                        )
                      )}
                    </div>
                    {cfConfig?.configured ? (
                      <div className="flex flex-wrap items-center gap-4 text-[11px] text-slate-300">
                        <label className="flex cursor-pointer items-center gap-1.5">
                          <input
                            type="checkbox"
                            checked={syncCF}
                            onChange={(e) => setSyncCF(e.target.checked)}
                            className="accent-amber-500"
                          />
                          生效 Caddy 前自动创建/更新此域名 A 记录
                        </label>
                         <label className="flex cursor-pointer items-center gap-1.5">
                           <input
                             type="checkbox"
                             checked={cfProxied}
                             onChange={(e) => setCFProxied(e.target.checked)}
                             className="accent-amber-500"
                           />
                           开启小黄云代理 (Proxied)
                         </label>
                         {isPrivateIP(deployment.host_address) && (
                           <label className="flex cursor-pointer items-center gap-1.5 text-amber-300">
                             <input
                               type="checkbox"
                               checked={useJumpIP}
                               onChange={(e) => setUseJumpIP(e.target.checked)}
                               className="accent-amber-500"
                             />
                             目标机为内网 IP，改用跳板机公网 IP 解析
                           </label>
                         )}
                       </div>
                    ) : (
                      <div className="text-[11px] text-slate-400">
                        配置 Cloudflare API Token 后，可在这里一键自动把域名解析到目标机器 IP，无需切去 Cloudflare 后台手动建记录。
                      </div>
                    )}
                  </div>
                )}

                {/* Reverse Proxy Upstreams */}
                <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
                  <div className="flex items-center justify-between">
                    <span className="font-medium text-slate-200">反向代理规则 (reverse_proxy)</span>
                    <button
                      type="button"
                      onClick={() =>
                        setCfg({
                          ...cfg,
                          upstreams: [
                            ...cfg.upstreams,
                            { path: cfg.serve_static ? '/api/*' : '/', target: '127.0.0.1:8080', strip_prefix: false, websocket: true },
                          ],
                        })
                      }
                      className="flex items-center gap-1 rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:bg-slate-700"
                    >
                      <Plus className="h-3 w-3" /> 添加反代
                    </button>
                  </div>
                  {cfg.upstreams.length === 0 ? (
                    <div className="text-[11px] text-slate-500">未添加反代规则（纯后端服务请点右上角添加 `/` → `127.0.0.1:端口`）</div>
                  ) : (
                    cfg.upstreams.map((up, idx) => (
                      <div key={idx} className="space-y-2 rounded-lg border border-slate-800 bg-slate-900/80 p-2.5">
                        <div className="flex items-center gap-2">
                          <input
                            value={up.path}
                            onChange={(e) => {
                              const next = [...cfg.upstreams]
                              next[idx] = { ...up, path: e.target.value }
                              setCfg({ ...cfg, upstreams: next })
                            }}
                            placeholder="/ 或 /api/*"
                            className="w-1/3 rounded border border-slate-700 bg-slate-950 px-2 py-1 font-mono text-slate-100"
                          />
                          <span className="text-slate-500">→</span>
                          <input
                            value={up.target}
                            onChange={(e) => {
                              const next = [...cfg.upstreams]
                              next[idx] = { ...up, target: e.target.value }
                              setCfg({ ...cfg, upstreams: next })
                            }}
                            placeholder="127.0.0.1:8080"
                            className="flex-1 rounded border border-slate-700 bg-slate-950 px-2 py-1 font-mono text-slate-100"
                          />
                          <button
                            type="button"
                            onClick={() => setCfg({ ...cfg, upstreams: cfg.upstreams.filter((_, i) => i !== idx) })}
                            className="p-1 text-slate-500 hover:text-rose-400"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                        <div className="flex flex-wrap gap-4 text-[11px] text-slate-400">
                          <label className="flex items-center gap-1.5">
                            <input
                              type="checkbox"
                              checked={up.strip_prefix}
                              onChange={(e) => {
                                const next = [...cfg.upstreams]
                                next[idx] = { ...up, strip_prefix: e.target.checked }
                                setCfg({ ...cfg, upstreams: next })
                              }}
                              className="accent-cyan-500"
                            />
                            剥离匹配前缀 (handle_path)
                          </label>
                          <label className="flex items-center gap-1.5">
                            <input
                              type="checkbox"
                              checked={Boolean(up.websocket)}
                              onChange={(e) => {
                                const next = [...cfg.upstreams]
                                next[idx] = { ...up, websocket: e.target.checked }
                                setCfg({ ...cfg, upstreams: next })
                              }}
                              className="accent-cyan-500"
                            />
                            WebSocket / SSE 实时流优化 (flush_interval -1)
                          </label>
                        </div>
                      </div>
                    ))
                  )}
                </div>

                {/* Static File Hosting */}
                <div className="space-y-2.5 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
                  <label className="flex items-center gap-2 font-medium text-slate-200">
                    <input
                      type="checkbox"
                      checked={cfg.serve_static}
                      onChange={(e) => setCfg({ ...cfg, serve_static: e.target.checked })}
                      className="accent-cyan-500"
                    />
                    托管前端静态资源（根目录 {deployment.remote_dir}/current）
                  </label>
                  {cfg.serve_static && (
                    <div className="grid grid-cols-1 items-end gap-2.5 pl-5 sm:grid-cols-3">
                      <div>
                        <label className="ui-label">子目录（可选）</label>
                        <input
                          value={cfg.static_sub}
                          onChange={(e) => setCfg({ ...cfg, static_sub: e.target.value })}
                          placeholder="留空即 current"
                          className="ui-input ui-input-sm font-mono"
                        />
                      </div>
                      <label className="flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 text-slate-300">
                        <input
                          type="checkbox"
                          checked={cfg.spa_fallback}
                          onChange={(e) => setCfg({ ...cfg, spa_fallback: e.target.checked })}
                          className="accent-cyan-500"
                        />
                        <span className="whitespace-nowrap">SPA 路由兜底</span>
                      </label>
                      <label className="flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 text-slate-300">
                        <input
                          type="checkbox"
                          checked={Boolean(cfg.browse_files)}
                          onChange={(e) => setCfg({ ...cfg, browse_files: e.target.checked })}
                          className="accent-cyan-500"
                        />
                        <span className="whitespace-nowrap">允许目录列表</span>
                      </label>
                    </div>
                  )}
                </div>

                {/* Common Enhancements: Compression, Upload Limit, CORS, Access Log */}
                <div className="grid grid-cols-2 gap-3 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
                  <div className="space-y-2">
                    <label className="flex items-center gap-2 text-slate-200">
                      <input
                        type="checkbox"
                        checked={cfg.enable_gzip ?? true}
                        onChange={(e) => setCfg({ ...cfg, enable_gzip: e.target.checked })}
                        className="accent-cyan-500"
                      />
                      启用响应压缩 (encode zstd gzip)
                    </label>
                    <label className="flex items-center gap-2 text-slate-200">
                      <input
                        type="checkbox"
                        checked={Boolean(cfg.enable_cors)}
                        onChange={(e) => setCfg({ ...cfg, enable_cors: e.target.checked })}
                        className="accent-cyan-500"
                      />
                      自动注入 CORS 跨域响应头
                    </label>
                    <label className="flex items-center gap-2 text-slate-200">
                      <input
                        type="checkbox"
                        checked={Boolean(cfg.enable_access_log)}
                        onChange={(e) => setCfg({ ...cfg, enable_access_log: e.target.checked })}
                        className="accent-cyan-500"
                      />
                      开启独立访问日志 (/var/log/caddy)
                    </label>
                  </div>
                  <div>
                    <label className="ui-label">最大请求体限制 (request_body max_size)</label>
                    <input
                      value={cfg.max_body_size || ''}
                      onChange={(e) => setCfg({ ...cfg, max_body_size: e.target.value })}
                      placeholder="留空不限制，如 50MB / 200MB"
                      className="ui-input font-mono"
                    />
                  </div>
                </div>

                {/* Optional Basic Auth */}
                <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
                  <div className="flex items-center gap-1.5 font-medium text-slate-200">
                    <Lock className="h-3.5 w-3.5 text-amber-400" />
                    网关 Basic Auth 密码保护（可选，填明文自动转 bcrypt 哈希并加密落盘）
                  </div>
                  <div className="grid grid-cols-2 gap-2.5">
                    <input
                      value={cfg.basic_auth_user || ''}
                      onChange={(e) => setCfg({ ...cfg, basic_auth_user: e.target.value })}
                      placeholder="用户名（如 admin，留空关闭）"
                      className="ui-input font-mono"
                    />
                    <input
                      type="password"
                      value={cfg.basic_auth_pass || ''}
                      onChange={(e) => setCfg({ ...cfg, basic_auth_pass: e.target.value })}
                      placeholder="访问密码（保存后以 bcrypt 哈希存储，输入新值即替换）"
                      className="ui-input font-mono"
                    />
                  </div>
                </div>

                {/* Custom Headers */}
                <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/50 p-3">
                  <div className="flex items-center justify-between">
                    <span className="font-medium text-slate-200">自定义响应头 (header，值留空表示删除该头)</span>
                    <button
                      type="button"
                      onClick={() => setCfg({ ...cfg, custom_headers: [...headers, { key: '', value: '' }] })}
                      className="flex items-center gap-1 rounded border border-slate-700 bg-slate-800 px-2 py-0.5 text-[11px] text-slate-200"
                    >
                      <Plus className="h-3 w-3" /> 添加 Header
                    </button>
                  </div>
                  {headers.map((h, i) => (
                    <div key={i} className="flex items-center gap-2">
                      <input
                        value={h.key}
                        onChange={(e) => {
                          const next = [...headers]
                          next[i] = { ...h, key: e.target.value }
                          setCfg({ ...cfg, custom_headers: next })
                        }}
                        placeholder="如 X-Frame-Options 或 Server"
                        className="w-2/5 rounded border border-slate-700 bg-slate-900 px-2 py-1 font-mono text-slate-100"
                      />
                      <input
                        value={h.value}
                        onChange={(e) => {
                          const next = [...headers]
                          next[i] = { ...h, value: e.target.value }
                          setCfg({ ...cfg, custom_headers: next })
                        }}
                        placeholder="如 SAMEORIGIN（留空即移除头）"
                        className="flex-1 rounded border border-slate-700 bg-slate-900 px-2 py-1 font-mono text-slate-100"
                      />
                      <button
                        type="button"
                        onClick={() => setCfg({ ...cfg, custom_headers: headers.filter((_, idx) => idx !== i) })}
                        className="p-1 text-slate-500 hover:text-rose-400"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ))}
                </div>

                {/* Extra Directives */}
                <div>
                  <label className="mb-1 block text-slate-400">附加自定义 Caddyfile 指令（可选，自动追加进站点块）</label>
                  <textarea
                    rows={3}
                    value={cfg.extra_directives || ''}
                    onChange={(e) => setCfg({ ...cfg, extra_directives: e.target.value })}
                    placeholder="例如：respond /health 200"
                    className="w-full rounded-lg border border-slate-700 bg-[#070a12] p-2.5 font-mono text-[11px] text-slate-200"
                  />
                </div>
              </div>
            ) : (
              <div>
                <label className="mb-1 block text-xs text-slate-400">完全手写 Caddyfile 片段</label>
                <textarea
                  rows={18}
                  value={cfg.raw_snippet}
                  onChange={(e) => setCfg({ ...cfg, raw_snippet: e.target.value })}
                  className="w-full rounded-lg border border-slate-700 bg-[#070a12] p-3 font-mono text-xs text-cyan-200 focus:border-cyan-500 focus:outline-none"
                />
              </div>
            )}
          </div>

          {/* Right: Live Caddyfile Preview */}
          <div className="flex min-h-0 flex-col overflow-hidden rounded-xl border border-slate-800 bg-[#070a12] lg:col-span-5">
            <div className="shrink-0 border-b border-slate-800 px-3.5 py-2 text-xs font-medium text-slate-400">
              实时生成的 Caddyfile 预览
            </div>
            <pre className="min-h-0 flex-1 overflow-auto p-4 font-mono text-xs leading-relaxed text-cyan-200">{preview}</pre>
          </div>
        </div>

        {resultMsg && (
          <div
            className={`mx-5 mb-2 max-h-40 overflow-y-auto rounded-lg px-3.5 py-2.5 font-mono text-xs whitespace-pre-wrap ${
              resultMsg.ok ? 'bg-emerald-500/15 text-emerald-300' : 'bg-rose-500/15 text-rose-300'
            }`}
          >
            {resultMsg.text}
          </div>
        )}

        <div className="flex items-center justify-end gap-2.5 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
          <button onClick={onClose} className="rounded-lg px-3.5 py-2 text-xs text-slate-400 hover:bg-slate-800">
            关闭
          </button>
          <button
            disabled={applying}
            onClick={applyCaddy}
            className="flex items-center gap-2 rounded-lg bg-cyan-600 px-4 py-2 text-xs font-medium text-white hover:bg-cyan-500 disabled:opacity-50"
          >
            {applying ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
            校验并安全生效 (caddy validate &amp; reload)
          </button>
        </div>
      </div>
    </div>
  )
}
