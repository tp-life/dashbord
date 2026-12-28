/** 本机 MCP 接入设置、令牌签发与审计查看。令牌明文只在当前打开的面板中展示。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Copy, Cpu, KeyRound, Loader2, RefreshCw, ShieldAlert, Trash2 } from 'lucide-react'
import { copyText } from '@workbench/ui'
import { api } from '../../api'

interface MCPToolItem {
  name: string
  capability_id: string
  module: string
  title: string
  description: string
  risk: 'read' | 'write'
  mcp_exposed: boolean
}

interface MCPSettingsRes {
  local: { enabled: boolean }
  prefs: { disabled_modules: string[] }
  server_mode: boolean
  tools: MCPToolItem[]
  resources: Array<{ uri: string; title: string }>
}

interface MCPAuditEntry {
  id: string
  created_at: string
  channel: string
  token_hint?: string
  tool_name: string
  module_id?: string
  risk: string
  args_summary?: string
  status: 'ok' | 'denied' | 'error'
  error_code?: string
  duration_ms: number
}

interface RefsStats {
  index_version: string
  edge_count: number
  last_rebuild?: string
}

const MODULE_LABELS: Record<string, string> = {
  workbench: '全域底座（检索 / 关联）',
  notes: '笔记',
  schedule: '日程与待办',
  projects: '项目',
  rss: '阅读',
  books: '书架',
  collect: '收藏',
  practice: '学习与闪卡',
  codelab: '源码阅读',
  github: 'GitHub',
  market: '行情',
  devtools: '开发调试',
}

/** 渲染设置面板。open 为当前可见状态，返回设置界面，加载及签发失败在面板内提示。 */
export function MCPSettingsPanel({ open }: { open: boolean }) {
  const [data, setData] = useState<MCPSettingsRes | null>(null)
  const [audit, setAudit] = useState<MCPAuditEntry[]>([])
  const [refsStats, setRefsStats] = useState<RefsStats | null>(null)
  const [busy, setBusy] = useState(false)
  const [rebuilding, setRebuilding] = useState(false)
  const [issuedToken, setIssuedToken] = useState('')
  const issueSession = useRef(0)
  const [issuing, setIssuing] = useState(false)
  const [copiedKey, setCopiedKey] = useState('')
  const [msg, setMsg] = useState<{ text: string; err?: boolean } | null>(null)

  const endpoint = useMemo(() => {
    if (typeof window === 'undefined') return 'http://127.0.0.1:18080/api/mcp'
    return `${window.location.origin}/api/mcp`
  }, [])

  const load = useCallback(async () => {
    try {
      const [s, a, rs] = await Promise.all([
        api<MCPSettingsRes>('/api/mcp/settings'),
        api<{ entries: MCPAuditEntry[] }>('/api/mcp/audit'),
        api<RefsStats>('/api/refs/stats').catch(() => null),
      ])
      setData(s)
      setAudit(a.entries || [])
      if (rs) setRefsStats(rs)
    } catch (e: any) {
      setMsg({ text: e?.message || '加载 MCP 配置失败', err: true })
    }
  }, [])

  useEffect(() => {
    if (open) void load()
    else {
      setIssuedToken('')
      setMsg(null)
    }
    // 关闭面板时可能仍在等待签发请求，旧响应不得在下一次打开时回填明文。
    return () => { issueSession.current++ }
  }, [open, load])

  const saveLocalEnabled = async (enabled: boolean) => {
    setBusy(true)
    setMsg(null)
    try {
      const res = await api<MCPSettingsRes>('/api/mcp/settings', {
        method: 'PUT',
        body: JSON.stringify({ enabled }),
      })
      setData(res)
      setMsg({ text: enabled ? '已在本机启用 MCP 接入服务' : '已在本机关闭 MCP 接入服务' })
    } catch (e: any) {
      setMsg({ text: e?.message || '保存失败', err: true })
    } finally {
      setBusy(false)
    }
  }

  const toggleModule = async (modId: string) => {
    if (!data) return
    const cur = new Set(data.prefs.disabled_modules || [])
    if (cur.has(modId)) cur.delete(modId)
    else cur.add(modId)
    setBusy(true)
    setMsg(null)
    try {
      const res = await api<MCPSettingsRes>('/api/mcp/settings', {
        method: 'PUT',
        body: JSON.stringify({ has_disabled_modules: true, disabled_modules: Array.from(cur) }),
      })
      setData(res)
    } catch (e: any) {
      setMsg({ text: e?.message || '保存模块偏好失败', err: true })
    } finally {
      setBusy(false)
    }
  }

  /** 通过面板会话签发令牌。writable 为布尔值，控制是否增授写权限。返回异步完成信号，失败时清除旧令牌并提示。 */
  const issueToken = async (writable: boolean) => {
    const session = issueSession.current
    setIssuing(true)
    setIssuedToken('')
    setMsg(null)
    try {
      const scopes = writable ? ['mcp:read', 'mcp:write'] : ['mcp:read']
      const res = await api<{ secret: string }>('/api/api-tokens', {
        method: 'POST',
        body: JSON.stringify({
          name: writable ? 'MCP 读写令牌' : 'MCP 只读令牌',
          scopes,
        }),
      })
      if (session !== issueSession.current) return
      if (!res.secret) throw new Error('未收到新令牌，请前往接入令牌列表核对')
      setIssuedToken(res.secret)
      setMsg({ text: '已签发新 MCP 令牌（仅展示一次，请尽快复制到客户端配置中）' })
    } catch (e: any) {
      if (session !== issueSession.current) return
      setMsg({ text: e?.message || '签发令牌失败', err: true })
    } finally {
      setIssuing(false)
    }
  }

  const clearAudit = async () => {
    await api('/api/mcp/audit', { method: 'DELETE' })
    setAudit([])
  }

  const rebuildRefs = async () => {
    setRebuilding(true)
    setMsg(null)
    try {
      const r = await api<{ edge_count: number; stats: RefsStats }>('/api/refs/rebuild', { method: 'POST' })
      setRefsStats(r.stats)
      setMsg({ text: `跨模块引用索引已重建（共 ${r.edge_count} 条关联边）` })
    } catch (e: any) {
      setMsg({ text: e?.message || '重建引用索引失败', err: true })
    } finally {
      setRebuilding(false)
    }
  }

  const copySnippet = async (key: string, text: string) => {
    await copyText(text)
    setCopiedKey(key)
    setTimeout(() => setCopiedKey(''), 1800)
  }

  const tokenPlaceholder = issuedToken || 'dbt_YOUR_MCP_TOKEN'
  const claudeCmd = `claude mcp add --transport http dashbord ${endpoint} --header "Authorization: Bearer ${tokenPlaceholder}"`
  const cursorJson = JSON.stringify(
    {
      mcpServers: {
        dashbord: {
          url: endpoint,
          headers: { Authorization: `Bearer ${tokenPlaceholder}` },
        },
      },
    },
    null,
    2,
  )
  const stdioJson = JSON.stringify(
    {
      mcpServers: {
        dashbord: {
          command: 'dashbord',
          args: ['mcp-stdio'],
          env: { DASHBORD_TOKEN: tokenPlaceholder },
        },
      },
    },
    null,
    2,
  )

  const exposedTools = useMemo(() => (data?.tools || []).filter((t) => t.mcp_exposed), [data])
  const modules = useMemo(() => {
    const s = new Set<string>()
    exposedTools.forEach((t) => s.add(t.module))
    return Array.from(s)
  }, [exposedTools])
  const disabledSet = useMemo(() => new Set(data?.prefs.disabled_modules || []), [data])

  if (!data) {
    return (
      <div className="flex items-center gap-2 py-8 text-[13px] text-muted">
        <Loader2 className="h-4 w-4 animate-spin" /> 正在加载 MCP 服务配置…
      </div>
    )
  }

  return (
    <div className="space-y-4">
      {msg && (
        <div
          className={`rounded-lg border px-3 py-2 text-[12px] ${
            msg.err
              ? 'border-tone-err/30 bg-tone-err-soft text-tone-err'
              : 'border-tone-ok/30 bg-tone-ok-soft text-tone-ok'
          }`}
        >
          {msg.text}
        </div>
      )}

      {/* 1. Local Enable Switch */}
      <div className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <Cpu className="h-4 w-4 text-primary" />
            MCP 服务总开关（仅当前设备生效）
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={() => saveLocalEnabled(!data.local.enabled)}
            className={data.local.enabled ? 'ui-btn' : 'ui-btn ui-btn-primary'}
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {data.local.enabled ? '关闭 MCP 服务' : '启用 MCP 服务'}
          </button>
        </div>
        <div className="text-[12px] text-muted">
          Streamable HTTP 端点：<code className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[11px]">{endpoint}</code>
        </div>
        <div className="text-[12px] text-muted">
          该开关严格仅本机保存、不同步到其他设备，防止本机开启后误暴露公网自托管服务器；所有加密笔记（Locked）与排除 AI 笔记在任何情况下均拒绝返回正文。
        </div>
        {data.server_mode && (
          <div className="flex items-start gap-2 rounded-lg bg-tone-warn-soft px-2.5 py-2 text-[12px] text-tone-warn">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
            <span>当前为服务器模式：请仅签发最小权限令牌（优先只读 mcp:read），并确保通过 HTTPS 反向代理访问。</span>
          </div>
        )}
      </div>

      {/* 2. Quick Token + Client Config Snippets */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <KeyRound className="h-4 w-4 text-tone-info" />
            快速签发 MCP 令牌与客户端配置
          </div>
          <div className="flex items-center gap-2">
            <button type="button" disabled={issuing} onClick={() => issueToken(false)} className="ui-btn ui-btn-primary">
              {issuing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              生成只读令牌（推荐）
            </button>
            <button type="button" disabled={issuing} onClick={() => issueToken(true)} className="ui-btn">
              生成读写令牌
            </button>
          </div>
        </div>

        {issuedToken && (
          <div className="flex items-center justify-between gap-2 rounded-lg border border-tone-ok/30 bg-tone-ok-soft px-3 py-2 font-mono text-[12px] text-tone-ok">
            <span className="truncate">{issuedToken}</span>
            <button type="button" onClick={() => copySnippet('tok', issuedToken)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]">
              {copiedKey === 'tok' ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
              复制
            </button>
          </div>
        )}

        <div className="space-y-2 text-[12px]">
          <div className="flex items-center justify-between">
            <span className="font-medium text-ink">Claude Code（Streamable HTTP）</span>
            <button type="button" onClick={() => copySnippet('claude', claudeCmd)} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]">
              {copiedKey === 'claude' ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
              复制命令
            </button>
          </div>
          <pre className="overflow-x-auto rounded-lg bg-canvas p-2.5 font-mono text-[11px] text-ink">{claudeCmd}</pre>

          <div className="flex items-center justify-between pt-1">
            <span className="font-medium text-ink">Cursor / 通用 HTTP 客户端（mcp.json）</span>
            <button type="button" onClick={() => copySnippet('cursor', cursorJson)} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]">
              {copiedKey === 'cursor' ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
              复制 JSON
            </button>
          </div>
          <pre className="overflow-x-auto rounded-lg bg-canvas p-2.5 font-mono text-[11px] text-ink">{cursorJson}</pre>

          <div className="flex items-center justify-between pt-1">
            <span className="font-medium text-ink">本地 stdio 桥接（dashbord mcp-stdio）</span>
            <button type="button" onClick={() => copySnippet('stdio', stdioJson)} className="ui-btn ui-btn-ghost h-6 px-2 text-[11px]">
              {copiedKey === 'stdio' ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
              复制 JSON
            </button>
          </div>
          <pre className="overflow-x-auto rounded-lg bg-canvas p-2.5 font-mono text-[11px] text-ink">{stdioJson}</pre>
        </div>
      </div>

      {/* 3. Module Exposure Preferences (Synced via preferences) */}
      <div className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex items-center justify-between">
          <div className="font-medium text-ink">开放给 MCP 的业务模块</div>
          <span className="rounded-full bg-tone-info-soft px-2 py-0.5 text-[11px] text-tone-info">随「全局偏好」同步</span>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {modules.map((mod) => {
            const on = !disabledSet.has(mod)
            return (
              <button
                key={mod}
                type="button"
                disabled={busy}
                onClick={() => toggleModule(mod)}
                className={`rounded-full border px-2.5 py-1 text-[12px] transition-colors ${
                  on
                    ? 'border-primary/40 bg-primary/10 text-ink'
                    : 'border-hairline bg-canvas text-muted line-through opacity-70'
                }`}
              >
                {MODULE_LABELS[mod] || mod}
              </button>
            )
          })}
        </div>
        <div className="text-[12px] text-muted">
          当前精选目录包含 {exposedTools.length} 个工具与 {data.resources.length} 个只读资源（永久屏蔽特权与删除类能力）。
        </div>
      </div>

      {/* 4. F2 Cross-Module Backlinks Index Maintenance */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="space-y-0.5">
          <div className="font-medium text-ink">跨模块反向引用索引（本地 cache.db）</div>
          <div className="text-[12px] text-muted">
            当前关联边：{refsStats?.edge_count ?? 0} 条
            {refsStats?.last_rebuild ? ` · 上次重建：${new Date(refsStats.last_rebuild).toLocaleString()}` : ''}
          </div>
        </div>
        <button type="button" disabled={rebuilding} onClick={rebuildRefs} className="ui-btn">
          {rebuilding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
          重建引用索引
        </button>
      </div>

      {/* 5. Local Audit Log */}
      <div className="space-y-2 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex items-center justify-between">
          <div className="font-medium text-ink">本机调用审计日志（最近 {audit.length} 条 · 不同步）</div>
          <div className="flex items-center gap-1.5">
            <button type="button" onClick={() => void load()} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]">
              <RefreshCw className="h-3.5 w-3.5" /> 刷新
            </button>
            {audit.length > 0 && (
              <button type="button" onClick={clearAudit} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px] text-tone-err">
                <Trash2 className="h-3.5 w-3.5" /> 清空
              </button>
            )}
          </div>
        </div>
        {audit.length === 0 ? (
          <div className="py-3 text-[12px] text-muted">暂无 MCP 调用记录。</div>
        ) : (
          <div className="max-h-60 overflow-y-auto divide-y divide-hairline-soft text-[12px]">
            {audit.map((a) => (
              <div key={a.id} className="flex items-start justify-between gap-2 py-1.5">
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className="font-mono font-medium text-ink">{a.tool_name}</span>
                    <span
                      className={`rounded px-1.5 py-0.5 text-[10px] ${
                        a.status === 'ok'
                          ? 'bg-tone-ok-soft text-tone-ok'
                          : a.status === 'denied'
                            ? 'bg-tone-warn-soft text-tone-warn'
                            : 'bg-tone-err-soft text-tone-err'
                      }`}
                    >
                      {a.status}
                      {a.error_code ? ` · ${a.error_code}` : ''}
                    </span>
                    {a.token_hint && <span className="font-mono text-[10px] text-muted">{a.token_hint}</span>}
                  </div>
                  {a.args_summary && <div className="truncate font-mono text-[11px] text-muted">{a.args_summary}</div>}
                </div>
                <div className="shrink-0 text-right text-[11px] text-muted">
                  <div>{a.duration_ms}ms</div>
                  <div>{new Date(a.created_at).toLocaleTimeString()}</div>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}
