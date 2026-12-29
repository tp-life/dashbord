import { useState } from 'react'
import { KeyRound, Pencil, ShieldAlert, Star, Trash2, Unlock } from 'lucide-react'
import { raApi } from './api'
import { useCredentialChoices } from './credentialChoices'
import { Dialog, Notice, Pill, useShell } from './runtime'
import type { ConnectionProfile, DeviceView } from './types'

interface ProfileManagerDialogProps {
  open: boolean
  device: DeviceView | null
  onClose: () => void
  onChanged: () => void
}

/**
 * 单设备连接档案管理弹窗：
 * - 查看、编辑、删除该设备在终端 / 桌面 / 文件用途下的全部连接档案
 * - 切换各用途默认档案（PUT /defaults）
 * - 单独清除已存加密凭据（DELETE /profiles/{id}/credential）
 * - 解除因主机指纹变更而自动封存的凭据（POST /profiles/{id}/unseal）
 * - 配置单档案偏好覆盖（覆盖全局终端/桌面偏好）
 */
export function ProfileManagerDialog({ open, device, onClose, onChanged }: ProfileManagerDialogProps) {
  const { notify, confirm } = useShell()
  const [editing, setEditing] = useState<ConnectionProfile | null>(null)
  const [draftName, setDraftName] = useState('')
  const [draftUser, setDraftUser] = useState('')
  const [draftPort, setDraftPort] = useState(22)
  const [draftOpenMode, setDraftOpenMode] = useState<'embedded' | 'native'>('embedded')
  const [draftUseTmux, setDraftUseTmux] = useState(false)
  const [draftTmuxName, setDraftTmuxName] = useState('')
  const [draftReadOnly, setDraftReadOnly] = useState(false)
  const [draftTermTheme, setDraftTermTheme] = useState('')
  const [draftTermFontSize, setDraftTermFontSize] = useState('')
  const [draftDeskQuality, setDraftDeskQuality] = useState('')
  const [draftDeskScale, setDraftDeskScale] = useState('')
  const [saving, setSaving] = useState(false)
  const choices = useCredentialChoices(open)

  if (!open || !device) return null

  const profiles = device.profiles || []
  const defaults = device.default_profiles || {}

  const beginEdit = (p: ConnectionProfile) => {
    setEditing(p)
    setDraftName(p.name || '')
    setDraftUser(p.username || '')
    setDraftPort(p.port)
    setDraftOpenMode(p.open_mode || 'embedded')
    setDraftUseTmux(Boolean(p.use_tmux))
    setDraftTmuxName(p.tmux_session_name || '')
    setDraftReadOnly(Boolean(p.read_only))
    const pref = (p.preferences || {}) as Record<string, unknown>
    setDraftTermTheme(typeof pref.theme === 'string' ? pref.theme : '')
    setDraftTermFontSize(typeof pref.fontSize === 'number' ? String(pref.fontSize) : '')
    setDraftDeskQuality(typeof pref.quality === 'string' ? pref.quality : '')
    setDraftDeskScale(typeof pref.scaleMode === 'string' ? pref.scaleMode : '')
  }

  const saveEdit = async () => {
    if (!editing) return
    setSaving(true)
    try {
      const nextPrefs: Record<string, unknown> = { ...(editing.preferences || {}) }
      if (editing.purpose === 'terminal') {
        if (draftTermTheme) nextPrefs.theme = draftTermTheme
        else delete nextPrefs.theme
        const fs = Number(draftTermFontSize)
        if (draftTermFontSize && Number.isFinite(fs) && fs >= 10 && fs <= 28) nextPrefs.fontSize = Math.round(fs)
        else delete nextPrefs.fontSize
      } else if (editing.purpose === 'desktop') {
        if (draftDeskQuality) nextPrefs.quality = draftDeskQuality
        else delete nextPrefs.quality
        if (draftDeskScale) nextPrefs.scaleMode = draftDeskScale
        else delete nextPrefs.scaleMode
      }
      await raApi.saveProfile(editing.id, {
        device_id: editing.device_id,
        name: draftName.trim(),
        purpose: editing.purpose,
        protocol: editing.protocol,
        username: draftUser.trim(),
        domain: editing.domain || '',
        port: Number(draftPort) || editing.port,
        auth_type: editing.auth_type,
        host_ref_id: editing.host_ref_id || '',
        ssh_key_ref_id: editing.ssh_key_ref_id || '',
        open_mode: draftOpenMode,
        use_tmux: draftUseTmux,
        tmux_session_name: draftTmuxName.trim(),
        read_only: draftReadOnly,
        save_credential: editing.save_credential,
        preferences: nextPrefs,
        version: editing.version,
      })
      notify('已保存连接档案与单档案偏好覆盖')
      setEditing(null)
      onChanged()
    } catch (e: any) {
      notify(e.message || '保存档案失败', true)
    } finally {
      setSaving(false)
    }
  }

  const handleSetDefault = async (p: ConnectionProfile) => {
    try {
      await raApi.setDefaultProfile(device.id, p.purpose, p.id)
      notify(`已将「${p.name || p.protocol}」设为 ${p.purpose} 默认档案`)
      onChanged()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const handleClearSecret = (p: ConnectionProfile) => {
    confirm({
      title: `清除已存凭据 · ${p.name || p.protocol}`,
      description: '仅删除该档案已加密保存的密码/私钥密文，档案本身与用户名/端口配置会保留；下次连接时需重新输入凭据。',
      confirmLabel: '清除凭据',
      danger: true,
      onConfirm: async () => {
        try {
          await raApi.clearProfileCredential(p.id)
          notify('已清除该档案的保存凭据')
          onChanged()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  const handleUnseal = (p: ConnectionProfile) => {
    confirm({
      title: `解除凭据封存 · ${p.name || p.protocol}`,
      description: '该档案曾因目标主机公钥/证书指纹变更而被自动封存，防止向变更后的主机自动发送旧凭据。请确认已核实设备变更原因后再解封。',
      confirmLabel: '确认已核实并解封',
      onConfirm: async () => {
        try {
          await raApi.unsealProfile(p.id)
          notify('已解除凭据封存')
          onChanged()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  const handleDelete = (p: ConnectionProfile) => {
    confirm({
      title: `删除连接档案 · ${p.name || p.protocol}`,
      description: '将删除该连接档案及其已存凭据，不会影响设备本身或其他档案。',
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        try {
          await raApi.deleteProfile(p.id)
          if (editing?.id === p.id) setEditing(null)
          notify('已删除连接档案')
          onChanged()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  return (
    <Dialog
      open={open}
      wide
      title={`连接档案管理 · ${device.display_name}`}
      description="配置默认档案、单档案显示覆盖、清除已存凭据或解除因指纹变更导致的凭据封存。"
      onClose={() => {
        setEditing(null)
        onClose()
      }}
    >
      <div className="space-y-3 text-xs">
        {profiles.length === 0 ? (
          <div className="rounded-lg border border-hairline-soft bg-surface p-4 text-center text-muted">
            该设备暂未保存连接档案。首次发起连接并勾选「记住连接配置」后会自动生成档案。
          </div>
        ) : (
          <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
            {profiles.map((p) => {
              const isDefault = defaults[p.purpose] === p.id
              return (
                <div key={p.id} className="space-y-2 p-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium text-ink">{p.name || `${p.username || 'default'}@${p.protocol}`}</span>
                      <Pill tone="neutral">{p.purpose}</Pill>
                      <Pill tone="info">{p.protocol.toUpperCase()}:{p.port}</Pill>
                      {isDefault && <Pill tone="ok">默认</Pill>}
                      {p.has_saved_secret && <Pill tone="warn">已存凭据</Pill>}
                      {p.credential_sealed && (
                        <Pill tone="error">
                          <ShieldAlert className="mr-0.5 inline h-3 w-3" /> 已封存
                        </Pill>
                      )}
                      {choices !== null &&
                        ((p.auth_type === 'host_ref' && !choices.hosts.some((host) => host.id === p.host_ref_id)) ||
                          (p.auth_type === 'managed_key' && !choices.sshKeys.some((key) => key.id === p.ssh_key_ref_id))) && (
                          <Pill tone="warn">需要重新选择凭据</Pill>
                        )}
                    </div>
                    <div className="flex flex-wrap items-center gap-1">
                      {!isDefault && (
                        <button type="button" onClick={() => void handleSetDefault(p)} className="ui-btn h-6 px-2 text-[11px]">
                          <Star className="h-3 w-3" /> 设为默认
                        </button>
                      )}
                      <button type="button" onClick={() => beginEdit(p)} className="ui-btn h-6 px-2 text-[11px]">
                        <Pencil className="h-3 w-3" /> 编辑
                      </button>
                      {p.credential_sealed && (
                        <button type="button" onClick={() => handleUnseal(p)} className="ui-btn h-6 px-2 text-[11px] text-amber-600">
                          <Unlock className="h-3 w-3" /> 解除封存
                        </button>
                      )}
                      {p.has_saved_secret && (
                        <button type="button" onClick={() => handleClearSecret(p)} className="ui-btn h-6 px-2 text-[11px]">
                          <KeyRound className="h-3 w-3" /> 清除凭据
                        </button>
                      )}
                      <button type="button" onClick={() => handleDelete(p)} className="ui-icon-btn h-6 w-6 hover:!text-tone-error" title="删除档案">
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-x-3 gap-y-1 font-mono text-[11px] text-muted">
                    <span>用户: {p.username || '(默认)'}</span>
                    <span>认证: {p.auth_type}</span>
                    <span>模式: {p.open_mode}</span>
                    {p.use_tmux && <span>tmux: {p.tmux_session_name || '自动'}</span>}
                    {p.read_only && <span>只读观看</span>}
                  </div>
                  {p.credential_sealed && (
                    <Notice tone="warn">
                      因检测到目标主机公钥或证书指纹变化，已自动封存本档案凭据，阻止自动发送。请核实后点击「解除封存」。
                    </Notice>
                  )}
                </div>
              )
            })}
          </div>
        )}

        {/* 内联编辑区 */}
        {editing && (
          <div className="space-y-3 rounded-lg border border-primary/40 bg-surface p-3">
            <div className="font-medium text-ink">
              编辑档案 · {editing.name || editing.protocol}（{editing.purpose}）
            </div>
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
              <div>
                <label className="mb-1 block text-muted">档案名称</label>
                <input value={draftName} onChange={(e) => setDraftName(e.target.value)} className="ui-input-sm w-full" />
              </div>
              <div>
                <label className="mb-1 block text-muted">远端用户名</label>
                <input value={draftUser} onChange={(e) => setDraftUser(e.target.value)} className="ui-input-sm w-full font-mono" />
              </div>
              <div>
                <label className="mb-1 block text-muted">端口</label>
                <input
                  type="number"
                  min={1}
                  max={65535}
                  value={draftPort}
                  onChange={(e) => setDraftPort(Number(e.target.value) || 22)}
                  className="ui-input-sm w-full font-mono"
                />
              </div>
              {editing.purpose === 'desktop' && (
                <div>
                  <label className="mb-1 block text-muted">打开方式</label>
                  <select
                    value={draftOpenMode}
                    onChange={(e) => setDraftOpenMode(e.target.value as 'embedded' | 'native')}
                    className="ui-input-sm w-full"
                  >
                    <option value="embedded">浏览器内嵌</option>
                    <option value="native">系统原生</option>
                  </select>
                </div>
              )}
              {editing.purpose === 'terminal' && (
                <>
                  <div>
                    <label className="mb-1 block text-muted">终端配色覆盖（留空继承全局）</label>
                    <select value={draftTermTheme} onChange={(e) => setDraftTermTheme(e.target.value)} className="ui-input-sm w-full">
                      <option value="">继承全局偏好</option>
                      <option value="auto">跟随系统</option>
                      <option value="dark">深色 Slate</option>
                      <option value="light">浅色 Paper</option>
                      <option value="nord">Nord</option>
                      <option value="monokai">Monokai</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-muted">字号覆盖 (10-28，留空继承)</label>
                    <input
                      type="number"
                      min={10}
                      max={28}
                      value={draftTermFontSize}
                      onChange={(e) => setDraftTermFontSize(e.target.value)}
                      placeholder="继承全局"
                      className="ui-input-sm w-full font-mono"
                    />
                  </div>
                </>
              )}
              {editing.purpose === 'desktop' && (
                <>
                  <div>
                    <label className="mb-1 block text-muted">画质覆盖（留空继承全局）</label>
                    <select value={draftDeskQuality} onChange={(e) => setDraftDeskQuality(e.target.value)} className="ui-input-sm w-full">
                      <option value="">继承全局偏好</option>
                      <option value="smooth">流畅</option>
                      <option value="balanced">均衡</option>
                      <option value="hd">高清</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-muted">缩放覆盖（留空继承全局）</label>
                    <select value={draftDeskScale} onChange={(e) => setDraftDeskScale(e.target.value)} className="ui-input-sm w-full">
                      <option value="">继承全局偏好</option>
                      <option value="fit">自适应</option>
                      <option value="original">原始像素</option>
                    </select>
                  </div>
                </>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-4">
              {editing.purpose === 'terminal' && (
                <>
                  <label className="inline-flex cursor-pointer items-center gap-1.5">
                    <input type="checkbox" checked={draftUseTmux} onChange={(e) => setDraftUseTmux(e.target.checked)} />
                    <span>默认启用远端 tmux</span>
                  </label>
                  {draftUseTmux && (
                    <input
                      value={draftTmuxName}
                      onChange={(e) => setDraftTmuxName(e.target.value)}
                      placeholder="tmux 会话名（留空自动）"
                      className="ui-input-sm w-44 font-mono"
                    />
                  )}
                </>
              )}
              {editing.purpose === 'desktop' && (
                <label className="inline-flex cursor-pointer items-center gap-1.5">
                  <input type="checkbox" checked={draftReadOnly} onChange={(e) => setDraftReadOnly(e.target.checked)} />
                  <span>默认只读观看</span>
                </label>
              )}
            </div>

            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setEditing(null)} className="ui-btn ui-btn-ghost h-7 text-xs">
                取消编辑
              </button>
              <button type="button" disabled={saving} onClick={() => void saveEdit()} className="ui-btn ui-btn-primary h-7 text-xs">
                保存档案变更
              </button>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
