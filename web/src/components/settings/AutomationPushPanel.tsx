// 本机通知策略和自动化规则编辑器只使用宿主公开接口。草稿和预览样本不进入同步记录。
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
  stop_on_failure?: boolean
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

// 学习通知经授权后直接交给推送通道，没有同名的自动化事件，不能将它列入触发器选项。
const NOTIFICATION_SOURCES = { ...SOURCE_LABELS, 'practice.advice.v1': '学习建议（需单独授权）' }

/** 输入设置面板的打开状态，返回通知与流程管理界面。网络异常由面板就地提示。 */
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

  // 行情流程允许多步配置；其他事件保留原有快捷创建方式。
  const [editing, setEditing] = useState<AutomationRule | null>(null)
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

  /** 无参数，打开新的行情草稿，不产生订阅和真实动作。 */
  function newMarketFlow() {
    setEditing({
      id: '',
      name: '',
      enabled: true,
      trigger: { event_type: 'market.alert' },
      actions: [{ tool: 'push_notify', args_template: {} }],
      cooldown_sec: 30,
      max_runs_per_hour: 20,
      stop_on_failure: true,
    })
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

  /** 输入已保存的流程标识，异步读取模拟结果，模板和权限错误就地显示，网络失败不会触发真实执行。 */
  const dryRunRule = async (id: string) => {
    try {
      const r = await api<FlowPreview>(`/api/automation/rules/${id}/test`, {
        method: 'POST',
        body: JSON.stringify({ summary: '模拟事件摘要', detail: '来自设置页 Dry-Run 测试', repo: 'tp-life/dashbord' }),
      })
      setMsg({
        text:
          (r.matched ? '匹配' : '未匹配') +
          ' · 仅预览，未执行 · ' +
          r.actions
            .map((a) => a.tool + ' ' + (a.error || (!a.allowed ? '未授权' : a.delivery || JSON.stringify(a.args))))
            .join(' · '),
      })
    } catch (e) {
      setMsg({ text: e instanceof Error ? e.message : '模拟运行失败', err: true })
    }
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
          {Object.entries(NOTIFICATION_SOURCES).map(([key, label]) => {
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

        <button type="button" className="ui-btn ui-btn-ghost text-xs" onClick={newMarketFlow}>配置行情联动流程</button>
        {editing && <MarketFlow key={editing.id} initial={editing} tools={availActions} close={() => setEditing(null)} refresh={load} />}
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
                    {['market.alert', 'market.source.v1'].includes(r.trigger.event_type) && (
                      <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[11px]" onClick={() => setEditing(r)}>
                        编辑
                      </button>
                    )}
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

/** 仅表示模拟服务返回的渲染结果。工具存在与真实执行成功属于不同的判断。 */
interface FlowPreview {
  matched: boolean
  actions: Array<{ tool: string; allowed: boolean; args: unknown; delivery?: string; error?: string }>
}

/** 输入安全动作名，返回该动作的参数草稿。占位符由宿主渲染，未知动作由用户填写参数。 */
function flowDefaults(tool: string): Record<string, string> {
  const title = '{{.summary}}',
    markdown = '{{.detail}}'
  switch (tool) {
    case 'notes_append':
      return { note_id: '', markdown }
    case 'notes_create':
    case 'notes_append_daily':
      return { title, markdown }
    case 'schedule_create_event':
      return { title, start_at: '{{.occurred_at}}', description: markdown }
    case 'schedule_create_todo':
      return { title }
    case 'collect_quick_save':
      return { kind: 'text', title, content: markdown }
    default:
      return {}
  }
}

/** 输入已有规则、动作目录和关闭及刷新回调，返回行情流程编辑区。仅成功保存才写同步记录，解析和权限错误保持原草稿。 */
function MarketFlow({
  initial,
  tools,
  close,
  refresh,
}: {
  initial: AutomationRule
  tools: AvailableAction[]
  close: () => void
  refresh: () => Promise<void>
}) {
  // 旧规则省略零值冷却和默认限额，编辑器与服务端保存时采用同一套默认值。
  const [rule, setRule] = useState<AutomationRule>({
    ...initial,
    cooldown_sec: initial.cooldown_sec ?? 0,
    max_runs_per_hour: initial.max_runs_per_hour || 20,
  })
  const [steps, setSteps] = useState(
    initial.actions.map((a) => ({ tool: a.tool, text: JSON.stringify(a.args_template || {}, null, 2) })),
  )
  const [filters, setFilters] = useState(JSON.stringify(initial.trigger.filters || []))
  const [sampleRef, setSampleRef] = useState('us:AAPL')
  const [preview, setPreview] = useState<FlowPreview | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const source = rule.trigger.event_type === 'market.source.v1'
  const actions = [{ name: 'push_notify', title: '复用统一行情通知' }, ...tools]

  /** 输入步骤序号和新值，返回空值。按位置更新单个动作，不让切换工具后残留旧工具的私有参数。 */
  function replace(index: number, next: { tool: string; text: string }) {
    setSteps(steps.map((step, i) => (i === index ? next : step)))
  }

  /** 输入是否保存，返回异步完成状态。每次保存前重新请求只读预览，防止目录撤权或模板变更后沿用旧判断。 */
  async function submitFlow(save: boolean) {
    setBusy(true)
    setError('')
    try {
      const parsed = JSON.parse(filters)
      if (
        !Array.isArray(parsed) ||
        parsed.some(
          (f) =>
            !f ||
            typeof f.field !== 'string' ||
            !f.field.trim() ||
            typeof f.value !== 'string' ||
            !['eq', 'neq', 'prefix', 'contains', ''].includes(f.op || ''),
        )
      )
        throw Error('请核对筛选条件的字段、运算和文本值')
      if (
        !Number.isInteger(rule.cooldown_sec) ||
        Number(rule.cooldown_sec) < 0 ||
        !Number.isInteger(rule.max_runs_per_hour) ||
        !rule.max_runs_per_hour ||
        rule.max_runs_per_hour > 60
      )
        throw Error('冷却须为非负整数，每小时限额为 1 至 60')
      const draft = {
        ...rule,
        trigger: { event_type: rule.trigger.event_type, filters: parsed },
        actions: steps.map((step) => {
          const args = JSON.parse(step.text)
          if (!args || Array.isArray(args) || typeof args !== 'object') throw Error('动作参数应为 JSON 对象')
          if (step.tool === 'notes_append' && !args.note_id?.trim()) throw Error('请填写目标笔记 ID')
          if (step.tool === 'schedule_create_event' && !args.start_at?.trim()) throw Error('请填写日程开始时间')
          return { tool: step.tool, args_template: args }
        }),
      }
      // 使用固定脱敏样本。中断事件没有有效价格，不能把样本价格带给依赖数值的动作。
      const at = '2026-01-02T12:00:00Z'
      const sample = {
        type: rule.trigger.event_type,
        ref: sampleRef,
        occurred_at: at,
        source: 'market-v2',
        summary: '行情模拟',
        detail: '仅预览，未执行',
        actual_source: '模拟样本',
        event_id: 'example',
        dedup_key: 'example',
        ...(source
          ? { kind: 'interrupted', quality: 'interrupted' }
          : {
              kind: 'above',
              rule_id: 'example-rule',
              rule_version: '1',
              quote_at: at,
              value: '101',
              unit: 'price',
              quality: 'valid',
            }),
      }
      const result = await api<FlowPreview>('/api/automation/preview', {
        method: 'POST',
        body: JSON.stringify({ rule: draft, sample }),
      })
      setPreview(result)
      if (!save) return
      if (!rule.name.trim()) throw Error('请填写流程名称')
      if (result.actions.some((a) => !a.allowed || a.error)) throw Error('请先修复无权限或模板错误的动作')
      await api('/api/automation/rules' + (rule.id ? '/' + encodeURIComponent(rule.id) : ''), {
        method: rule.id ? 'PUT' : 'POST',
        body: JSON.stringify(draft),
      })
      await refresh()
      close()
    } catch (e) {
      setError(e instanceof Error ? e.message : '流程请求失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <fieldset
      disabled={busy}
      onChange={() => setPreview(null)}
      className="space-y-3 rounded-lg border border-hairline-soft p-3 text-xs"
    >
      <legend>行情联动流程</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        <label>
          名称
          <input
            className="ui-input w-full"
            value={rule.name}
            onChange={(e) => setRule({ ...rule, name: e.target.value })}
          />
        </label>
        <label>
          触发事件
          <select
            className="ui-input w-full"
            value={rule.trigger.event_type}
            onChange={(e) => setRule({ ...rule, trigger: { event_type: e.target.value } })}
          >
            <option value="market.alert">用户规则命中</option>
            <option value="market.source.v1">监控中断与恢复</option>
          </select>
        </label>
        <label>
          冷却秒数
          <input
            className="ui-input w-full"
            type="number"
            min="0"
            value={rule.cooldown_sec ?? 0}
            onChange={(e) => setRule({ ...rule, cooldown_sec: Number(e.target.value) })}
          />
        </label>
        <label>
          每小时上限
          <input
            className="ui-input w-full"
            type="number"
            min="1"
            max="60"
            value={rule.max_runs_per_hour ?? 20}
            onChange={(e) => setRule({ ...rule, max_runs_per_hour: Number(e.target.value) })}
          />
        </label>
      </div>
      <label className="block">
        筛选条件（JSON 数组，留 [] 匹配全部）
        <textarea className="ui-input w-full font-mono" value={filters} onChange={(e) => setFilters(e.target.value)} />
      </label>
      <p className="break-all text-muted">
        {'示例 [{"field":"ref","op":"eq","value":"us:AAPL"}] · 可用 eq、neq、contains、prefix'}
      </p>
      {steps.map((step, i) => (
        <div key={i} className="space-y-1">
          <div className="flex items-center gap-2">
            第 {i + 1} 步
            <select
              aria-label={'动作 ' + (i + 1)}
              className="ui-input min-w-0 flex-1"
              value={step.tool}
              onChange={(e) =>
                replace(i, { tool: e.target.value, text: JSON.stringify(flowDefaults(e.target.value), null, 2) })
              }
            >
              {!actions.some((a) => a.name === step.tool) && <option value={step.tool}>不可用 · {step.tool}</option>}
              {actions.map((a) => (
                <option value={a.name} key={a.name}>
                  {a.title}
                </option>
              ))}
            </select>
            <button
              type="button"
              disabled={steps.length === 1}
              onClick={() => {
                setSteps(steps.filter((_, n) => n !== i))
                setPreview(null)
              }}
            >
              移除
            </button>
          </div>
          {step.tool === 'push_notify' ? (
            <p className="text-muted">沿用统一推送与免打扰策略，不重复通知。</p>
          ) : (
            <label className="block">
              参数模板
              <textarea
                className="ui-input w-full font-mono"
                rows={5}
                value={step.text}
                onChange={(e) => replace(i, { ...step, text: e.target.value })}
              />
            </label>
          )}
        </div>
      ))}
      <button
        type="button"
        className="ui-btn ui-btn-ghost"
        onClick={() => {
          setSteps([
            ...steps,
            { tool: 'notes_append_daily', text: JSON.stringify(flowDefaults('notes_append_daily'), null, 2) },
          ])
          setPreview(null)
        }}
      >
        添加步骤
      </button>
      <label className="block">
        <input
          type="checkbox"
          checked={!!rule.stop_on_failure}
          onChange={(e) => setRule({ ...rule, stop_on_failure: e.target.checked })}
        />{' '}
        任一步失败后停止后续步骤
      </label>
      <label className="block">
        模拟标的
        <input className="ui-input ml-2" value={sampleRef} onChange={(e) => setSampleRef(e.target.value)} />
      </label>
      <div className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn ui-btn-ghost" onClick={() => void submitFlow(false)}>
          预览流程
        </button>
        <button type="button" className="ui-btn ui-btn-primary" onClick={() => void submitFlow(true)}>
          保存流程
        </button>
        <button type="button" className="ui-btn ui-btn-ghost" onClick={close}>
          取消
        </button>
      </div>
      {error && (
        <p role="alert" className="text-tone-err">
          {error}
        </p>
      )}
      {preview && (
        <div aria-live="polite" className="space-y-1 break-all">
          <b>{preview.matched ? '样本匹配' : '样本未匹配'} · 未执行任何动作</b>
          {preview.actions.map((a, i) => (
            <p key={i}>
              {i + 1}. {a.tool} · {a.allowed ? '目录允许' : '无权限'} · {a.error || a.delivery || JSON.stringify(a.args)}
            </p>
          ))}
        </div>
      )}
    </fieldset>
  )
}
