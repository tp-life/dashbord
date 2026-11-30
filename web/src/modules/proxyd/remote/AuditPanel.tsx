import { useMemo, useState } from 'react'
import { RefreshCw, ScrollText } from 'lucide-react'
import { formatBytes } from '../../../api'
import { Card, EmptyState, Pill, SearchField, Segmented, Toolbar } from '../../../ui/kit'
import { useProxydGet } from '../shared'
import { AUDIT_ACTION, formatTime, maskKey, type AuditEntry } from './types'

type Filter = 'all' | 'problem' | 'ssh'

const tone = (a: string) => (a === 'rejected' || a === 'ssh_failed' ? 'error' : a === 'connected' || a === 'ssh_authenticated' ? 'ok' : a.endsWith('requested') ? 'warn' : 'neutral')

const duration = (ms?: number) => {
  if (!ms) return ''
  if (ms < 1000) return `${ms}ms`
  const s = Math.round(ms / 1000)
  return s < 60 ? `${s}s` : s < 3600 ? `${Math.floor(s / 60)}m${s % 60}s` : `${Math.floor(s / 3600)}h${Math.floor((s % 3600) / 60)}m`
}

export function AuditPanel({ active }: { active: boolean }) {
  const audit = useProxydGet<{ entries: AuditEntry[] }>('/remote/audit?tail=500', active, 10000)
  const [filter, setFilter] = useState<Filter>('all')
  const [q, setQ] = useState('')
  const all = audit.data?.entries || []

  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return [...all]
      .reverse()
      .filter((e) => filter === 'all' || (filter === 'problem' ? e.action === 'rejected' || e.action === 'ssh_failed' : e.action.startsWith('ssh')))
      .filter((e) => !needle || [e.client_name, e.client_key, e.ssh_key_name, e.ssh_fingerprint, e.reason, String(e.target_port)].some((v) => v && v.toLowerCase().includes(needle)))
  }, [all, filter, q])

  const problems = all.filter((e) => e.action === 'rejected' || e.action === 'ssh_failed').length

  return (
    <div className="space-y-4">
      <Toolbar
        end={
          <button type="button" onClick={() => audit.load()} className="ui-btn">
            <RefreshCw className="h-3.5 w-3.5" /> 刷新
          </button>
        }
      >
        <SearchField value={q} onChange={setQ} placeholder="搜索客户端、公钥、端口或原因" />
        <Segmented
          value={filter}
          onChange={setFilter}
          options={[
            { value: 'all', label: '全部', count: all.length },
            { value: 'problem', label: '拒绝与失败', count: problems },
            { value: 'ssh', label: 'SSH' },
          ]}
        />
      </Toolbar>
      <Card flush>
        {audit.err && !audit.data ? (
          <div className="px-5 py-8 text-[13px] text-tone-error">读取审计日志失败：{audit.err}</div>
        ) : rows.length === 0 ? (
          <div className="p-5">
            <EmptyState icon={ScrollText} title={all.length ? '没有匹配的记录' : '还没有连接记录'} description="客户端经隧道访问本机端口、SSH 登录与断开都会记录在这里（最近 500 条）。" />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="ui-table min-w-[900px]">
              <thead>
                <tr>
                  <th className="w-44">时间</th>
                  <th className="w-28">事件</th>
                  <th>客户端</th>
                  <th className="w-20 text-right">端口</th>
                  <th>详情</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e, i) => (
                  <tr key={`${e.time}-${i}`}>
                    <td className="whitespace-nowrap font-mono text-[12px] text-muted">{formatTime(e.time)}</td>
                    <td>
                      <Pill tone={tone(e.action)}>{AUDIT_ACTION[e.action] || e.action}</Pill>
                    </td>
                    <td>
                      <div className="text-ink">{e.client_name || (e.client_key ? '未登记的客户端' : '—')}</div>
                      {e.client_key && (
                        <code className="font-mono text-[11px] text-muted" title={e.client_key}>
                          {maskKey(e.client_key)}
                        </code>
                      )}
                    </td>
                    <td className="text-right font-mono tabular-nums text-body">{e.target_port || '—'}</td>
                    <td className="text-[12px] text-body">
                      {e.reason && <div className={tone(e.action) === 'error' ? 'text-tone-error' : ''}>{e.reason}</div>}
                      {(e.ssh_key_name || e.ssh_fingerprint) && (
                        <div className="text-muted">
                          {e.ssh_fingerprint ? '公钥 ' : ''}
                          {e.ssh_key_name || ''} {e.ssh_fingerprint && <code className="font-mono text-[11px]">{e.ssh_fingerprint}</code>}
                        </div>
                      )}
                      {(e.duration_ms || e.rx_bytes || e.tx_bytes) ? (
                        <div className="text-muted">
                          {duration(e.duration_ms)}
                          {e.rx_bytes || e.tx_bytes ? ` · 收 ${formatBytes(e.rx_bytes || 0)} / 发 ${formatBytes(e.tx_bytes || 0)}` : ''}
                        </div>
                      ) : null}
                      {!e.reason && !e.ssh_fingerprint && !e.ssh_key_name && !e.duration_ms && !e.rx_bytes && <span className="text-muted-soft">—</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}
