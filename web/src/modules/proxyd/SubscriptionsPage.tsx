import { useState } from 'react'
import { Check, Eye, Gauge, Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react'
import { formatBytes, formatTime } from '../../api'
import { useShell } from '../../shell/context'
import { Btn, Card, Check as CheckBox, Empty, Field, Modal, ModalActions, OutlineBtn, PageTitle, Segmented, type ActFn, type Overview, type SubEntry } from './shared'

const SUB_STATE: Record<SubEntry['state'], { label: string; cls: string }> = {
  healthy: { label: '正常', cls: 'bg-emerald-500/15 text-emerald-300' },
  degraded: { label: '部分可用', cls: 'bg-amber-500/15 text-amber-300' },
  error: { label: '全部不可用', cls: 'bg-rose-500/15 text-rose-300' },
  empty: { label: '未同步', cls: 'bg-slate-800 text-slate-400' },
  disabled: { label: '已停用', cls: 'bg-slate-800 text-slate-500' },
}

const SUB_TYPES = [
  { id: 'auto', label: '自动识别' },
  { id: 'clash', label: 'Clash YAML' },
  { id: 'share', label: '分享链接（base64）' },
]

const FALLBACKS = [
  { id: 'auto', label: '自动' },
  { id: 'proxy', label: '全部走默认出口' },
  { id: 'off', label: '不改写' },
]

function quota(u?: SubEntry['userinfo']) {
  if (!u || !u.total) return ''
  const used = (u.upload || 0) + (u.download || 0)
  let s = `已用 ${formatBytes(used)} / ${formatBytes(u.total)}`
  if (u.expire) s += ` · ${new Date(u.expire * 1000).toLocaleDateString('zh-CN')} 到期`
  return s
}

interface Editor {
  originalName?: string
  name: string
  url: string
  type: string
  enabled: boolean
  port_mapping: boolean
  import_rules: boolean
}

interface Draft {
  id: string
  name: string
  created_at: string
  expires_at: string
  warning?: string
  diff: {
    before_total: number
    after_total: number
    before_alive: number
    after_alive: number
    added: number
    removed: number
    updated: number
    unchanged: number
    changes: { status: 'added' | 'removed' | 'updated'; name: string; before_alive?: boolean; after_alive?: boolean; before_delay?: number; after_delay?: number }[] | null
  }
}

export function SubscriptionsPage({ ov, act, busy }: { ov: Overview; act: ActFn; busy: string }) {
  const { confirm } = useShell()
  const [editor, setEditor] = useState<Editor | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const enc = encodeURIComponent
  const subs = ov.subscriptions

  const save = async () => {
    if (!editor) return
    const body = { name: editor.name.trim(), url: editor.url.trim(), type: editor.type, enabled: editor.enabled, port_mapping: editor.port_mapping, import_rules: editor.import_rules }
    const ok = editor.originalName
      ? await act('sub-save', 'PUT', `/subscriptions/${enc(editor.originalName)}`, body, '订阅已更新')
      : await act('sub-save', 'POST', '/subscriptions', body, '订阅已添加，点击「同步」拉取节点')
    if (ok) setEditor(null)
  }

  const preview = async (s: SubEntry) => {
    const d = await act<Draft>('sub-p-' + s.name, 'POST', `/subscriptions/${enc(s.name)}/draft`, {})
    if (d && d.id) setDraft(d)
  }

  return (
    <div className="space-y-5">
      <PageTitle title="订阅管理" sub="新增订阅不会自动拉取；「同步」直接更新，「预览更新」先比较差异再确认">
        <OutlineBtn busy={busy === 'refresh-all'} icon={RefreshCw} onClick={() => act('refresh-all', 'POST', '/refresh', {}, '已开始同步全部订阅与规则源')}>
          全部同步
        </OutlineBtn>
        <button
          type="button"
          onClick={() => setEditor({ name: '', url: '', type: 'auto', enabled: true, port_mapping: true, import_rules: false })}
          className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white hover:bg-indigo-500"
        >
          <Plus className="h-3.5 w-3.5" /> 添加订阅
        </button>
      </PageTitle>

      <div className="ui-card divide-y divide-slate-800">
        {subs.map((s) => {
          const st = SUB_STATE[s.state] || SUB_STATE.empty
          const q = quota(s.userinfo)
          return (
            <div key={s.name} className="px-4 py-3">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="truncate text-sm font-medium text-slate-100">{s.name}</span>
                    <span className={`rounded-full px-2 py-0.5 text-[11px] ${st.cls}`}>{st.label}</span>
                    {s.total > 0 && (
                      <span className="font-mono text-[12px] text-slate-400">
                        {s.alive}/{s.total} 可用
                      </span>
                    )}
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">{SUB_TYPES.find((t) => t.id === (s.type || 'auto'))?.label || s.type}</span>
                    {!s.port_mapping && <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-500">不映射端口</span>}
                    {s.import_rules && <span className="rounded bg-violet-500/15 px-1.5 py-0.5 text-[11px] text-violet-300">导入规则与分组</span>}
                  </div>
                  <div className="mt-0.5 truncate font-mono text-[11px] text-slate-500" title={s.url}>
                    {s.url}
                  </div>
                  {q && <div className="mt-0.5 text-[12px] text-slate-400">{q}</div>}
                </div>
                <div className="flex shrink-0 flex-wrap items-center gap-0.5">
                  <Btn icon={RefreshCw} busy={busy === 'sub-r-' + s.name} disabled={!s.enabled} onClick={() => act('sub-r-' + s.name, 'POST', `/subscriptions/${enc(s.name)}/refresh`, {}, `${s.name} 同步完成`)}>
                    同步
                  </Btn>
                  <Btn icon={Eye} busy={busy === 'sub-p-' + s.name} disabled={!s.enabled} onClick={() => preview(s)} title="拉取并测速，但先不替换节点">
                    预览更新
                  </Btn>
                  <Btn icon={Gauge} busy={busy === 'sub-t-' + s.name} disabled={!s.enabled || s.total === 0} onClick={() => act('sub-t-' + s.name, 'POST', `/subscriptions/${enc(s.name)}/test`, {}, `${s.name} 测速完成`)}>
                    测速
                  </Btn>
                  <Btn
                    icon={s.enabled ? X : Check}
                    busy={busy === 'sub-e-' + s.name}
                    onClick={() => act('sub-e-' + s.name, 'PUT', `/subscriptions/${enc(s.name)}`, { enabled: !s.enabled }, s.enabled ? `${s.name} 已停用` : `${s.name} 已启用`)}
                  >
                    {s.enabled ? '停用' : '启用'}
                  </Btn>
                  <Btn
                    icon={Pencil}
                    onClick={() => setEditor({ originalName: s.name, name: s.name, url: s.url, type: s.type || 'auto', enabled: s.enabled, port_mapping: s.port_mapping, import_rules: s.import_rules })}
                  />
                  <Btn
                    icon={Trash2}
                    danger
                    busy={busy === 'sub-d-' + s.name}
                    onClick={() =>
                      confirm({
                        title: '删除订阅',
                        description: `确定删除订阅「${s.name}」？其节点会从节点池移除。`,
                        confirmLabel: '删除',
                        danger: true,
                        onConfirm: () => {
                          act('sub-d-' + s.name, 'DELETE', `/subscriptions/${enc(s.name)}`, undefined, '订阅已删除')
                        },
                      })
                    }
                  />
                </div>
              </div>
              {s.import && s.import.enabled && (
                <div className={`mt-2 rounded-md border px-2.5 py-1.5 text-[12px] ${s.import.error ? 'border-rose-500/30 bg-rose-500/5 text-rose-200' : 'border-slate-800 bg-slate-950/40 text-slate-400'}`}>
                  {s.import.error
                    ? `规则导入失败：${s.import.error}`
                    : `已导入 ${s.import.groups} 个分组、${s.import.rules} 条规则、${s.import.providers} 个规则集${s.import.skipped_rules ? `，跳过 ${s.import.skipped_rules} 条` : ''}`}
                  {s.import.skip_notes?.slice(0, 3).map((n, i) => (
                    <div key={i} className="text-slate-500">
                      · {n}
                    </div>
                  ))}
                </div>
              )}
            </div>
          )
        })}
        {subs.length === 0 && <Empty>暂无订阅，点击右上角「添加订阅」</Empty>}
      </div>

      {subs.some((s) => s.import_rules) && (
        <Card title="订阅策略组兜底" sub="订阅自带的策略组没有可用成员时如何处理">
          <div className="flex items-center justify-between gap-3 px-4 py-3 text-xs">
            <div className="text-[12px] text-slate-500">
              自动：仅无可用成员的组改走默认出口；全部走默认出口：所有订阅组默认走 PROXY；不改写：完全按订阅作者的配置
            </div>
            <Segmented value={ov.group_fallback || 'auto'} options={FALLBACKS} busy={busy === 'fallback'} onChange={(m) => act('fallback', 'POST', '/subscription-group-fallback', { mode: m }, '兜底策略已更新')} />
          </div>
        </Card>
      )}

      {editor && (
        <Modal title={editor.originalName ? `编辑订阅 · ${editor.originalName}` : '添加订阅'} onClose={() => setEditor(null)}>
          <Field label="名称" hint="留空时从订阅地址推断">
            <input className="ui-input" value={editor.name} onChange={(e) => setEditor({ ...editor, name: e.target.value })} placeholder="机场 A" />
          </Field>
          <Field label="订阅地址">
            <input className="ui-input font-mono" value={editor.url} onChange={(e) => setEditor({ ...editor, url: e.target.value })} placeholder="https://..." />
          </Field>
          <Field label="格式">
            <select className="ui-select" value={editor.type} onChange={(e) => setEditor({ ...editor, type: e.target.value })}>
              {SUB_TYPES.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.label}
                </option>
              ))}
            </select>
          </Field>
          <div className="space-y-2 pt-1">
            <CheckBox checked={editor.enabled} onChange={(v) => setEditor({ ...editor, enabled: v })}>
              启用
            </CheckBox>
            <CheckBox checked={editor.port_mapping} onChange={(v) => setEditor({ ...editor, port_mapping: v })}>
              为该订阅的节点分配独立端口（一对一端口映射）
            </CheckBox>
            <CheckBox checked={editor.import_rules} onChange={(v) => setEditor({ ...editor, import_rules: v })}>
              导入订阅自带的规则与策略组（仅 Clash 订阅）
            </CheckBox>
          </div>
          <ModalActions busy={busy === 'sub-save'} disabled={!editor.url.trim()} onCancel={() => setEditor(null)} onOk={save} />
        </Modal>
      )}

      {draft && <DraftModal draft={draft} act={act} busy={busy} onClose={() => setDraft(null)} />}
    </div>
  )
}

function DraftModal({ draft, act, busy, onClose }: { draft: Draft; act: ActFn; busy: string; onClose: () => void }) {
  const d = draft.diff
  const enc = encodeURIComponent
  const changes = d.changes || []
  const label = { added: '新增', removed: '移除', updated: '变化' } as const
  const cls = { added: 'text-emerald-300', removed: 'text-rose-300', updated: 'text-amber-300' } as const
  const apply = async () => {
    if (await act('draft-apply', 'POST', `/subscriptions/${enc(draft.name)}/draft/${enc(draft.id)}/apply`, {}, `${draft.name} 已更新`)) onClose()
  }
  const discard = async () => {
    await act('draft-discard', 'DELETE', `/subscriptions/${enc(draft.name)}/draft/${enc(draft.id)}`, undefined, '已放弃本次更新')
    onClose()
  }
  return (
    <Modal title={`预览更新 · ${draft.name}`} onClose={onClose} wide>
      {draft.warning && <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-2.5 text-amber-200">{draft.warning}</div>}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Num label="节点数" v={`${d.before_total} → ${d.after_total}`} />
        <Num label="可用" v={`${d.before_alive} → ${d.after_alive}`} warn={d.after_alive < d.before_alive} />
        <Num label="新增 / 移除" v={`+${d.added} / -${d.removed}`} />
        <Num label="变化 / 不变" v={`${d.updated} / ${d.unchanged}`} />
      </div>
      <div className="max-h-72 overflow-y-auto rounded-lg border border-slate-800">
        {changes.map((c, i) => (
          <div key={i} className="flex items-center justify-between gap-3 border-b border-slate-800/60 px-3 py-1.5 last:border-0">
            <span className="min-w-0 truncate text-slate-200">
              <span className={`mr-2 ${cls[c.status]}`}>{label[c.status]}</span>
              {c.name}
            </span>
            <span className="shrink-0 font-mono text-[11px] text-slate-500">
              {c.before_alive !== undefined && (c.before_alive ? `${c.before_delay || 0}ms` : '不可用')}
              {c.before_alive !== undefined && c.after_alive !== undefined && ' → '}
              {c.after_alive !== undefined && (c.after_alive ? `${c.after_delay || 0}ms` : '不可用')}
            </span>
          </div>
        ))}
        {changes.length === 0 && <Empty>节点没有变化</Empty>}
      </div>
      <div className="text-[12px] text-slate-500">预览于 {formatTime(draft.created_at)}，{formatTime(draft.expires_at)} 前有效</div>
      <div className="flex justify-end gap-2 pt-1">
        <button type="button" disabled={busy === 'draft-discard'} onClick={discard} className="h-9 rounded-lg px-3 text-slate-400 hover:bg-slate-800">
          放弃
        </button>
        <button type="button" disabled={busy === 'draft-apply'} onClick={apply} className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 font-medium text-white hover:bg-indigo-500 disabled:opacity-50">
          应用更新
        </button>
      </div>
    </Modal>
  )
}

function Num({ label, v, warn }: { label: string; v: string; warn?: boolean }) {
  return (
    <div className="rounded-lg border border-slate-800 bg-slate-950/40 p-2.5">
      <div className="text-[11px] text-slate-500">{label}</div>
      <div className={`mt-0.5 font-mono text-sm ${warn ? 'text-amber-300' : 'text-slate-100'}`}>{v}</div>
    </div>
  )
}
