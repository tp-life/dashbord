import { useCallback, useEffect, useState } from 'react'
import { Edit2, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { api } from '../../../api'
import { Dialog, Field } from '../../../ui/forms'
import { Pill } from '../../../ui/kit'
import type { SSHKey } from '../../../types'

interface Props {
  open: boolean
  onClose: () => void
  onChanged: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function SSHKeysModal({ open, onClose, onChanged, onNotify }: Props) {
  const [keys, setKeys] = useState<SSHKey[]>([])
  const [loading, setLoading] = useState(false)
  const [editing, setEditing] = useState<SSHKey | null>(null)
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  const [privateKey, setPrivateKey] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const res = await api<{ ssh_keys: SSHKey[] }>('/api/deploy/ssh-keys')
      setKeys(res.ssh_keys || [])
    } catch (e: any) {
      onNotify(e.message || '读取 SSH 密钥库失败', true)
    } finally {
      setLoading(false)
    }
  }, [onNotify])

  useEffect(() => {
    if (!open) return
    setCreating(false)
    setEditing(null)
    load()
  }, [open, load])

  const startCreate = () => {
    setEditing(null)
    setCreating(true)
    setName('')
    setPrivateKey('')
    setPassphrase('')
  }

  const startEdit = (k: SSHKey) => {
    setCreating(false)
    setEditing(k)
    setName(k.name)
    setPrivateKey('')
    setPassphrase('')
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      if (editing) {
        await api(`/api/deploy/ssh-keys/${editing.id}`, {
          method: 'PUT',
          body: JSON.stringify({
            name: name.trim(),
            private_key: privateKey.trim(),
            passphrase,
          }),
        })
        onNotify('已更新托管 SSH 密钥')
      } else {
        await api('/api/deploy/ssh-keys', {
          method: 'POST',
          body: JSON.stringify({
            name: name.trim(),
            private_key: privateKey.trim(),
            passphrase,
          }),
        })
        onNotify('已保存到 SSH 密钥库（可多台机器共用，开启凭据同步后跨设备加密同步）')
      }
      setCreating(false)
      setEditing(null)
      await load()
      onChanged()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const remove = async (k: SSHKey) => {
    try {
      await api(`/api/deploy/ssh-keys/${k.id}`, { method: 'DELETE' })
      onNotify(`已删除密钥「${k.name}」`)
      await load()
      onChanged()
    } catch (err: any) {
      onNotify(err.message, true)
    }
  }

  return (
    <Dialog
      open={open}
      wide
      title="SSH 密钥库"
      description="一次录入、多台服务器共用；私钥以本机密钥加密保存，永不回传前端，开启「同步与备份 → 凭据加密同步」后可经 E2EE 安全同步到其他电脑。"
      onClose={onClose}
      footer={
        <div className="flex w-full items-center justify-between">
          {!creating && !editing ? (
            <button type="button" onClick={startCreate} className="ui-btn ui-btn-primary">
              <Plus className="h-3.5 w-3.5" /> 新增共享密钥
            </button>
          ) : (
            <span />
          )}
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            关闭
          </button>
        </div>
      }
    >
      {(creating || editing) && (
        <form onSubmit={save} className="space-y-3 rounded-xl border border-hairline-soft bg-surface p-4 text-xs">
          <div className="font-semibold text-ink">{editing ? `编辑密钥 · ${editing.name}` : '添加共享 SSH 私钥'}</div>
          <Field label="密钥名称">
            <input
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如：生产集群共用 Ed25519"
              className="ui-input"
            />
          </Field>
          <Field
            label={editing ? '替换私钥 PEM（留空保留当前私钥）' : '私钥 PEM 内容'}
            hint="保存时会自动解析并计算 SHA256 公钥指纹；私钥仅用于本机 SSH 认证与可选 E2EE 同步。"
          >
            <textarea
              rows={5}
              required={!editing}
              value={privateKey}
              onChange={(e) => setPrivateKey(e.target.value)}
              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
              className="ui-textarea font-mono text-[12px]"
            />
          </Field>
          <Field label="私钥口令 Passphrase（无加密可留空）">
            <input
              type="password"
              value={passphrase}
              onChange={(e) => setPassphrase(e.target.value)}
              placeholder={editing?.has_passphrase ? '已保存口令，留空保持不变' : ''}
              className="ui-input"
            />
          </Field>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => {
                setCreating(false)
                setEditing(null)
              }}
              className="ui-btn ui-btn-ghost"
            >
              取消
            </button>
            <button type="submit" disabled={saving} className="ui-btn ui-btn-primary">
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存密钥
            </button>
          </div>
        </form>
      )}

      {loading ? (
        <div className="flex items-center justify-center gap-2 py-8 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 加载中…
        </div>
      ) : keys.length === 0 ? (
        <div className="rounded-xl border border-hairline-soft bg-surface py-10 text-center text-[13px] text-muted">
          <KeyRound className="mx-auto mb-2 h-6 w-6 opacity-50" />
          还没有托管 SSH 密钥，点击左下角「新增共享密钥」添加。
        </div>
      ) : (
        <div className="divide-y divide-hairline-soft rounded-xl border border-hairline-soft bg-surface">
          {keys.map((k) => (
            <div key={k.id} className="flex items-center justify-between gap-3 px-4 py-3">
              <div className="min-w-0">
                <div className="flex items-center gap-2 font-medium text-ink">
                  <KeyRound className="h-3.5 w-3.5 shrink-0 text-primary" />
                  <span className="truncate">{k.name}</span>
                  {!k.has_private_key && <Pill tone="warn">未同步私钥</Pill>}
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted" title={k.fingerprint}>
                  {k.fingerprint || '无指纹'}
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-1">
                <button type="button" onClick={() => startEdit(k)} className="ui-icon-btn h-7 w-7" title="编辑">
                  <Edit2 className="h-3.5 w-3.5" />
                </button>
                <button type="button" onClick={() => remove(k)} className="ui-icon-btn h-7 w-7 text-tone-error" title="删除">
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </Dialog>
  )
}
