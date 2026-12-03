import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Globe, KeyRound, Loader2, Pencil, Plus, ShieldCheck, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field, Switch } from '../../ui/forms'
import { Notice, Pill, Segmented } from '../../ui/kit'
import {
  BUILTIN_GITHUB_ACCOUNT_ID,
  ciApi,
  remoteApi,
  type GitAccount,
  type GitAccountInput,
  type GitProvider,
  type ManagedSSHKey,
} from './api'

const PROVIDER_META: Record<GitProvider, { label: string; placeholder: string; tokenHint: string }> = {
  github: {
    label: 'GitHub',
    placeholder: 'https://github.com',
    tokenHint: '支持 Fine-grained 或 Classic PAT（需要 repo 权限；私有库克隆时通过临时 GIT_ASKPASS 注入，不写入 .git/config）。',
  },
  gitlab: {
    label: 'GitLab',
    placeholder: 'https://gitlab.example.com',
    tokenHint: '填写 GitLab Personal Access Token（需要 read_api 与 read_repository 权限）。',
  },
  gitea: {
    label: 'Gitea / Forgejo',
    placeholder: 'https://git.example.com',
    tokenHint: '填写 Gitea / Forgejo 应用令牌（需要 repository:read 权限）。',
  },
}

const EMPTY_FORM: GitAccountInput = {
  name: '',
  provider: 'gitlab',
  base_url: '',
  token: '',
  default_protocol: 'https',
  ssh_key_id: '',
  via_proxy: false,
}

/** Manage GitHub (builtin + extra) and self-hosted GitLab / Gitea / Forgejo accounts. */
export function GitAccountsModal({
  onClose,
  onChanged,
}: {
  onClose: () => void
  onChanged: () => void
}) {
  const { notify, confirm } = useShell()
  const [accounts, setAccounts] = useState<GitAccount[]>([])
  const [sshKeys, setSshKeys] = useState<ManagedSSHKey[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  // Add / edit custom account form
  const [editing, setEditing] = useState<GitAccount | 'new' | null>(null)
  const [form, setForm] = useState<GitAccountInput>(EMPTY_FORM)
  const [saving, setSaving] = useState(false)

  // Quick builtin GitHub PAT editor
  const [editingBuiltin, setEditingBuiltin] = useState(false)
  const [builtinToken, setBuiltinToken] = useState('')
  const [builtinPrefer, setBuiltinPrefer] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [accts, keys] = await Promise.all([remoteApi.accounts(), remoteApi.sshKeys().catch(() => [])])
      setAccounts(accts)
      setSshKeys(keys)
      setError('')
    } catch (e: any) {
      setError(e.message)
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    load()
  }, [load])

  const startCreate = () => {
    setEditing('new')
    setEditingBuiltin(false)
    setForm({ ...EMPTY_FORM })
    setError('')
  }

  const startEdit = (a: GitAccount) => {
    setEditing(a)
    setEditingBuiltin(false)
    setForm({
      name: a.name,
      provider: a.provider,
      base_url: a.base_url,
      token: '',
      default_protocol: a.default_protocol || 'https',
      ssh_key_id: a.ssh_key_id || '',
      via_proxy: a.via_proxy,
    })
    setError('')
  }

  const saveCustom = async () => {
    setSaving(true)
    setError('')
    try {
      if (editing === 'new') {
        const created = await remoteApi.createAccount(form)
        notify(`已添加账号「${created.name}」（@${created.username}）`)
      } else if (editing) {
        const updated = await remoteApi.updateAccount(editing.id, form)
        notify(`已更新账号「${updated.name}」（@${updated.username}）`)
      }
      setEditing(null)
      await load()
      onChanged()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSaving(false)
    }
  }

  const saveBuiltin = async () => {
    setSaving(true)
    setError('')
    try {
      await ciApi.saveSettings({ token: builtinToken, prefer_token: builtinPrefer })
      notify('已更新默认 GitHub 凭据')
      setEditingBuiltin(false)
      setBuiltinToken('')
      await load()
      onChanged()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSaving(false)
    }
  }

  const remove = (a: GitAccount) =>
    confirm({
      title: `删除平台账号「${a.name}」？`,
      description: '已导入的项目不会被删除，仅解除与该账号的凭据关联。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => {
        await remoteApi.deleteAccount(a.id)
        notify(`已删除账号「${a.name}」`)
        await load()
        onChanged()
      },
    })

  const builtin = accounts.find((a) => a.id === BUILTIN_GITHUB_ACCOUNT_ID)
  const customs = accounts.filter((a) => a.id !== BUILTIN_GITHUB_ACCOUNT_ID)

  return (
    <Dialog
      title="管理 Git 平台账号"
      description="配置 GitHub 及自建 GitLab / Gitea / Forgejo 账号用于浏览仓库列表与私有库鉴权。所有 Token 均 AES-256-GCM 加密保存。"
      onClose={onClose}
      wide
      footer={
        editing ? (
          <>
            <button type="button" className="ui-btn" onClick={() => setEditing(null)}>
              返回列表
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={saving || !form.name.trim() || (editing === 'new' && !form.token?.trim())}
              onClick={saveCustom}
            >
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              校验并保存
            </button>
          </>
        ) : editingBuiltin ? (
          <>
            <button type="button" className="ui-btn" onClick={() => setEditingBuiltin(false)}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={saving || !builtinToken.trim()} onClick={saveBuiltin}>
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              验证并保存
            </button>
          </>
        ) : (
          <>
            <button type="button" className="ui-btn" onClick={onClose}>
              关闭
            </button>
            <button type="button" className="ui-btn ui-btn-primary" onClick={startCreate}>
              <Plus className="h-3.5 w-3.5" /> 添加平台账号
            </button>
          </>
        )
      }
    >
      {error && <Notice tone="error">{error}</Notice>}

      {editing ? (
        <div className="space-y-4">
          <Field label="平台类型">
            <Segmented
              value={form.provider}
              onChange={(p) =>
                setForm((f) => ({
                  ...f,
                  provider: p,
                  base_url: p === 'github' ? f.base_url || 'https://github.com' : f.base_url === 'https://github.com' ? '' : f.base_url,
                }))
              }
              options={[
                { value: 'github' as GitProvider, label: 'GitHub' },
                { value: 'gitlab' as GitProvider, label: 'GitLab' },
                { value: 'gitea' as GitProvider, label: 'Gitea / Forgejo' },
              ]}
            />
          </Field>

          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="显示名称">
              <input
                autoFocus
                className="ui-input"
                value={form.name}
                onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
                placeholder={form.provider === 'gitlab' ? '如：公司 GitLab' : form.provider === 'gitea' ? '如：家庭 Gitea' : '如：工作 GitHub'}
              />
            </Field>
            <Field label="服务器地址">
              <input
                className="ui-input font-mono"
                value={form.base_url}
                onChange={(e) => setForm((f) => ({ ...f, base_url: e.target.value }))}
                placeholder={PROVIDER_META[form.provider].placeholder}
              />
            </Field>
          </div>

          <Field
            label={editing === 'new' ? 'Personal Access Token' : 'Personal Access Token（留空保持不变）'}
            hint={PROVIDER_META[form.provider].tokenHint}
          >
            <input
              type="password"
              autoComplete="new-password"
              className="ui-input font-mono"
              value={form.token || ''}
              onChange={(e) => setForm((f) => ({ ...f, token: e.target.value }))}
              placeholder={editing === 'new' ? '粘贴 PAT 令牌' : '已加密保存，留空则不修改'}
            />
          </Field>

          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="默认克隆协议">
              <Segmented
                value={form.default_protocol}
                onChange={(v) => setForm((f) => ({ ...f, default_protocol: v }))}
                options={[
                  { value: 'https' as const, label: 'HTTPS' },
                  { value: 'ssh' as const, label: 'SSH' },
                ]}
              />
            </Field>
            <Field label="关联托管 SSH 密钥（可选）" hint="使用 SSH 克隆该账号仓库时自动选用">
              <select
                className="ui-select"
                value={form.ssh_key_id}
                onChange={(e) => setForm((f) => ({ ...f, ssh_key_id: e.target.value }))}
              >
                <option value="">使用本机默认 ~/.ssh</option>
                {sshKeys.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.name}
                  </option>
                ))}
              </select>
            </Field>
          </div>

          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5">
            <div>
              <div className="text-[13px] font-medium text-ink">默认经本机代理（proxyd）访问</div>
              <div className="text-[12px] text-muted">拉取仓库列表与执行克隆时默认通过 proxyd 代理</div>
            </div>
            <Switch checked={form.via_proxy} onChange={(v) => setForm((f) => ({ ...f, via_proxy: v }))} label="默认经代理访问" />
          </div>
        </div>
      ) : editingBuiltin ? (
        <div className="space-y-4">
          <Field
            label="GitHub Personal Access Token"
            hint="与 GitHub Actions CI 共用。如本机已登录 gh CLI，可直接使用 gh 凭据无需额外配置。"
          >
            <input
              type="password"
              autoFocus
              autoComplete="new-password"
              className="ui-input font-mono"
              value={builtinToken}
              onChange={(e) => setBuiltinToken(e.target.value)}
              placeholder="ghp_... 或 github_pat_..."
            />
          </Field>
          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-3.5 py-2.5">
            <div>
              <div className="text-[13px] font-medium text-ink">优先使用此 Token（忽略 gh CLI）</div>
              <div className="text-[12px] text-muted">即使本机 gh CLI 已登录，也优先使用保存的 Token</div>
            </div>
            <Switch checked={builtinPrefer} onChange={setBuiltinPrefer} label="优先使用 Token" />
          </div>
        </div>
      ) : loading ? (
        <div className="flex items-center gap-2 py-6 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 加载账号列表…
        </div>
      ) : (
        <div className="space-y-3">
          {builtin && (
            <div className="flex items-center justify-between gap-3 rounded-lg border border-hairline bg-surface/60 px-4 py-3">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="text-[13.5px] font-medium text-ink">{builtin.name}</span>
                  <Pill tone={builtin.has_token ? 'ok' : 'warn'} dot>
                    {builtin.has_token ? (builtin.auth_source === 'gh' ? 'gh CLI' : 'PAT 已配置') : '未登录'}
                  </Pill>
                </div>
                <div className="mt-0.5 text-[12px] text-muted">
                  {builtin.username ? (
                    <span className="inline-flex items-center gap-1">
                      <CheckCircle2 className="h-3 w-3 text-tone-ok" /> @{builtin.username} · https://github.com
                    </span>
                  ) : (
                    builtin.status_error || '未检测到 gh 登录态或 PAT，点击右侧配置 Token'
                  )}
                </div>
              </div>
              <button
                type="button"
                className="ui-btn shrink-0"
                onClick={() => {
                  setEditingBuiltin(true)
                  setError('')
                  ciApi
                    .status()
                    .then((st) => setBuiltinPrefer(!!st.prefer_token))
                    .catch(() => {})
                }}
              >
                <KeyRound className="h-3.5 w-3.5" /> 配置 Token
              </button>
            </div>
          )}

          <div className="overflow-hidden rounded-lg border border-hairline">
            <div className="border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] font-medium text-muted">
              自建 Git 与多账号（{customs.length}）
            </div>
            {customs.length === 0 ? (
              <div className="px-4 py-6 text-center text-[13px] text-muted">
                还没有添加额外账号。可添加自建 GitLab、Gitea / Forgejo 或企业版 / 多账号 GitHub。
              </div>
            ) : (
              customs.map((a) => (
                <div key={a.id} className="flex items-center gap-3 border-b border-hairline-soft px-4 py-3 last:border-b-0">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[13.5px] font-medium text-ink">{a.name}</span>
                      <Pill tone="info">{PROVIDER_META[a.provider]?.label || a.provider}</Pill>
                      <Pill>{a.default_protocol.toUpperCase()}</Pill>
                      {a.via_proxy && <Pill tone="warn">经代理</Pill>}
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11.5px] text-muted">
                      <span className="inline-flex items-center gap-1">
                        <Globe className="h-3 w-3" /> {a.base_url}
                      </span>
                      {a.username && (
                        <span className="inline-flex items-center gap-1">
                          <ShieldCheck className="h-3 w-3 text-tone-ok" /> @{a.username}
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <button type="button" className="ui-icon-btn" title="编辑" onClick={() => startEdit(a)}>
                      <Pencil className="h-3.5 w-3.5" />
                    </button>
                    <button type="button" className="ui-icon-btn text-tone-error hover:text-tone-error" title="删除" onClick={() => remove(a)}>
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </Dialog>
  )
}
