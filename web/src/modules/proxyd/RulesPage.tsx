import { useEffect, useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, Ban, Check, Eye, FileText, ListFilter, Loader2, Pencil, Plus, Search, Trash2, X } from 'lucide-react'
import { useShell } from '../../shell/context'
import { BASE, Btn, Card, Empty, ErrorBox, Modal, PageTitle, Segmented, Toggle, useProxydGet, type ActFn, type Overview } from './shared'

const RULE_TYPES = ['DOMAIN-SUFFIX', 'DOMAIN', 'DOMAIN-KEYWORD', 'DOMAIN-REGEX', 'IP-CIDR', 'IP-CIDR6', 'GEOIP', 'GEOSITE', 'PROCESS-NAME', 'DST-PORT', 'SRC-IP-CIDR', 'NETWORK']

type View = 'custom' | 'sources' | 'effective'

export function RulesPage({ ov, act, busy, active }: { ov: Overview; act: ActFn; busy: string; active: boolean }) {
  const [view, setView] = useState<View>('custom')
  return (
    <div className="space-y-5">
      <PageTitle title="访问规则" sub="自定义规则优先于订阅与内置规则，按顺序匹配；仅在「规则」模式下起作用">
        <Segmented
          value={view}
          busy={false}
          onChange={(v) => setView(v as View)}
          options={[
            { id: 'custom', label: '自定义规则' },
            { id: 'sources', label: '规则源与广告拦截' },
            { id: 'effective', label: '当前生效规则' },
          ]}
        />
      </PageTitle>
      {view === 'custom' && <CustomRules ov={ov} act={act} busy={busy} />}
      {view === 'sources' && <RuleSources act={act} busy={busy} active={active} />}
      {view === 'effective' && <EffectiveRules active={active} />}
    </div>
  )
}

function CustomRules({ ov, act, busy }: { ov: Overview; act: ActFn; busy: string }) {
  const { confirm } = useShell()
  const rules = ov.custom_rules
  const [type, setType] = useState('DOMAIN-SUFFIX')
  const [payload, setPayload] = useState('')
  const [target, setTarget] = useState('PROXY')
  const [editing, setEditing] = useState<{ i: number; text: string } | null>(null)
  const targets = useMemo(() => Array.from(new Set(['PROXY', 'DIRECT', 'REJECT', ...ov.groups.filter((g) => !g.builtin).map((g) => g.name), ...ov.imported_groups.map((g) => g.name)])), [ov.groups, ov.imported_groups])

  const add = async () => {
    if (await act('rule-add', 'POST', '/rules', { rule: `${type},${payload.trim()},${target}` }, '规则已添加')) setPayload('')
  }
  const move = (from: number, to: number) => act('rule-mv', 'POST', '/rules/reorder', { from, to })

  return (
    <>
      <div className="ui-card grid gap-2 p-4 text-xs sm:grid-cols-[170px_1fr_170px_auto]">
        <select className="ui-select-sm" value={type} onChange={(e) => setType(e.target.value)}>
          {RULE_TYPES.map((t) => (
            <option key={t}>{t}</option>
          ))}
        </select>
        <input
          className="ui-input-sm font-mono"
          value={payload}
          onChange={(e) => setPayload(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && payload.trim() && add()}
          placeholder={type.includes('IP') ? '192.168.0.0/16' : type === 'GEOIP' ? 'CN' : type === 'DST-PORT' ? '22' : type === 'NETWORK' ? 'udp' : 'example.com'}
        />
        <select className="ui-select-sm" value={target} onChange={(e) => setTarget(e.target.value)}>
          {targets.map((t) => (
            <option key={t}>{t}</option>
          ))}
        </select>
        <button
          type="button"
          disabled={!payload.trim() || busy === 'rule-add'}
          onClick={add}
          className="inline-flex h-8 items-center justify-center gap-1 rounded-lg bg-indigo-600 px-3 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
        >
          {busy === 'rule-add' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />} 添加
        </button>
      </div>
      <div className="ui-card divide-y divide-slate-800">
        {rules.map((r, i) => (
          <div key={i + r} className="flex items-center gap-2 px-4 py-1.5">
            <span className="w-6 shrink-0 text-right font-mono text-[11px] text-slate-600">{i + 1}</span>
            {editing?.i === i ? (
              <>
                <input className="ui-input-sm flex-1 font-mono" autoFocus value={editing.text} onChange={(e) => setEditing({ i, text: e.target.value })} />
                <Btn
                  icon={Check}
                  busy={busy === 'rule-u-' + i}
                  onClick={async () => {
                    if (await act('rule-u-' + i, 'PUT', `/rules/${i}`, { rule: editing.text.trim() }, '规则已更新')) setEditing(null)
                  }}
                />
                <Btn icon={X} onClick={() => setEditing(null)} />
              </>
            ) : (
              <>
                <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-slate-200">{r}</span>
                <Btn icon={ArrowUp} disabled={i === 0 || busy === 'rule-mv'} onClick={() => move(i, i - 1)} title="上移" />
                <Btn icon={ArrowDown} disabled={i === rules.length - 1 || busy === 'rule-mv'} onClick={() => move(i, i + 1)} title="下移" />
                <Btn icon={Pencil} onClick={() => setEditing({ i, text: r })} />
                <Btn
                  icon={Trash2}
                  danger
                  busy={busy === 'rule-d-' + i}
                  onClick={() =>
                    confirm({
                      title: '删除规则',
                      description: r,
                      confirmLabel: '删除',
                      danger: true,
                      onConfirm: () => {
                        act('rule-d-' + i, 'DELETE', `/rules/${i}`, undefined, '规则已删除')
                      },
                    })
                  }
                />
              </>
            )}
          </div>
        ))}
        {rules.length === 0 && <Empty>暂无自定义规则</Empty>}
      </div>
    </>
  )
}

interface RuleURL {
  name: string
  url: string
  count: number
  error?: string
  warn?: string
}

function RuleSources({ act, busy, active }: { act: ActFn; busy: string; active: boolean }) {
  const { confirm } = useShell()
  const ab = useProxydGet<{ enable: boolean; rule_url: string; effective: boolean }>('/adblock', active)
  const urls = useProxydGet<RuleURL[] | null>('/rule-urls', active)
  const [abURL, setAbURL] = useState('')
  const [form, setForm] = useState({ name: '', url: '' })
  const [content, setContent] = useState<{ name: string; text: string | null } | null>(null)
  useEffect(() => setAbURL(ab.data?.rule_url || ''), [ab.data?.rule_url])

  const setAdblock = async (enable: boolean, rule_url = '') => {
    if (await act('adblock', 'PUT', '/adblock', { enable, rule_url }, enable ? '广告拦截已开启' : '广告拦截已关闭')) ab.load()
  }
  const addURL = async () => {
    if (await act('ru-add', 'POST', '/rule-urls', { name: form.name.trim(), url: form.url.trim() }, '规则源已添加')) {
      setForm({ name: '', url: '' })
      urls.load()
    }
  }
  const view = async (name: string) => {
    setContent({ name, text: null })
    try {
      const res = await fetch(`${BASE}/rule-urls/${encodeURIComponent(name)}/content`)
      setContent({ name, text: res.ok ? await res.text() : `加载失败：HTTP ${res.status}` })
    } catch (e: any) {
      setContent({ name, text: `加载失败：${e.message}` })
    }
  }

  return (
    <>
      <Card title="广告拦截" icon={Ban} sub={ab.data ? (ab.data.effective ? '正在生效' : ab.data.enable ? '已开启（主端口处于非规则模式时不生效）' : '未开启') : undefined}>
        <div className="space-y-2 px-4 py-3 text-xs">
          <div className="flex items-center justify-between gap-3">
            <span className="text-slate-300">拦截广告与追踪域名（排在自定义规则与规则源之后，可用自定义规则加白）</span>
            {ab.data && <Toggle checked={ab.data.enable} busy={busy === 'adblock'} onChange={(v) => setAdblock(v)} />}
          </div>
          <div className="flex items-center gap-2">
            <input className="ui-input-sm flex-1 font-mono" value={abURL} onChange={(e) => setAbURL(e.target.value)} placeholder="留空使用默认 Loyalsoldier reject 域名集；自定义需为 domain 行为 YAML payload" />
            <Btn primary busy={busy === 'adblock'} disabled={!ab.data || abURL === ab.data.rule_url} onClick={() => setAdblock(ab.data!.enable, abURL.trim())}>
              保存地址
            </Btn>
          </div>
        </div>
        <ErrorBox msg={ab.err} />
      </Card>

      <Card title="远程规则源" icon={FileText} sub="跟随订阅刷新拉取；支持 mihomo 规则文本（每行 类型,内容,策略）与 gfwlist（base64），排在自定义规则之后">
        <div className="divide-y divide-slate-800">
          {(urls.data || []).map((u) => (
            <div key={u.name} className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-slate-200">{u.name}</span>
                  <span className="text-[12px] text-slate-500">{u.count} 条</span>
                  {u.error && <span className="text-[12px] text-rose-300">{u.error}</span>}
                  {u.warn && <span className="text-[12px] text-amber-300">{u.warn}</span>}
                </div>
                <div className="truncate font-mono text-[11px] text-slate-500">{u.url}</div>
              </div>
              <div className="flex items-center gap-0.5">
                <Btn icon={Eye} onClick={() => view(u.name)} />
                <Btn
                  icon={Trash2}
                  danger
                  busy={busy === 'ru-d-' + u.name}
                  onClick={() =>
                    confirm({
                      title: '删除规则源',
                      description: `确定删除「${u.name}」？`,
                      confirmLabel: '删除',
                      danger: true,
                      onConfirm: async () => {
                        if (await act('ru-d-' + u.name, 'DELETE', `/rule-urls/${encodeURIComponent(u.name)}`, undefined, '规则源已删除')) urls.load()
                      },
                    })
                  }
                />
              </div>
            </div>
          ))}
          {urls.data && urls.data.length === 0 && <Empty>暂无远程规则源</Empty>}
          <div className="grid gap-2 px-4 py-3 text-xs sm:grid-cols-[160px_1fr_auto]">
            <input className="ui-input-sm" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="名称" />
            <input className="ui-input-sm font-mono" value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} placeholder="https://.../rules.txt" />
            <button
              type="button"
              disabled={!form.name.trim() || !form.url.trim() || busy === 'ru-add'}
              onClick={addURL}
              className="inline-flex h-8 items-center justify-center gap-1 rounded-lg bg-indigo-600 px-3 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              <Plus className="h-3.5 w-3.5" /> 添加
            </button>
          </div>
        </div>
        <ErrorBox msg={urls.err} />
      </Card>

      {content && (
        <Modal title={`规则源内容 · ${content.name}`} onClose={() => setContent(null)} wide>
          {content.text === null ? (
            <Loader2 className="h-4 w-4 animate-spin text-slate-500" />
          ) : (
            <pre className="max-h-[60vh] overflow-auto rounded-lg ui-code p-3 font-mono text-[12px] text-slate-300">{content.text}</pre>
          )}
        </Modal>
      )}
    </>
  )
}

interface Effective {
  available: boolean
  total: number
  matched: number
  offset: number
  limit: number
  sources: { source: string; label: string; count: number }[] | null
  rules: { position: number; line: string; source: string; source_label: string }[] | null
}

const PAGE = 100

function EffectiveRules({ active }: { active: boolean }) {
  const [source, setSource] = useState('')
  const [q, setQ] = useState('')
  const [query, setQuery] = useState('')
  const [offset, setOffset] = useState(0)
  useEffect(() => {
    const t = setTimeout(() => {
      setQuery(q)
      setOffset(0)
    }, 300)
    return () => clearTimeout(t)
  }, [q])
  const params = new URLSearchParams({ limit: String(PAGE), offset: String(offset) })
  if (source) params.set('source', source)
  if (query) params.set('q', query)
  const { data, err } = useProxydGet<Effective>(`/rules/effective?${params}`, active)

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <ListFilter className="h-3.5 w-3.5 text-slate-500" />
        <select
          className="ui-select-sm"
          value={source}
          onChange={(e) => {
            setSource(e.target.value)
            setOffset(0)
          }}
        >
          <option value="">全部来源</option>
          {(data?.sources || []).map((s) => (
            <option key={s.source} value={s.source}>
              {s.label}（{s.count}）
            </option>
          ))}
        </select>
        <div className="relative">
          <Search className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-slate-500" />
          <input className="ui-input-sm w-64 pl-7" value={q} onChange={(e) => setQ(e.target.value)} placeholder="按规则文本过滤，例如 google" />
        </div>
        {data && <span className="text-slate-500">匹配 {data.matched} / 共 {data.total} 条</span>}
      </div>
      <ErrorBox msg={err} />
      {data && !data.available && <div className="text-xs text-slate-500">代理未运行，暂无生效规则</div>}
      <div className="ui-card divide-y divide-slate-800/70">
        {(data?.rules || []).map((r) => (
          <div key={r.position} className="flex items-center gap-3 px-4 py-1">
            <span className="w-10 shrink-0 text-right font-mono text-[11px] text-slate-600">{r.position + 1}</span>
            <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-slate-200">{r.line}</span>
            <span className="shrink-0 text-[11px] text-slate-500">{r.source_label}</span>
          </div>
        ))}
        {data && (data.rules || []).length === 0 && <Empty>没有匹配的规则</Empty>}
      </div>
      {data && data.matched > PAGE && (
        <div className="flex items-center justify-end gap-2 text-xs text-slate-400">
          <Btn disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>
            上一页
          </Btn>
          <span>
            {offset + 1}-{Math.min(offset + PAGE, data.matched)}
          </span>
          <Btn disabled={offset + PAGE >= data.matched} onClick={() => setOffset(offset + PAGE)}>
            下一页
          </Btn>
        </div>
      )}
    </div>
  )
}
