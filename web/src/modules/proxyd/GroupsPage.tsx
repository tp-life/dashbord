import { useMemo, useState } from 'react'
import { Check as CheckIcon, ChevronDown, Layers, Pencil, Plus, Search, Trash2, Waypoints } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Btn, Card, Delay, Empty, srcLabel, Field, Modal, ModalActions, PageTitle, Row, type ActFn, type GroupEntry, type NodeEntry, type Overview } from './shared'

const GROUP_TYPES = [
  { id: 'url-test', label: '自动测速（url-test）' },
  { id: 'fallback', label: '故障转移（fallback）' },
  { id: 'load-balance', label: '负载均衡（load-balance）' },
  { id: 'select', label: '手动选择（select）' },
]

const SPECIAL: Record<string, string> = { AUTO: '自动最快（AUTO）', DIRECT: '直连（DIRECT）', REJECT: '拒绝（REJECT）' }

interface GroupForm {
  original?: string
  name: string
  port: string
  type: string
  source: 'nodes' | 'subscription'
  subscription: string
  nodes: string[]
}

export function GroupsPage({ ov, act, busy }: { ov: Overview; act: ActFn; busy: string }) {
  const { confirm } = useShell()
  const [form, setForm] = useState<GroupForm | null>(null)
  const [picking, setPicking] = useState(false)
  const alive = useMemo(() => ov.nodes.filter((n) => n.alive).map((n) => n.name), [ov.nodes])
  const proxy = ov.groups.find((g) => g.builtin)
  const custom = ov.groups.filter((g) => !g.builtin)
  const enc = encodeURIComponent

  const select = (g: GroupEntry | { name: string }, node: string, imported = false) =>
    act('sel-' + g.name, 'POST', `/${imported ? 'imported-groups' : 'groups'}/${enc(g.name)}/select`, { node }, `${g.name} 出口已切换到「${SPECIAL[node] || node}」`)

  const nextPort = () => {
    const used = new Set([ov.mixed_port, ov.auto_port, ...ov.groups.map((g) => g.port), ...ov.port_assignments.map((p) => p.port)])
    let p = 41000
    while (used.has(p)) p++
    return String(p)
  }

  const save = async () => {
    if (!form) return
    const body = {
      name: form.name.trim(),
      port: Number.parseInt(form.port, 10) || 0,
      type: form.type,
      subscription: form.source === 'subscription' ? form.subscription : '',
      nodes: form.source === 'nodes' ? form.nodes : [],
    }
    const ok = form.original ? await act('grp-save', 'PUT', `/groups/${enc(form.original)}`, body, '分组已更新') : await act('grp-save', 'POST', '/groups', body, '分组已创建')
    if (ok) setForm(null)
  }

  return (
    <div className="space-y-5">
      <PageTitle title="策略分组" sub="默认出口决定规则模式下未命中规则的流量；自定义分组各自提供一个独立代理端口">
        <button
          type="button"
          onClick={() => setForm({ name: '', port: nextPort(), type: 'url-test', source: 'nodes', subscription: '', nodes: [] })}
          className="ui-btn ui-btn-primary"
        >
          <Plus className="h-3.5 w-3.5" /> 新建分组
        </button>
      </PageTitle>

      {proxy && (
        <Card>
          <Row icon={Waypoints} title="默认出口（PROXY）" sub={proxy.selected === 'AUTO' ? '由 AUTO 测速组选择延迟最低的可用节点' : proxy.selected === 'DIRECT' ? '不经过节点直接访问' : '固定使用所选节点或分组'}>
            <button type="button" className="ui-btn max-w-xs" disabled={busy === 'sel-PROXY'} onClick={() => setPicking(true)}>
              <span className="truncate">{proxy.selected ? SPECIAL[proxy.selected] || proxy.selected : '（未选择）'}</span>
              <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted" />
            </button>
          </Row>
        </Card>
      )}

      <Card title="自定义分组" icon={Layers}>
        <div className="divide-y divide-hairline-soft">
          {custom.map((g) => {
            const members = g.subscription ? ov.nodes.filter((n) => n.subscription === g.subscription) : ov.nodes.filter((n) => g.nodes?.includes(n.name))
            const stale = g.subscription ? [] : (g.nodes || []).filter((n) => !ov.nodes.some((x) => x.name === n))
            const aliveMembers = members.filter((n) => n.alive)
            return (
              <div key={g.name} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    <span className="font-medium text-ink">{g.name}</span>
                    <span className="rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">{g.type || 'url-test'}</span>
                    <span className="font-mono text-[12px] text-tone-info">:{g.port}</span>
                    <span className="text-[12px] text-muted">
                      {g.subscription ? `跟随订阅「${g.subscription}」` : `${g.nodes?.length || 0} 个节点`} · {aliveMembers.length} 个可用
                    </span>
                    {stale.length > 0 && <span className="text-[12px] text-tone-warn">{stale.length} 个成员已失效</span>}
                  </div>
                  {g.type !== 'select' && g.selected && <div className="mt-0.5 text-[12px] text-muted">当前：{g.selected}</div>}
                </div>
                <div className="flex items-center gap-1">
                  {g.type === 'select' && (
                    <select className="ui-select-sm max-w-[220px]" disabled={busy === 'sel-' + g.name} value={g.selected || ''} onChange={(e) => select(g, e.target.value)}>
                      {!g.selected && <option value="">（未选择）</option>}
                      {aliveMembers.map((n) => (
                        <option key={n.name}>{n.name}</option>
                      ))}
                    </select>
                  )}
                  {stale.length > 0 && (
                    <Btn
                      busy={busy === 'grp-save'}
                      onClick={() =>
                        act('grp-save', 'PUT', `/groups/${enc(g.name)}`, { name: g.name, port: g.port, type: g.type || 'url-test', subscription: '', nodes: (g.nodes || []).filter((n) => !stale.includes(n)) }, '已清除失效成员')
                      }
                    >
                      清除失效
                    </Btn>
                  )}
                  <Btn
                    icon={Pencil}
                    onClick={() =>
                      setForm({ original: g.name, name: g.name, port: String(g.port), type: g.type || 'url-test', source: g.subscription ? 'subscription' : 'nodes', subscription: g.subscription || '', nodes: g.nodes || [] })
                    }
                  />
                  <Btn
                    icon={Trash2}
                    danger
                    busy={busy === 'grp-d-' + g.name}
                    onClick={() =>
                      confirm({
                        title: '删除分组',
                        description: `确定删除分组「${g.name}」？引用它的规则需要另行调整。`,
                        confirmLabel: '删除',
                        danger: true,
                        onConfirm: () => {
                          act('grp-d-' + g.name, 'DELETE', `/groups/${enc(g.name)}`, undefined, '分组已删除')
                        },
                      })
                    }
                  />
                </div>
              </div>
            )
          })}
          {custom.length === 0 && <Empty>暂无自定义分组</Empty>}
        </div>
      </Card>

      {ov.imported_groups.length > 0 && (
        <Card title="订阅导入的分组" icon={Layers} sub="来自开启了「导入规则与分组」的订阅；可为其指定出口">
          <div className="divide-y divide-hairline-soft">
            {ov.imported_groups.map((g) => (
              <div key={g.name} className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-ink">{g.authored_name || g.name}</span>
                    <span className="rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">{g.type}</span>
                    {g.fallback_applied && <span className="text-[11px] text-tone-warn">已兜底到默认出口</span>}
                  </div>
                  <div className="text-[12px] text-muted">
                    {g.subscription} · {g.members} 个成员（{g.proxy_members} 个代理节点）
                  </div>
                </div>
                {g.select_enabled ? (
                  <select className="ui-select-sm max-w-[220px]" disabled={busy === 'sel-' + g.name} value={g.selected || ''} onChange={(e) => select(g, e.target.value, true)}>
                    {!g.selected && <option value="">（默认）</option>}
                    <option value="DIRECT">{SPECIAL.DIRECT}</option>
                    <option value="REJECT">{SPECIAL.REJECT}</option>
                    {alive.map((n) => (
                      <option key={n}>{n}</option>
                    ))}
                  </select>
                ) : (
                  <span className="text-[12px] text-muted">{g.selected || '自动'}</span>
                )}
              </div>
            ))}
          </div>
        </Card>
      )}

      {picking && proxy && (
        <ExitPicker
          current={proxy.selected || ''}
          groups={custom}
          nodes={ov.nodes}
          onClose={() => setPicking(false)}
          onPick={(v) => {
            setPicking(false)
            if (v !== proxy.selected) select(proxy, v)
          }}
        />
      )}

      {form && (
        <Modal title={form.original ? `编辑分组 · ${form.original}` : '新建分组'} onClose={() => setForm(null)} wide>
          <div className="grid grid-cols-3 gap-3">
            <div className="col-span-2">
              <Field label="名称">
                <input className="ui-input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="香港" />
              </Field>
            </div>
            <Field label="代理端口">
              <input className="ui-input font-mono" value={form.port} onChange={(e) => setForm({ ...form, port: e.target.value })} />
            </Field>
          </div>
          <Field label="类型">
            <select className="ui-select" value={form.type} onChange={(e) => setForm({ ...form, type: e.target.value })}>
              {GROUP_TYPES.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="成员来源">
            <div className="flex gap-4">
              <label className="flex items-center gap-1.5 text-body">
                <input type="radio" className="" checked={form.source === 'nodes'} onChange={() => setForm({ ...form, source: 'nodes' })} /> 指定节点
              </label>
              <label className="flex items-center gap-1.5 text-body">
                <input type="radio" className="" checked={form.source === 'subscription'} onChange={() => setForm({ ...form, source: 'subscription' })} /> 跟随订阅的全部可用节点
              </label>
            </div>
          </Field>
          {form.source === 'subscription' ? (
            <select className="ui-select" value={form.subscription} onChange={(e) => setForm({ ...form, subscription: e.target.value })}>
              <option value="">选择订阅…</option>
              {ov.subscriptions.map((s) => (
                <option key={s.name}>{s.name}</option>
              ))}
            </select>
          ) : (
            <NodePicker all={ov.nodes.map((n) => ({ name: n.name, alive: n.alive, sub: n.subscription }))} value={form.nodes} onChange={(nodes) => setForm({ ...form, nodes })} />
          )}
          <ModalActions
            busy={busy === 'grp-save'}
            disabled={!form.name.trim() || !Number.parseInt(form.port, 10) || (form.source === 'nodes' ? form.nodes.length === 0 : !form.subscription)}
            onCancel={() => setForm(null)}
            onOk={save}
          />
        </Modal>
      )}
    </div>
  )
}

function NodePicker({ all, value, onChange }: { all: { name: string; alive: boolean; sub: string }[]; value: string[]; onChange: (v: string[]) => void }) {
  const [q, setQ] = useState('')
  const shown = all.filter((n) => !q || n.name.toLowerCase().includes(q.toLowerCase()))
  const toggle = (name: string) => onChange(value.includes(name) ? value.filter((x) => x !== name) : [...value, name])
  return (
    <div className="rounded-lg border border-hairline-soft">
      <div className="flex items-center gap-2 border-b border-hairline-soft p-2">
        <input className="ui-input-sm flex-1" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索节点" />
        <span className="text-[12px] text-muted">已选 {value.length}</span>
        <button type="button" className="text-[12px] text-tone-info hover:underline" onClick={() => onChange(Array.from(new Set([...value, ...shown.map((n) => n.name)])))}>
          全选当前
        </button>
        <button type="button" className="text-[12px] text-muted hover:underline" onClick={() => onChange([])}>
          清空
        </button>
      </div>
      <div className="max-h-56 overflow-y-auto p-1">
        {shown.map((n) => (
          <label key={n.name} className="flex cursor-pointer items-center gap-2 rounded px-2 py-1 hover:bg-surface-strong">
            <input type="checkbox" className="" checked={value.includes(n.name)} onChange={() => toggle(n.name)} />
            <span className={`truncate ${n.alive ? 'text-ink' : 'text-muted'}`}>{n.name}</span>
            <span className="ml-auto shrink-0 text-[11px] text-muted-soft">{srcLabel(n.sub)}</span>
          </label>
        ))}
        {shown.length === 0 && <Empty>没有节点</Empty>}
      </div>
    </div>
  )
}

/** Default-exit chooser: special targets, custom groups and every node laid out in a three-column grid. */
function ExitPicker({ current, groups, nodes, onPick, onClose }: { current: string; groups: GroupEntry[]; nodes: NodeEntry[]; onPick: (v: string) => void; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [src, setSrc] = useState('')
  const [aliveOnly, setAliveOnly] = useState(false)
  const sources = useMemo(() => Array.from(new Set(nodes.map((n) => n.subscription || 'manual'))), [nodes])
  const kw = q.trim().toLowerCase()
  const hit = (name: string) => !kw || name.toLowerCase().includes(kw)
  const shownGroups = groups.filter((g) => hit(g.name))
  const shownNodes = nodes.filter((n) => hit(n.name) && (!src || (n.subscription || 'manual') === src) && (!aliveOnly || n.alive))
  const aliveCount = nodes.filter((n) => n.alive).length

  return (
    <Modal title="选择默认出口" onClose={onClose} wide="xl">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-[200px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input autoFocus className="ui-input pl-8" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索节点或分组" />
        </div>
        {sources.length > 1 && (
          <select className="ui-select-sm w-auto" value={src} onChange={(e) => setSrc(e.target.value)}>
            <option value="">全部来源</option>
            {sources.map((s) => (
              <option key={s} value={s}>
                {srcLabel(s)}
              </option>
            ))}
          </select>
        )}
        <label className="flex items-center gap-1.5 text-[12px] text-muted">
          <input type="checkbox" checked={aliveOnly} onChange={(e) => setAliveOnly(e.target.checked)} /> 仅显示可用
        </label>
      </div>

      {!kw && (
        <PickSection title="内置">
          {(['AUTO', 'DIRECT'] as const).map((k) => (
            <PickCell key={k} active={current === k} onClick={() => onPick(k)} title={SPECIAL[k]} sub={k === 'AUTO' ? '延迟最低的可用节点' : '不经过节点'} />
          ))}
        </PickSection>
      )}

      {shownGroups.length > 0 && (
        <PickSection title="分组">
          {shownGroups.map((g) => (
            <PickCell key={g.name} active={current === g.name} onClick={() => onPick(g.name)} title={g.name} sub={`${g.type || 'url-test'} · :${g.port}`} />
          ))}
        </PickSection>
      )}

      <PickSection title={`节点（${aliveCount}/${nodes.length} 可用）`}>
        {shownNodes.map((n) => (
          <PickCell key={n.name} active={current === n.name} dim={!n.alive} onClick={() => onPick(n.name)} title={n.name} sub={srcLabel(n.subscription)} right={<Delay n={n} />} />
        ))}
      </PickSection>
      {shownNodes.length === 0 && <Empty>没有匹配的节点</Empty>}
    </Modal>
  )
}

function PickSection({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="mb-1.5 text-[12px] font-medium text-muted">{title}</div>
      <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2 md:grid-cols-3">{children}</div>
    </div>
  )
}

function PickCell({ title, sub, right, active, dim, onClick }: { title: string; sub?: string; right?: React.ReactNode; active: boolean; dim?: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={title}
      className={`flex min-w-0 items-center gap-2 rounded-lg border px-3 py-2 text-left transition-colors ${
        active ? 'border-tone-info bg-tone-info-soft' : 'border-hairline-soft hover:bg-surface-strong'
      }`}
    >
      <div className="min-w-0 flex-1">
        <div className={`truncate text-[13px] ${dim ? 'text-muted' : 'text-ink'}`}>{title}</div>
        {sub && <div className="truncate text-[11px] text-muted-soft">{sub}</div>}
      </div>
      {right}
      {active && <CheckIcon className="h-3.5 w-3.5 shrink-0 text-tone-info" />}
    </button>
  )
}
