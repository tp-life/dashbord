import { useCallback, useEffect, useState } from 'react'
import { History, RefreshCw, Shield, Trash2 } from 'lucide-react'
import { raApi } from './api'
import { EnvironmentSecurityPane } from './EnvironmentSecurityPane'
import { authLostEvent, EmptyState, formatTime, Page, PageHeader, Pill, Segmented, useLiveEvent, useShell } from './runtime'
import type { HistoryEntry } from './types'

/**
 * 远程访问「连接记录、环境与安全」子视图（#network/history）。
 * 仅在本机记录脱敏连接摘要（不含命令、终端内容、画面、剪贴板或凭据），默认保留 30 天并支持确认清理。
 */
export function HistoryView({ active }: { active: boolean }) {
  const { notify, confirm } = useShell()
  const [subTab, setSubTab] = useState<'history' | 'security'>('history')
  const [items, setItems] = useState<HistoryEntry[]>([])
  const [total, setTotal] = useState(0)
  const [protoFilter, setProtoFilter] = useState('')
  const [page, setPage] = useState(0)
  const pageSize = 50
  const [loading, setLoading] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const res = await raApi.listHistory({ protocol: protoFilter || undefined, limit: pageSize, offset: page * pageSize })
      setItems(res.items || [])
      setTotal(res.total || 0)
    } catch {
      // ignore
    } finally {
      setLoading(false)
    }
  }, [protoFilter, page])

  useEffect(() => {
    if (active && subTab === 'history') void load()
  }, [active, subTab, load])

  useLiveEvent((ev) => {
    if (!active || subTab !== 'history') return
    if (ev.type === 'remote-access.session_changed') {
      void load()
    }
  })

  useEffect(() => {
    const onAuthLost = () => {
      setItems([])
      setTotal(0)
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => window.removeEventListener(evName, onAuthLost)
  }, [])

  const clearHistoryScope = (olderDays?: number) => {
    const label = olderDays ? `清除 ${olderDays} 天前的连接记录` : '清除全部本机连接记录'
    confirm({
      title: label,
      description: '将删除对应范围已结束的本机脱敏连接记录（正在运行的会话不受影响），此操作不可恢复。',
      confirmLabel: '确认清除',
      danger: true,
      onConfirm: async () => {
        const res = await raApi.clearHistory(olderDays ? { older_than_days: olderDays } : undefined)
        notify(`已清除 ${res.deleted} 条连接记录`)
        setPage(0)
        void load()
      },
    })
  }

  return (
    <Page>
      <PageHeader
        title="连接记录与安全"
        description="本机脱敏审计流水（默认保留 30 天，不记录命令、画面与凭据），以及 RDP 网关与中转安全策略。"
        actions={
          <Segmented<'history' | 'security'>
            value={subTab}
            onChange={setSubTab}
            options={[
              { value: 'history', label: '连接记录' },
              { value: 'security', label: '环境、网关与安全' },
            ]}
          />
        }
      />

      {subTab === 'security' ? (
        <EnvironmentSecurityPane />
      ) : (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-xs">
              {['', 'tailscale_ssh', 'ssh', 'sftp', 'rdp', 'vnc'].map((p) => (
                <button
                  key={p || 'all'}
                  type="button"
                  onClick={() => {
                    setProtoFilter(p)
                    setPage(0)
                  }}
                  className={`rounded-md px-2.5 py-1 ${
                    protoFilter === p ? 'bg-primary text-on-primary font-medium' : 'bg-surface-sunken text-muted hover:text-ink'
                  }`}
                >
                  {p ? p.toUpperCase() : `全部 (${total})`}
                </button>
              ))}
            </div>
            <div className="flex items-center gap-1.5">
              <button type="button" onClick={() => void load()} className="ui-btn h-7 text-xs">
                <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
              </button>
              {items.length > 0 && (
                <>
                  <button type="button" onClick={() => clearHistoryScope(7)} className="ui-btn h-7 text-xs">
                    清除 7 天前
                  </button>
                  <button type="button" onClick={() => clearHistoryScope()} className="ui-btn h-7 text-xs text-tone-error">
                    <Trash2 className="h-3.5 w-3.5" /> 清除全部
                  </button>
                </>
              )}
            </div>
          </div>

          {items.length === 0 ? (
            <EmptyState icon={History} title="暂无连接记录" description="发起快速终端、SFTP 文件或远程桌面连接后，脱敏记录会显示在此处。" />
          ) : (
            <div className="ui-card overflow-x-auto">
              <table className="ui-table min-w-[700px] text-xs">
                <thead>
                  <tr>
                    <th>设备</th>
                    <th>协议 / 身份</th>
                    <th>连接路径</th>
                    <th>时间与时长</th>
                    <th>结果</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((h) => (
                    <tr key={h.session_id}>
                      <td className="font-medium text-ink">{h.device_name || h.device_id}</td>
                      <td>
                        <Pill tone="info">{h.protocol.toUpperCase()}</Pill>
                        {h.username && <span className="ml-1.5 font-mono text-muted">{h.username}</span>}
                      </td>
                      <td className="font-mono text-[11px] text-body">{h.source_path}</td>
                      <td className="text-muted">
                        <div>{formatTime(h.started_at)}</div>
                        <div className="font-mono text-[11px]">{h.duration_sec}s</div>
                      </td>
                      <td>
                        <Pill tone={h.result === 'closed' || h.result === 'running' ? 'ok' : h.result === 'revoked' ? 'warn' : 'error'}>
                          {h.result}
                        </Pill>
                        {h.error_category && <span className="ml-1 text-[11px] text-muted">{h.error_category}</span>}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {total > pageSize && (
                <div className="flex items-center justify-between border-t border-hairline-soft px-3 py-2 text-xs text-muted">
                  <span>
                    第 {page + 1} / {Math.max(1, Math.ceil(total / pageSize))} 页（共 {total} 条）
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button type="button" disabled={page === 0} onClick={() => setPage((p) => Math.max(0, p - 1))} className="ui-btn h-6 px-2 text-xs disabled:opacity-40">
                      上一页
                    </button>
                    <button
                      type="button"
                      disabled={(page + 1) * pageSize >= total}
                      onClick={() => setPage((p) => p + 1)}
                      className="ui-btn h-6 px-2 text-xs disabled:opacity-40"
                    >
                      下一页
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </Page>
  )
}

export { Shield }
