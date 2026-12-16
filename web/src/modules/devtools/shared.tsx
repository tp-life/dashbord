import { useState } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { Field } from '../../ui/forms'
import type { DevtoolsAuth, DevtoolsKV, DevtoolsRequest } from './api'

export function KVTable({ rows, onChange, keyLabel = '名称' }: { rows: DevtoolsKV[]; onChange: (next: DevtoolsKV[]) => void; keyLabel?: string }) {
  const edit = (idx: number, p: Partial<DevtoolsKV>) => onChange(rows.map((x, i) => (i === idx ? { ...x, ...p } : x)))
  return (
    <div className="space-y-2">
      {rows.map((row, idx) => (
        <div key={idx} className="flex items-center gap-2">
          <input type="checkbox" aria-label="启用这一行" checked={row.enabled} onChange={(e) => edit(idx, { enabled: e.target.checked })} />
          <input aria-label={keyLabel} value={row.key} onChange={(e) => edit(idx, { key: e.target.value })} placeholder={keyLabel} className="ui-input ui-input-sm w-1/3 font-mono" />
          <input aria-label="值" value={row.value} onChange={(e) => edit(idx, { value: e.target.value })} placeholder="值，可用 {{变量}}" className="ui-input ui-input-sm min-w-0 flex-1 font-mono" />
          <button type="button" aria-label="删除行" onClick={() => onChange(rows.filter((_, i) => i !== idx))} className="ui-icon-btn h-7 w-7 hover:text-tone-error">
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        </div>
      ))}
      <button type="button" onClick={() => onChange([...rows, { key: '', value: '', enabled: true }])} className="ui-btn ui-btn-sm ui-btn-ghost text-primary">
        <Plus className="h-3.5 w-3.5" /> 添加行
      </button>
    </div>
  )
}

/** Auth settings of a request or a collection. `stored` = the server holds a secret for it. */
export function AuthEditor({ auth, onChange, stored, inherit }: { auth: DevtoolsAuth; onChange: (a: DevtoolsAuth) => void; stored: boolean; inherit?: boolean }) {
  const secret = (label: string) => (
    <Field label={label}>
      <div className="flex gap-2">
        <input
          type="password"
          autoComplete="new-password"
          value={auth.secret || ''}
          // Emptying the field goes back to the stored secret; removing that is an explicit action.
          onChange={(e) => onChange({ ...auth, secret: e.target.value, has_secret: !!e.target.value || stored })}
          placeholder={auth.has_secret && stored ? '已保存，留空则不变' : '可用 {{变量}}'}
          className="ui-input min-w-0 flex-1 font-mono"
        />
        {stored && auth.has_secret && !auth.secret && (
          <button type="button" onClick={() => onChange({ ...auth, secret: '', has_secret: false })} className="ui-btn shrink-0">
            清除
          </button>
        )}
      </div>
    </Field>
  )
  return (
    <div className="max-w-xl space-y-3">
      <Field label="认证方式">
        <select value={auth.type} onChange={(e) => onChange({ ...auth, type: e.target.value as DevtoolsAuth['type'] })} className="ui-select w-56">
          <option value="none">无认证</option>
          {inherit && <option value="inherit">继承集合认证</option>}
          <option value="bearer">Bearer Token</option>
          <option value="basic">Basic Auth</option>
          <option value="apikey">API Key</option>
        </select>
      </Field>
      {auth.type === 'bearer' && secret('Token')}
      {auth.type === 'basic' && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="用户名">
            <input value={auth.username || ''} onChange={(e) => onChange({ ...auth, username: e.target.value })} className="ui-input" />
          </Field>
          {secret('密码')}
        </div>
      )}
      {auth.type === 'apikey' && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="名称">
            <input value={auth.key_name || ''} onChange={(e) => onChange({ ...auth, key_name: e.target.value })} placeholder="X-API-Key" className="ui-input font-mono" />
          </Field>
          <Field label="位置">
            <select value={auth.key_in || 'header'} onChange={(e) => onChange({ ...auth, key_in: e.target.value as 'header' | 'query' })} className="ui-select">
              <option value="header">请求头</option>
              <option value="query">查询参数</option>
            </select>
          </Field>
          {secret('密钥')}
        </div>
      )}
    </div>
  )
}

export function MethodBadge({ req, compact }: { req: Pick<DevtoolsRequest, 'kind' | 'method'>; compact?: boolean }) {
  const m = req.kind === 'ws' ? 'WS' : req.method === 'DELETE' ? 'DEL' : req.method === 'OPTIONS' ? 'OPT' : req.method
  return <span className={`${compact ? 'mr-1' : 'w-11'} shrink-0 text-left font-mono text-[10px] font-semibold uppercase ${req.kind === 'ws' ? 'text-primary-ink' : 'text-muted'}`}>{m}</span>
}

/** Text with its state kept locally until `key` changes (used by dialogs with one field). */
export function useText(initial = '') {
  const [value, set] = useState(initial)
  return { value, set, bind: { value, onChange: (e: { target: { value: string } }) => set(e.target.value) } }
}

export function download(name: string, data: BlobPart, type = 'application/octet-stream') {
  const url = URL.createObjectURL(new Blob([data], { type }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

export function bytesOf(base64: string): Uint8Array<ArrayBuffer> {
  const bin = atob(base64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

export function prettyJSON(text: string): string | null {
  const t = text.trim()
  if (!t.startsWith('{') && !t.startsWith('[')) return null
  try {
    // Numbers beyond 2^53 would be rounded by a round trip through JSON.parse.
    if (/[^"\w.]-?\d{16,}/.test(t)) return null
    return JSON.stringify(JSON.parse(t), null, 2)
  } catch {
    return null
  }
}
