import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Cable, Eye, Globe2, Network, Smartphone, Play, RefreshCw, RotateCw, SlidersHorizontal, Square, Trash2, Wrench } from 'lucide-react'
import { api } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import type { ComponentItem, Host, HostActionsSettings, HostComponents, HostExtensionKey } from '../../../types'
import { Pill, Tag } from '../../../ui/kit'
import { HOST_EXTENSION_MAP } from '../hostActions'
import { isDarwin } from '../platform'

function extIcon(key: HostExtensionKey) {
  switch (key) {
    case 'tailscale':
    case 'headscale':
      return Network
    case 'frps':
    case 'frpc':
      return Cable
    case 'proxynode':
      return Globe2
  }
}

export function ExtensionsTab({
  host,
  focusComponent,
  actionsSettings,
  onRefreshHosts,
  onOpenInit,
  onOpenDashbordServer,
  onOpenExtension,
  onOpenActionsManager,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  focusComponent?: HostExtensionKey | null
  actionsSettings: HostActionsSettings
  onRefreshHosts: () => void
  onOpenInit: (h: Host) => void
  onOpenDashbordServer?: (h: Host) => void
  onOpenExtension: (h: Host, ext: HostExtensionKey) => void
  onOpenActionsManager: () => void
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [items, setItems] = useState<ComponentItem[]>([])
  const [loading, setLoading] = useState(false)
  const [live, setLive] = useState(false)
  const [probeErr, setProbeErr] = useState('')
  const [showHidden, setShowHidden] = useState(false)
  const [busyKey, setBusyKey] = useState<string | null>(null)

  const loadComponents = useCallback(
    async (cachedOnly = false) => {
      setLoading(true)
      try {
        const res = await api<{
          live: boolean
          error?: string
          components: HostComponents
          items: ComponentItem[]
        }>(`/api/hosts/${host.id}/components${cachedOnly ? '?cached=1' : ''}`)
        setItems(res.items || [])
        setLive(Boolean(res.live))
        setProbeErr(res.error || '')
      } catch (e: any) {
        setProbeErr(e.message || '加载组件状态失败')
      } finally {
        setLoading(false)
      }
    },
    [host.id],
  )

  const didInitialLiveRef = useRef(false)
  useEffect(() => {
    didInitialLiveRef.current = true
    // Load cached first for instant render, then live probe once on open/host switch
    loadComponents(true).then(() => loadComponents(false))
  }, [loadComponents])

  useEffect(() => {
    // When host refreshes (e.g. header probe or install finished), pull fresh cached components without extra SSH dial
    if (!didInitialLiveRef.current) return
    loadComponents(true)
  }, [host.updated_at, loadComponents])

  useEffect(() => {
    if (!focusComponent) return
    const raf = requestAnimationFrame(() => {
      document.getElementById(`wb-comp-${focusComponent}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    })
    return () => cancelAnimationFrame(raf)
  }, [focusComponent, items.length])

  const controlComponent = (item: ComponentItem, action: 'start' | 'stop' | 'restart' | 'uninstall') => {
    const run = async () => {
      setBusyKey(`${item.name}:${action}`)
      try {
        const res = await api<{ output?: string; items?: ComponentItem[] }>(
          `/api/hosts/${host.id}/components/${item.name}/control`,
          {
            method: 'POST',
            body: JSON.stringify({ action, confirm: action === 'uninstall' }),
          },
        )
        if (res.items) setItems(res.items)
        onNotify(res.output || `${item.label} 已执行 ${action}`)
        onRefreshHosts()
      } catch (e: any) {
        onNotify(e.message || '执行组件操作失败', true)
      } finally {
        setBusyKey(null)
      }
    }

    if (action === 'uninstall') {
      onRequestConfirm({
        title: `卸载组件 · ${item.label}`,
        description: `确定卸载 ${host.name} 上的 ${item.label} 吗？将停止并移除对应托管服务与二进制文件（原配置会保留为 .removed 备份）。`,
        confirmLabel: '确认卸载',
        danger: true,
        onConfirm: run,
      })
    } else if (action === 'stop') {
      onRequestConfirm({
        title: `停止组件 · ${item.label}`,
        description: `确定停止 ${host.name} 上的 ${item.label} 服务吗？`,
        confirmLabel: '确认停止',
        danger: true,
        onConfirm: run,
      })
    } else {
      run()
    }
  }

  const order = actionsSettings.prefs?.extension_order || ['tailscale', 'headscale', 'frps', 'frpc', 'proxynode']
  const orderedItems = useMemo(() => {
    const map = new Map(items.map((it) => [it.name, it]))
    const out: ComponentItem[] = []
    for (const key of order) {
      const it = map.get(key)
      if (it) out.push(it)
    }
    for (const it of items) {
      if (!out.some((x) => x.name === it.name)) out.push(it)
    }
    return out
  }, [items, order])

  const installedItems = orderedItems.filter((it) => it.installed)
  const uninstalledAll = orderedItems.filter((it) => !it.installed)
  const visibleInstallable = uninstalledAll.filter(
    (it) => showHidden || Boolean(actionsSettings.effective_extensions?.[it.name]),
  )
  const hiddenCount = uninstalledAll.length - visibleInstallable.length

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[12.5px] text-muted">
          <Pill tone={live ? 'ok' : 'neutral'} dot>
            {live ? '实时探测' : '缓存状态'}
          </Pill>
          {probeErr && <span className="text-tone-warn">{probeErr}</span>}
        </div>
        <div className="flex items-center gap-2">
          <button type="button" onClick={onOpenActionsManager} className="ui-btn h-8">
            <SlidersHorizontal className="h-3.5 w-3.5" /> 快捷操作管理
          </button>
          <button type="button" disabled={loading} onClick={() => loadComponents(false)} className="ui-btn h-8">
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新状态
          </button>
        </div>
      </div>

      {/* Section A: Installed Components */}
      <section className="space-y-3">
        <div className="flex items-baseline justify-between">
          <h3 className="text-[13.5px] font-semibold text-ink">
            已安装组件 <span className="ml-1 font-mono text-[12px] font-normal text-muted">{installedItems.length}</span>
          </h3>
          <span className="text-[12px] text-muted">已探测到的组件直接管理启停、重配与卸载，不再重复提示安装</span>
        </div>

        {installedItems.length === 0 ? (
          <div className="ui-card px-5 py-6 text-center text-[13px] text-muted">
            暂未探测到已安装的扩展组件（可在下方按需一键安装）
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {installedItems.map((it) => {
              const Icon = extIcon(it.name)
              const focused = focusComponent === it.name
              const busy = busyKey?.startsWith(`${it.name}:`)
              return (
                <div
                  key={it.name}
                  id={`wb-comp-${it.name}`}
                  className={`ui-card flex flex-col justify-between gap-3 p-4 transition-all ${
                    focused ? 'ring-2 ring-primary' : ''
                  }`}
                >
                  <div>
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex items-center gap-2.5">
                        <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-ink">
                          <Icon className="h-4 w-4" />
                        </span>
                        <div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="font-semibold text-ink">{it.label}</span>
                            <Pill tone={it.running ? 'ok' : 'neutral'} dot>
                              {it.running ? '运行中' : '已停止'}
                            </Pill>
                            {it.managed && <Tag>Dashbord 托管</Tag>}
                          </div>
                          <div className="mt-0.5 font-mono text-[11.5px] text-muted">
                            {it.version ? `v${it.version.replace(/^v/i, '')}` : it.service_name}
                            {it.summary ? ` · ${it.summary}` : ''}
                          </div>
                        </div>
                      </div>
                    </div>
                    <p className="mt-2 text-[12px] leading-relaxed text-muted">{it.description}</p>
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline-soft pt-3">
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => onOpenExtension(host, it.name)}
                      className="ui-btn h-7 px-2.5 text-[12px]"
                    >
                      <Wrench className="h-3 w-3" /> 重新配置
                    </button>
                    {it.running ? (
                      <>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => controlComponent(it, 'restart')}
                          className="ui-btn h-7 px-2.5 text-[12px]"
                        >
                          <RotateCw className={`h-3 w-3 ${busyKey === `${it.name}:restart` ? 'animate-spin' : ''}`} /> 重启
                        </button>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => controlComponent(it, 'stop')}
                          className="ui-btn h-7 px-2.5 text-[12px]"
                        >
                          <Square className="h-3 w-3" /> 停止
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => controlComponent(it, 'start')}
                        className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
                      >
                        <Play className="h-3 w-3" /> 启动
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => controlComponent(it, 'uninstall')}
                      className="ui-btn ml-auto h-7 px-2.5 text-[12px] hover:!text-tone-error"
                    >
                      <Trash2 className="h-3 w-3" /> 卸载
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </section>

      {/* Section B: Installable Extensions & Host Init */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-[13.5px] font-semibold text-ink">
            可安装扩展与初始化
          </h3>
          {hiddenCount > 0 && (
            <button
              type="button"
              onClick={() => setShowHidden((v) => !v)}
              className="inline-flex items-center gap-1 text-[12px] font-medium text-primary hover:underline"
            >
              <Eye className="h-3.5 w-3.5" />
              {showHidden ? '收起未启用扩展' : `展开全部隐藏扩展（+${hiddenCount}）`}
            </button>
          )}
        </div>

        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {/* Always offer Host Init playbook */}
          <div className="ui-card flex flex-col justify-between gap-3 p-4">
            <div>
              <div className="flex items-center gap-2.5">
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-ink">
                  <Wrench className="h-4 w-4" />
                </span>
                <div>
                  <div className="font-semibold text-ink">新机初始化</div>
                  <div className="text-[11.5px] text-muted">一键安装 Docker / Caddy / Node / uv 等基础环境</div>
                </div>
              </div>
            </div>
            <div className="flex items-center justify-end border-t border-hairline-soft pt-3">
              <button type="button" onClick={() => onOpenInit(host)} className="ui-btn ui-btn-primary h-7 px-3 text-[12px]">
                选择脚本执行
              </button>
            </div>
          </div>

          {onOpenDashbordServer && (
            <div className={`ui-card flex flex-col justify-between gap-3 p-4 ${isDarwin(host) ? 'opacity-60' : ''}`}>
              <div className="flex items-center gap-2.5">
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-ink">
                  <Smartphone className="h-4 w-4" />
                </span>
                <div>
                  <div className="font-semibold text-ink">Dashbord 服务器</div>
                  <div className="text-[11.5px] text-muted">在此机器部署 Dashbord（HTTPS + 同步），手机浏览器随时访问</div>
                </div>
              </div>
              <div className="flex items-center justify-end border-t border-hairline-soft pt-3">
                <button
                  type="button"
                  disabled={isDarwin(host)}
                  title={isDarwin(host) ? '仅支持 Linux（systemd）机器' : undefined}
                  onClick={() => onOpenDashbordServer(host)}
                  className="ui-btn ui-btn-primary h-7 px-3 text-[12px]"
                >
                  部署…
                </button>
              </div>
            </div>
          )}

          {visibleInstallable.map((it) => {
            const Icon = extIcon(it.name)
            const meta = HOST_EXTENSION_MAP[it.name]
            const unsupported = !it.supported || (meta?.linuxOnly && isDarwin(host))
            return (
              <div key={it.name} className={`ui-card flex flex-col justify-between gap-3 p-4 ${unsupported ? 'opacity-60' : ''}`}>
                <div>
                  <div className="flex items-center gap-2.5">
                    <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-muted">
                      <Icon className="h-4 w-4" />
                    </span>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-semibold text-ink">{it.label}</span>
                        <Tag>未安装</Tag>
                        {unsupported && <Tag>仅 Linux 支持</Tag>}
                      </div>
                      <div className="mt-0.5 text-[11.5px] text-muted">{it.description}</div>
                    </div>
                  </div>
                </div>
                <div className="flex items-center justify-between border-t border-hairline-soft pt-3">
                  <span className="text-[11.5px] text-muted-soft">关联：{meta?.connectorLabel}</span>
                  <button
                    type="button"
                    disabled={unsupported}
                    onClick={() => onOpenExtension(host, it.name)}
                    className="ui-btn ui-btn-primary h-7 px-3 text-[12px] disabled:opacity-40"
                  >
                    {it.name === 'tailscale' ? '加入网络' : '一键安装'}
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      </section>
    </div>
  )
}

/* =========================== Tab 4: Shortcuts & Maintenance =========================== */
