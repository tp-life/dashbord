import { useState } from 'react'
import { ArrowLeftRight, Copy, Loader2, Plus, Trash2 } from 'lucide-react'
import { useShell } from '../runtime'
import { Card, EmptyState, Pill } from '../runtime'
import type { RemoteCtx } from './RemoteAccessPage'
import { maskSecret, parseListen, setEnvSuffix } from './types'
import { Dialog, Field, Switch } from '@workbench/ui'
import { useCopy } from './ui'

export function ForwardsPanel({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy, sshTerm } = ctx
  const { confirm } = useShell()
  const copy = useCopy()
  const [adding, setAdding] = useState(false)
  const forwards = st.forwards || []

  const remove = (name: string) =>
    confirm({
      title: `删除端口转发「${name}」？`,
      description: '本机监听端口会立即关闭，正在使用它的连接会断开。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => void act('fdel-' + name, 'DELETE', `/remote/forwards/${encodeURIComponent(name)}`, undefined, '转发已删除'),
    })

  return (
    <>
      <Card
        flush
        title="本地端口转发"
        description="访问本机监听地址，相当于经隧道访问远程设备的对应端口。"
        actions={
          <button type="button" onClick={() => setAdding(true)} className="ui-btn ui-btn-primary">
            <Plus className="h-4 w-4" /> 添加转发
          </button>
        }
      >
        {forwards.length === 0 ? (
          <div className="p-5">
            <EmptyState icon={ArrowLeftRight} title="还没有端口转发" description="例如把 127.0.0.1:2222 转发到远程设备的 22 端口，就能用任何 SSH 客户端登录它。" />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="ui-table min-w-[860px]">
              <thead>
                <tr>
                  <th>名称</th>
                  <th>本机监听</th>
                  <th>远端</th>
                  <th>状态</th>
                  <th className="w-24 text-right">活动连接</th>
                  <th className="w-16">启用</th>
                  <th className="w-px" />
                </tr>
              </thead>
              <tbody>
                {forwards.map((f) => {
                  const { host, port } = parseListen(f.listen)
                  const ssh = `ssh ${host} -p ${port}${setEnvSuffix(sshTerm)}`
                  return (
                    <tr key={f.name}>
                      <td className="font-medium text-ink">{f.name}</td>
                      <td>
                        <code className="font-mono text-[12.5px] text-ink">{f.listen}</code>
                        {f.remote_port === 22 && f.enabled && (
                          <button type="button" onClick={() => copy(ssh, 'SSH 命令已复制')} className="mt-1 flex items-center gap-1 font-mono text-[11px] text-primary hover:underline">
                            {ssh} <Copy className="h-3 w-3" />
                          </button>
                        )}
                      </td>
                      <td>
                        <span className="font-mono text-[12.5px] text-body" title={f.remote.length > 24 ? '完整 token 已省略' : undefined}>
                          {maskSecret(f.remote)}:{f.remote_port}
                        </span>
                        {f.remote_port === 22 && <span className="ml-1.5 rounded border border-hairline px-1 text-[11px] text-muted">SSH</span>}
                      </td>
                      <td>
                        {!f.enabled ? (
                          <Pill>已停用</Pill>
                        ) : f.last_error ? (
                          <span title={f.last_error}>
                            <Pill tone="error" dot>
                              出错
                            </Pill>
                            <div className="mt-1 max-w-[220px] truncate text-[11px] text-tone-error">{f.last_error}</div>
                          </span>
                        ) : f.running ? (
                          <Pill tone="ok" dot>
                            {f.derp_region ? `运行中 · 中继 ${f.derp_region}` : '运行中'}
                          </Pill>
                        ) : (
                          <Pill tone="warn" dot>
                            等待连接
                          </Pill>
                        )}
                      </td>
                      <td className="text-right font-mono tabular-nums text-ink">{f.active ?? 0}</td>
                      <td>
                        <Switch
                          label={`${f.enabled ? '停用' : '启用'}转发 ${f.name}`}
                          checked={f.enabled}
                          busy={busy === 'ftog-' + f.name}
                          onChange={(v) => act('ftog-' + f.name, 'PUT', `/remote/forwards/${encodeURIComponent(f.name)}`, { enabled: v }, v ? '转发已启用' : '转发已停用')}
                        />
                      </td>
                      <td>
                        <button type="button" aria-label={`删除转发 ${f.name}`} onClick={() => remove(f.name)} className="ui-icon-btn hover:!text-tone-error">
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      {adding && <AddForwardDialog ctx={ctx} onClose={() => setAdding(false)} />}
    </>
  )
}

function AddForwardDialog({ ctx, onClose }: { ctx: RemoteCtx; onClose: () => void }) {
  const { remotes, act, busy } = ctx
  const [f, setF] = useState({ name: '', listen: '', source: remotes[0]?.name || '__token', token: '', port: '22' })
  const remote = f.source === '__token' ? f.token.trim() : f.source
  const port = Number(f.port)
  const ok = f.name.trim() && remote && Number.isInteger(port) && port > 0 && port < 65536
  const save = async () => {
    const r = await act('fadd', 'POST', '/remote/forwards', { name: f.name.trim(), listen: f.listen.trim(), remote, remote_port: port }, `转发 ${f.name.trim()} 已创建`)
    if (r) onClose()
  }
  return (
    <Dialog
      title="添加端口转发"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            取消
          </button>
          <button type="button" disabled={!ok || busy === 'fadd'} onClick={save} className="ui-btn ui-btn-primary">
            {busy === 'fadd' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 创建
          </button>
        </>
      }
    >
      <Field label="名称">
        <input autoFocus className="ui-input" value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} placeholder="例如：nas-ssh" />
      </Field>
      <div className="grid grid-cols-[1fr_120px] gap-3">
        <Field label="远端">
          <select className="ui-select" value={f.source} onChange={(e) => setF({ ...f, source: e.target.value })}>
            {remotes.map((r) => (
              <option key={r.name} value={r.name}>
                {r.name}
              </option>
            ))}
            <option value="__token">直接填写 token…</option>
          </select>
        </Field>
        <Field label="远端端口">
          <input className="ui-input font-mono" inputMode="numeric" value={f.port} onChange={(e) => setF({ ...f, port: e.target.value })} />
        </Field>
      </div>
      {f.source === '__token' && (
        <Field label="远端 token">
          <textarea className="ui-textarea font-mono text-[12px]" rows={2} value={f.token} onChange={(e) => setF({ ...f, token: e.target.value })} placeholder="tc…" />
        </Field>
      )}
      <Field label="本机监听地址" hint="留空时自动分配一个回环端口（10022–10121）。">
        <input className="ui-input font-mono" value={f.listen} onChange={(e) => setF({ ...f, listen: e.target.value })} placeholder="127.0.0.1:2222" />
      </Field>
    </Dialog>
  )
}
