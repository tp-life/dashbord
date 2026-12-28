import { useCallback, useEffect, useState } from 'react'
import { Bell, Loader2, Play, Plus, RefreshCw, Send, Trash2, Webhook, Zap } from 'lucide-react'
import { api } from '../../api'

interface QuietHours {
  enabled: boolean
  start: string
  end: string
  allow_critical: boolean
}

interface PushLocalPrefs {
  web_push_enabled: boolean
  desktop_enabled: boolean
  webhook_enabled: boolean
  sources: Record<string, boolean>
  quiet_hours: QuietHours
}

interface PushWebhook {
  id: string
  name: string
  kind: 'bark' | 'generic_json'
  url_masked: string
  has_secret: boolean
  enabled: boolean
  last_ok_at?: string
  last_error?: string
}

interface AutomationRule {
  id: string
  name: string
  enabled: boolean
  trigger: {
    event_type: string
    filters?: Array<{ field: string; op: string; value: string }>
  }
  actions: Array<{ tool: string; args_template: Record<string, any> }>
  cooldown_sec?: number
  max_runs_per_hour?: number
}

interface AutomationRun {
  id: string
  rule_name: string
  event_type: string
  status: string
  error_msg?: string
  created_at: string
}

interface AvailableAction {
  name: string
  title: string
}

const SOURCE_LABELS: Record<string, string> = {
  'schedule.reminder': '日程与待办提醒',
  'market.alert': '行情价格预警',
  'local.service.state': '本机服务异常退出',
  'github.alert': 'GitHub 动态 / PR / Release',
  'rss.rule_matched': 'RSS 规则通知命中',
  'hot.keyword_matched': '热点关注词命中',
  'deploy.failed': '部署流水线失败',
  'weekly.generated': '每周回顾生成完成',
}

export function AutomationPushPanel({ open }: { open: boolean }) {
  const [prefs, setPrefs] = useState<PushLocalPrefs | null>(null)
  const [webhooks, setWebhooks] = useState<PushWebhook[]>([])
  const [autoLocal, setAutoLocal] = useState<{ engine_enabled: boolean; paused_rule_ids: string[] }>({ engine_enabled: true, paused_rule_ids: [] })
  const [availActions, setAvailActions] = useState<AvailableAction[]>([])
  const [rules, setRules] = useState<AutomationRule[]>([])
  const [runs, setRuns] = useState<AutomationRun[]>([])
  const [msg, setMsg] = useState<{ text: string; err?: boolean } | null>(null)
  const [busy, setBusy] = useState(false)

  // New webhook form
  const [whName, setWhName] = useState('')
  const [whKind, setWhKind] = useState<'bark' | 'generic_json'>('bark')
  const [whURL, setWhURL] = useState('')
  const [whSecret, setWhSecret] = useState('')

  // New rule quick form
  const [ruleName, setRuleName] = useState('')
  const [ruleEvent, setRuleEvent] = useState('github.alert')
  const [ruleAction, setRuleAction] = useState('notes_append_daily')
  const [ruleTitleTmpl, setRuleTitleTmpl] = useState('{{.summary}}')

  const load = useCallback(async () => {
    try {
      const [p, wh, as, rl, rn] = await Promise.all([
        api<PushLocalPrefs>('/api/push/prefs'),
        api<{ webhooks: PushWebhook[] }>('/api/push/webhooks'),
        api<{ local: { engine_enabled: boolean; paused_rule_ids: string[] }; available_actions: AvailableAction[] }>('/api/automation/settings'),
        api<{ rules: AutomationRule[] }>('/api/automation/rules'),
        api<{ runs: AutomationRun[] }>('/api/automation/runs'),
      ])
      setPrefs(p)
      setWebhooks(wh.webhooks || [])
      setAutoLocal(as.local || { engine_enabled: true, paused_rule_ids: [] })
      setAvailActions(as.available_actions || [])
      setRules(rl.rules || [])
      setRuns(rn.runs || [])
    } catch (e: any) {
      setMsg({ text: e?.message || '加载推送与自动化配置失败', err: true })
    }
  }, [])

  useEffect(() => {
    if (open) void load()
  }, [open, load])

  const savePrefs = async (next: PushLocalPrefs) => {
    setPrefs(next)
    try {
      await api('/api/push/prefs', { method: 'PUT', body: JSON.stringify(next) })
    } catch (e: any) {
      setMsg({ text: e?.message || '保存推送偏好失败', err: true })
    }
  }

  const addWebhook = async () => {
    if (!whName.trim() || !whURL.trim()) return
    setBusy(true)
    setMsg(null)
    try {
      await api('/api/push/webhooks', {
        method: 'POST',
        body: JSON.stringify({ name: whName.trim(), kind: whKind, url: whURL.trim(), secret: whSecret.trim(), enabled: true }),
      })
      setWhName('')
      setWhURL('')
      setWhSecret('')
      setMsg({ text: '已添加本机 Webhook 通道（不同步到其他设备）' })
      await load()
    } catch (e: any) {
      setMsg({ text: e?.message || '添加 Webhook 失败', err: true })
    } finally {
      setBusy(false)
    }
  }

  const testWebhook = async (id: string) => {
    setMsg(null)
    try {
      await api(`/api/push/webhooks/${id}/test`, { method: 'POST' })
      setMsg({ text: '测试通知已发送' })
      await load()
    } catch (e: any) {
      setMsg({ text: e?.message || '测试发送失败', err: true })
      await load()
    }
  }

  const deleteWebhook = async (id: string) => {
    await api(`/api/push/webhooks/${id}`, { method: 'DELETE' })
    await load()
  }

  const saveAutoLocal = async (next: { engine_enabled: boolean; paused_rule_ids: string[] }) => {
    setAutoLocal(next)
    await api('/api/automation/settings', { method: 'PUT', body: JSON.stringify(next) })
  }

  const createRule = async () => {
    if (!ruleName.trim()) return
    setBusy(true)
    setMsg(null)
    try {
      const argsTmpl =
        ruleAction === 'push_notify'
          ? { title: ruleTitleTmpl || '{{.summary}}', body: '{{.detail}}' }
          : ruleAction === 'notes_append_daily'
            ? { title: ruleTitleTmpl || '{{.summary}}', markdown: '{{.detail}}' }
            : { title: ruleTitleTmpl || '{{.summary}}' }
      await api('/api/automation/rules', {
        method: 'POST',
        body: JSON.stringify({
          name: ruleName.trim(),
          enabled: true,
          trigger: { event_type: ruleEvent },
          actions: [{ tool: ruleAction, args_template: argsTmpl }],
          cooldown_sec: 30,
          max_runs_per_hour: 20,
        }),
      })
      setRuleName('')
      setMsg({ text: '自动化规则已保存（经 module_records 自动多端 E2EE 同步）' })
      await load()
    } catch (e: any) {
      setMsg({ text: e?.message || '创建规则失败', err: true })
    } finally {
      setBusy(false)
    }
  }

  const toggleRulePause = async (id: string) => {
    const set = new Set(autoLocal.paused_rule_ids || [])
    if (set.has(id)) set.delete(id)
    else set.add(id)
    await saveAutoLocal({ ...autoLocal, paused_rule_ids: Array.from(set) })
  }

  const dryRunRule = async (id: string) => {
    const r = await api<{ matched: boolean; actions: any[] }>(`/api/automation/rules/${id}/test`, {
      method: 'POST',
      body: JSON.stringify({ summary: '模拟事件摘要', detail: '来自设置页 Dry-Run 测试', repo: 'tp-life/dashbord' }),
    })
    setMsg({ text: `模拟运行：matched=${String(r.matched)}，预览动作 ${r.actions?.length || 0} 条` })
  }

  const deleteRule = async (id: string) => {
    await api(`/api/automation/rules/${id}`, { method: 'DELETE' })
    await load()
  }

  if (!prefs) {
    return (
      <div className="flex items-center gap-2 py-8 text-[13px] text-muted">
        <Loader2 className="h-4 w-4 animate-spin" /> 正在加载推送与自动化配置…
      </div>
    )
  }

  return (
    <div className="space-y-4">
      {msg && (
        <div
          className={`rounded-lg border px-3 py-2 text-[12px] ${
            msg.err ? 'border-tone-err/30 bg-tone-err-soft text-tone-err' : 'border-tone-ok/30 bg-tone-ok-soft text-tone-ok'
          }`}
        >
          {msg.text}
        </div>
      )}

      {/* 1. Local Push Channels & Quiet Hours */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <Bell className="h-4 w-4 text-primary" />
            多渠道推送与免打扰（仅本机 · 不同步）
          </div>
        </div>
        <div className="flex flex-wrap gap-3 text-[12px]">
          <label className="flex items-center gap-1.5">
            <input type="checkbox" checked={prefs.web_push_enabled} onChange={(e) => void savePrefs({ ...prefs, web_push_enabled: e.target.checked })} />
            Web Push（PWA）
          </label>
          <label className="flex items-center gap-1.5">
            <input type="checkbox" checked={prefs.desktop_enabled} onChange={(e) => void savePrefs({ ...prefs, desktop_enabled: e.target.checked })} />
            桌面原生通知
          </label>
          <label className="flex items-center gap-1.5">
            <input type="checkbox" checked={prefs.webhook_enabled} onChange={(e) => void savePrefs({ ...prefs, webhook_enabled: e.target.checked })} />
            外部 Webhook
          </label>
        </div>
        <div className="flex flex-wrap items-center gap-2 rounded-lg bg-canvas px-2.5 py-2 text-[12px]">
          <label className="flex items-center gap-1.5 font-medium">
            <input
              type="checkbox"
              checked={prefs.quiet_hours.enabled}
              onChange={(e) => void savePrefs({ ...prefs, quiet_hours: { ...prefs.quiet_hours, enabled: e.target.checked } })}
            />
            免打扰时段
          </label>
          <input
            type="time"
            value={prefs.quiet_hours.start}
            onChange={(e) => void savePrefs({ ...prefs, quiet_hours: { ...prefs.quiet_hours, start: e.target.value } })}
            className="ui-input h-7 w-24 text-[12px]"
          />
          <span>至</span>
          <input
            type="time"
            value={prefs.quiet_hours.end}
            onChange={(e) => void savePrefs({ ...prefs, quiet_hours: { ...prefs.quiet_hours, end: e.target.value } })}
            className="ui-input h-7 w-24 text-[12px]"
          />
          <label className="ml-2 flex items-center gap-1.5 text-muted">
            <input
              type="checkbox"
              checked={prefs.quiet_hours.allow_critical}
              onChange={(e) => void savePrefs({ ...prefs, quiet_hours: { ...prefs.quiet_hours, allow_critical: e.target.checked } })}
            />
            严重告警（部署失败/服务崩溃）穿透
          </label>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {Object.entries(SOURCE_LABELS).map(([key, label]) => {
            const on = prefs.sources[key] !== false
            return (
              <button
                key={key}
                type="button"
                onClick={() => void savePrefs({ ...prefs, sources: { ...prefs.sources, [key]: !on } })}
                className={`rounded-full border px-2.5 py-1 text-[11px] ${
                  on ? 'border-primary/40 bg-primary/10 text-ink' : 'border-hairline bg-canvas text-muted line-through opacity-70'
                }`}
              >
                {label}
              </button>
            )
          })}
        </div>
      </div>

      {/* 2. External Webhooks */}
      <div className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <Webhook className="h-4 w-4 text-tone-info" />
          本机外部 Webhook（Bark / 通用 JSON · 密钥加密留存本机）
        </div>
        <div className="grid gap-2 sm:grid-cols-4">
          <input value={whName} onChange={(e) => setWhName(e.target.value)} placeholder="名称（如 我的手机 Bark）" className="ui-input text-[12px]" />
          <select value={whKind} onChange={(e) => setWhKind(e.target.value as any)} className="ui-input text-[12px]">
            <option value="bark">Bark</option>
            <option value="generic_json">通用 JSON Webhook</option>
          </select>
          <input value={whURL} onChange={(e) => setWhURL(e.target.value)} placeholder="https://api.day.app/..." className="ui-input text-[12px]" />
          <div className="flex gap-1.5">
            <input value={whSecret} onChange={(e) => setWhSecret(e.target.value)} placeholder="HMAC Secret（可选）" className="ui-input flex-1 text-[12px]" />
            <button type="button" disabled={busy} onClick={addWebhook} className="ui-btn ui-btn-primary shrink-0 px-2.5">
              <Plus className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
        {webhooks.length > 0 && (
          <div className="divide-y divide-hairline-soft text-[12px]">
            {webhooks.map((w) => (
              <div key={w.id} className="flex items-center justify-between gap-2 py-1.5">
                <div className="min-w-0">
                  <div className="font-medium text-ink">
                    {w.name} <span className="ml-1 rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-muted">{w.kind}</span>
                  </div>
                  <div className="truncate font-mono text-[11px] text-muted">
                    {w.url_masked}
                    {w.last_error ? ` · 错误: ${w.last_error}` : ''}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <button type="button" onClick={() => void testWebhook(w.id)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]">
                    <Send className="h-3 w-3" /> 测试
                  </button>
                  <button type="button" onClick={() => void deleteWebhook(w.id)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px] text-tone-err">
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* 3. Personal Automation Engine */}
      <div className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <Zap className="h-4 w-4 text-tone-warn" />
            轻量个人自动化规则（规则 E2EE 同步 · 本机独立开关）
          </div>
          <label className="flex items-center gap-1.5 text-[12px]">
            <input
              type="checkbox"
              checked={autoLocal.engine_enabled}
              onChange={(e) => void saveAutoLocal({ ...autoLocal, engine_enabled: e.target.checked })}
            />
            本机启用自动化引擎
          </label>
        </div>

        <div className="grid gap-2 sm:grid-cols-4">
          <input value={ruleName} onChange={(e) => setRuleName(e.target.value)} placeholder="规则名称" className="ui-input text-[12px]" />
          <select value={ruleEvent} onChange={(e) => setRuleEvent(e.target.value)} className="ui-input text-[12px]">
            {Object.entries(SOURCE_LABELS).map(([k, v]) => (
              <option key={k} value={k}>
                {v}
              </option>
            ))}
          </select>
          <select value={ruleAction} onChange={(e) => setRuleAction(e.target.value)} className="ui-input text-[12px]">
            <option value="push_notify">发送多渠道通知 (push_notify)</option>
            {availActions.map((a) => (
              <option key={a.name} value={a.name}>
                {a.title} ({a.name})
              </option>
            ))}
          </select>
          <div className="flex gap-1.5">
            <input value={ruleTitleTmpl} onChange={(e) => setRuleTitleTmpl(e.target.value)} placeholder="标题模板 {{.summary}}" className="ui-input flex-1 text-[12px]" />
            <button type="button" disabled={busy} onClick={createRule} className="ui-btn ui-btn-primary shrink-0 px-2.5">
              <Plus className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        {rules.length === 0 ? (
          <div className="text-[12px] text-muted">尚未创建自动化规则。</div>
        ) : (
          <div className="divide-y divide-hairline-soft text-[12px]">
            {rules.map((r) => {
              const paused = autoLocal.paused_rule_ids?.includes(r.id)
              return (
                <div key={r.id} className="flex items-center justify-between gap-2 py-1.5">
                  <div className="min-w-0">
                    <div className="font-medium text-ink">
                      {r.name}
                      {paused && <span className="ml-1.5 rounded bg-tone-warn-soft px-1.5 py-0.5 text-[10px] text-tone-warn">本机已暂停</span>}
                    </div>
                    <div className="font-mono text-[11px] text-muted">
                      {r.trigger.event_type} → {r.actions.map((a) => a.tool).join(', ')}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <button type="button" onClick={() => void toggleRulePause(r.id)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]">
                      {paused ? '本机恢复' : '本机暂停'}
                    </button>
                    <button type="button" onClick={() => void dryRunRule(r.id)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]">
                      <Play className="h-3 w-3" /> 模拟
                    </button>
                    <button type="button" onClick={() => void deleteRule(r.id)} className="ui-btn ui-btn-ghost h-7 px-2 text-[11px] text-tone-err">
                      <Trash2 className="h-3 w-3" />
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}

        {runs.length > 0 && (
          <div className="space-y-1 border-t border-hairline-soft pt-2">
            <div className="flex items-center justify-between text-[11px] text-muted">
              <span>本机最近执行记录（{runs.length} 条 · 不同步）</span>
              <button type="button" onClick={() => void load()} className="hover:text-ink">
                <RefreshCw className="h-3 w-3" />
              </button>
            </div>
            <div className="max-h-36 overflow-y-auto space-y-1 font-mono text-[11px] text-muted">
              {runs.slice(0, 15).map((rn) => (
                <div key={rn.id} className="flex items-center justify-between gap-2">
                  <span className="truncate">
                    [{rn.status}] {rn.rule_name} ({rn.event_type}) {rn.error_msg}
                  </span>
                  <span className="shrink-0">{new Date(rn.created_at).toLocaleTimeString()}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
