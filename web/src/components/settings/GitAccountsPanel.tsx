/** 宿主 Git 账号设置只在编辑时请求本机密钥候选。同步留下的旧标识必须可以保留或明确解绑。 */
import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Globe, KeyRound, Loader2, Pencil, Plus, ShieldCheck, Trash2 } from 'lucide-react'
import { Field, Switch, Notice, Pill, Segmented } from '@workbench/ui'
import { useLiveEvent, emitSettingsChanged, useSettingsChanged, useShellChrome } from '@workbench/shell'
import {
  BUILTIN_GITHUB_ACCOUNT_ID,
  ciApi,
  remoteApi,
  type GitAccount,
  type GitAccountInput,
  type GitHubStatus,
  type GitProvider,
} from '@workbench-modules/projects/api'

const PROVIDER_META: Record<GitProvider, { label: string; placeholder: string; tokenHint: string }> = {
  github: {
    label: 'GitHub',
    placeholder: 'https://github.com',
    tokenHint:
      '支持 Classic PAT（私有库需勾选 repo 权限）或 Fine-grained PAT（需在 Repository access 中授权目标仓库，并开启 Contents / Actions / Pull requests / Issues 权限；私有库克隆时通过临时 GIT_ASKPASS 注入，不写入 .git/config）。',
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

/** 接收 open（boolean，设置页是否打开）与 onJumpSSHKeys（可选密钥管理导航），返回全局 Git 账号表单。
 * 账号读取失败显示错误。候选不可用时仍允许保留原绑定编辑其他字段，不自动更换凭据。 */
export function GitAccountsPanel({ open, onJumpSSHKeys }: { open: boolean; onJumpSSHKeys?: () => void }) {
  const { notify, confirm } = useShellChrome()
  const [accounts, setAccounts] = useState<GitAccount[]>([])
  const [ghStatus, setGhStatus] = useState<GitHubStatus | null>(null)
  const [sshKeys, setSshKeys] = useState<{ id: string; name: string }[]>([])
  const [keyRevision, setKeyRevision] = useState(0)
  const [keyError, setKeyError] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [editing, setEditing] = useState<GitAccount | 'new' | null>(null)
  const [form, setForm] = useState<GitAccountInput>(EMPTY_FORM)
  const [saving, setSaving] = useState(false)

  const [editingBuiltin, setEditingBuiltin] = useState(false)
  const [builtinToken, setBuiltinToken] = useState('')
  const [builtinPrefer, setBuiltinPrefer] = useState(false)

  /** 无参数，通知正在编辑的表单重读候选，无返回值或错误。账号刷新与候选刷新不互相覆盖。 */
  const refreshKeys = useCallback(() => setKeyRevision(revision => revision + 1), [])
  useSettingsChanged(['ssh-keys'], refreshKeys)
  useEffect(() => {
    setSshKeys([])
    setKeyError(false)
    if (!open || !editing) return
    // 关闭或切换账号后，旧请求即使稍后才返回也不能重新展示上个账号看到的候选。
    const control = new AbortController()
    void remoteApi.sshKeyChoices(control.signal).then(keys => {
      if (!control.signal.aborted) setSshKeys(keys)
    }).catch(() => {
      if (!control.signal.aborted) setKeyError(true)
    })
    return () => control.abort()
  }, [open, editing, keyRevision])

  /** 无参数，返回账号与平台状态的刷新任务。平台状态独立降级，账号读取错误在面板内报告。 */
  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [accts, st] = await Promise.all([
        remoteApi.accounts(),
        ciApi.status().catch(() => null),
      ])
      setAccounts(accts)
      setGhStatus(st)
      setError('')
    } catch (e: any) {
      setError(e.message)
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!open) return
    setEditing(null)
    setEditingBuiltin(false)
    setBuiltinToken('')
    load()
  }, [open, load])

  useLiveEvent((ev) => {
    if (open && (ev.type === 'preferences.changed' || ev.type === 'reset')) {
      refreshKeys()
      void load()
    }
  })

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
      emitSettingsChanged('git')
    } catch (e: any) {
      setError(e.message)
    } finally {
      setSaving(false)
    }
  }

  const saveBuiltin = async (clear = false) => {
    setSaving(true)
    setError('')
    try {
      await ciApi.saveSettings({
        token: clear ? undefined : builtinToken.trim() || undefined,
        clear_token: clear,
        prefer_token: clear ? false : builtinPrefer,
      })
      notify(clear ? '已清除保存的 GitHub Token' : '已更新默认 GitHub 凭据')
      setEditingBuiltin(false)
      setBuiltinToken('')
      await load()
      emitSettingsChanged('git')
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
        emitSettingsChanged('git')
      },
    })

  const builtin = accounts.find((a) => a.id === BUILTIN_GITHUB_ACCOUNT_ID)
  const customs = accounts.filter((a) => a.id !== BUILTIN_GITHUB_ACCOUNT_ID)

  return (
    <div className="space-y-4">
      {error && <Notice tone="error">{error}</Notice>}

      {editing ? (
        <div className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
          <div className="flex items-center justify-between">
            <div className="text-[13.5px] font-semibold text-ink">{editing === 'new' ? '添加 Git 平台账号' : `编辑账号 · ${editing.name}`}</div>
            <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" onClick={() => setEditing(null)}>
              返回列表
            </button>
          </div>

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
            <Field
              label="关联托管 SSH 密钥（可选）"
              hint={
                <span className="flex items-center justify-between gap-2">
                  <span>SSH 克隆时自动选用</span>
                  {onJumpSSHKeys && (
                    <button type="button" onClick={onJumpSSHKeys} className="text-primary hover:underline">
                      管理密钥库 →
                    </button>
                  )}
                </span>
              }
            >
              <select className="ui-select" value={form.ssh_key_id} onChange={(e) => setForm((f) => ({ ...f, ssh_key_id: e.target.value }))}>
                <option value="">使用本机默认 ~/.ssh</option>
                {form.ssh_key_id && !sshKeys.some(key => key.id === form.ssh_key_id) && (
                  <option disabled value={form.ssh_key_id}>原密钥未核实（保留绑定）</option>
                )}
                {sshKeys.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.name}
                  </option>
                ))}
              </select>
              {keyError && (
                <span role="alert" className="text-tone-warn">
                  无法读取托管密钥。<button type="button" className="text-primary" onClick={refreshKeys}>重试读取</button>
                </span>
              )}
            </Field>
          </div>

          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
            <div>
              <div className="text-[13px] font-medium text-ink">默认经本机代理（proxyd）访问</div>
              <div className="text-[12px] text-muted">拉取仓库列表与执行克隆时默认通过 proxyd 代理</div>
            </div>
            <Switch checked={form.via_proxy} onChange={(v) => setForm((f) => ({ ...f, via_proxy: v }))} label="默认经代理访问" />
          </div>

          <div className="flex justify-end gap-2">
            <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setEditing(null)}>
              取消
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
          </div>
        </div>
      ) : editingBuiltin ? (
        <div className="space-y-4 rounded-xl border border-hairline-soft bg-surface p-4">
          <div className="flex items-center justify-between">
            <div className="text-[13.5px] font-semibold text-ink">配置默认 GitHub 访问凭据</div>
            <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" onClick={() => setEditingBuiltin(false)}>
              返回
            </button>
          </div>
          <Field
            label="GitHub Personal Access Token"
            hint="项目 CI / 协作（PR & Issue）/ Release、GitHub 动态与扩展中心插件安装共用。Fine-grained PAT 需在 Repository access 中包含目标仓库，并按需开启 Starring（Star）、Actions / Contents（CI）、Pull requests / Issues（协作）；GitHub 暂不支持用 Fine-grained PAT 访问通知（Notifications 需 Classic PAT 勾选 notifications 或使用 gh auth login）。"
          >
            <input
              type="password"
              autoFocus
              autoComplete="new-password"
              className="ui-input font-mono"
              value={builtinToken}
              onChange={(e) => setBuiltinToken(e.target.value)}
              placeholder={ghStatus?.has_token ? '已保存 Token，输入新值可替换' : 'ghp_... 或 github_pat_...'}
            />
          </Field>
          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-canvas px-3.5 py-2.5">
            <div>
              <div className="text-[13px] font-medium text-ink">优先使用此 Token（忽略 gh CLI）</div>
              <div className="text-[12px] text-muted">即使本机 gh CLI 已登录，也优先使用保存的 Token</div>
            </div>
            <Switch checked={builtinPrefer} onChange={setBuiltinPrefer} label="优先使用 Token" />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              {ghStatus?.has_token && (
                <button type="button" className="ui-btn ui-btn-ghost text-tone-error" disabled={saving} onClick={() => saveBuiltin(true)}>
                  <Trash2 className="h-3.5 w-3.5" /> 清除已保存 Token
                </button>
              )}
            </div>
            <div className="flex gap-2">
              <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setEditingBuiltin(false)}>
                取消
              </button>
              <button
                type="button"
                className="ui-btn ui-btn-primary"
                disabled={saving || (!builtinToken.trim() && !ghStatus?.has_token)}
                onClick={() => saveBuiltin(false)}
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                验证并保存
              </button>
            </div>
          </div>
        </div>
      ) : loading ? (
        <div className="flex items-center gap-2 py-8 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 加载账号列表…
        </div>
      ) : (
        <div className="space-y-4">
          {builtin && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline-soft bg-surface px-4 py-3.5">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[13.5px] font-medium text-ink">{builtin.name}</span>
                  <Pill tone={builtin.status_error ? 'error' : builtin.has_token ? 'ok' : 'warn'} dot>
                    {builtin.has_token
                      ? builtin.auth_source === 'gh'
                        ? builtin.status_error
                          ? 'gh CLI 异常'
                          : 'gh CLI'
                        : builtin.status_error
                          ? 'PAT 异常'
                          : 'PAT 已配置'
                      : '未登录'}
                  </Pill>
                </div>
                <div className="mt-1 text-[12px] text-muted">
                  {builtin.username ? (
                    <span className="inline-flex items-center gap-1">
                      <CheckCircle2 className="h-3 w-3 text-tone-ok" /> @{builtin.username} · 项目 CI、开发动态与插件安装共用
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
                  setBuiltinPrefer(Boolean(ghStatus?.prefer_token || (ghStatus?.source === 'gh' && ghStatus?.error)))
                }}
              >
                <KeyRound className="h-3.5 w-3.5" /> 配置 Token
              </button>
            </div>
          )}

          <div className="overflow-hidden rounded-xl border border-hairline">
            <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-4 py-2.5">
              <span className="text-[12px] font-medium text-muted">自建 Git 与多账号（{customs.length}）</span>
              <button type="button" className="ui-btn ui-btn-primary ui-btn-sm" onClick={startCreate}>
                <Plus className="h-3.5 w-3.5" /> 添加平台账号
              </button>
            </div>
            {customs.length === 0 ? (
              <div className="px-4 py-8 text-center text-[13px] text-muted">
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
    </div>
  )
}
