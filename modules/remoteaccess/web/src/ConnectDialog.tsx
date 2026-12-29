import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, CheckCircle2, KeyRound, Loader2, RefreshCw, ShieldAlert, ShieldCheck } from 'lucide-react'
import { raApi } from './api'
import { useCredentialChoices } from './credentialChoices'
import { Dialog, Notice, Pill, Segmented } from './runtime'
import type { DeviceView, PreparedConnection, ProbeResult, RemoteSession } from './types'

interface ConnectDialogProps {
  open: boolean
  device: DeviceView | null
  purpose: 'terminal' | 'desktop' | 'files'
  initialCwd?: string
  initialPrep?: PreparedConnection | null
  onClose: () => void
  onConnected: (session: RemoteSession, vncOneTimePassword?: string) => void
}

/**
 * 首次连接与身份补全对话框：
 * - 预填节点与推荐协议/端口（macOS 默认普通 SSH、Linux 推荐 Tailscale SSH；Windows 桌面默认 RDP；macOS 桌面默认 VNC）
 * - 展示「经哪台机器 → 目标 → 登录身份」来源路径与按需探测结果
 * - 记住配置默认勾选，保存凭据默认关闭
 * - 主机指纹变化（409 IDENTITY_CHANGED）时显式阻断并提供重新核验确认
 */
export function ConnectDialog({ open, device, purpose, initialCwd, initialPrep, onClose, onConnected }: ConnectDialogProps) {
  const [profileId, setProfileId] = useState('')
  const [protocol, setProtocol] = useState<string>('')
  const [openMode, setOpenMode] = useState<'embedded' | 'native'>('embedded')
  const [username, setUsername] = useState('')
  const [domain, setDomain] = useState('')
  const [port, setPort] = useState<number>(22)
  const [authType, setAuthType] = useState('tailscale_ssh')
  const [password, setPassword] = useState('')
  const [keyPath, setKeyPath] = useState('')
  const [keyContent, setKeyContent] = useState('')
  const [keyPassphrase, setKeyPassphrase] = useState('')
  const [hostRefId, setHostRefId] = useState('')
  const [sshKeyRefId, setSshKeyRefId] = useState('')
  const [useTmux, setUseTmux] = useState(false)
  const [tmuxName, setTmuxName] = useState('')
  const [readOnly, setReadOnly] = useState(false)
  const [rememberProfile, setRememberProfile] = useState(true)
  const [saveCredential, setSaveCredential] = useState(false)
  const [acceptNewHostKey, setAcceptNewHostKey] = useState(false)

  const [prep, setPrep] = useState<PreparedConnection | null>(null)
  const [probe, setProbe] = useState<ProbeResult | null>(null)
  const [probing, setProbing] = useState(false)
  const [preparing, setPreparing] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [errMsg, setErrMsg] = useState('')
  const [identityChanged, setIdentityChanged] = useState(false)
  const { sshKeys, hosts } = useCredentialChoices(open) ?? { sshKeys: [], hosts: [] }
  const prepareVersion = useRef(0)
  const [fingerprint, setFingerprint] = useState('')
  const [tlsPin, setTlsPin] = useState('')
  const prepConsumedRef = useRef(false)
  const connecting = useRef<AbortController | null>(null)
  useEffect(() => {
    // 等待普通 SSH 认证可能需要数秒。取消、切换目标和卸载时中止原请求，禁止迟到响应打开错误标签。
    return () => {
      connecting.current?.abort()
      connecting.current = null
    }
  }, [open, device?.id, purpose])

  const applyPrepared = useCallback((dev: DeviceView, res: PreparedConnection) => {
    prepConsumedRef.current = false
    setPrep(res)
    setProfileId(res.profile_id || '')
    setProtocol(res.protocol)
    setOpenMode(res.open_mode)
    setUsername(res.username || '')
    setDomain(res.domain || '')
    setPort(res.port)
    setAuthType(res.auth_type)
    setHostRefId(res.host_ref_id || dev.candidate_host_id || '')
    setSshKeyRefId(res.ssh_key_ref_id || '')
    setKeyPath(res.local_key_path || '')
    setUseTmux(res.use_tmux)
    setTmuxName(res.tmux_session_name || '')
    setReadOnly(res.read_only)
  }, [])

  const runPrepare = useCallback(
    async (dev: DeviceView, overrides?: Record<string, unknown>) => {
      const version = ++prepareVersion.current
      setPreparing(true)
      setAcceptNewHostKey(false)
      setFingerprint('')
      setTlsPin('')
      setErrMsg('')
      setIdentityChanged(false)
      try {
        const res = await raApi.prepareConnection({
          device_id: dev.id,
          purpose,
          ...overrides,
        })
        if (version !== prepareVersion.current) return null
        applyPrepared(dev, res)
        return res
      } catch (e: any) {
        if (version !== prepareVersion.current) return null
        setErrMsg(e.message || '准备连接失败')
        setPrep(null)
        return null
      } finally {
        if (version === prepareVersion.current) setPreparing(false)
      }
    },
    [purpose, applyPrepared],
  )

  const runProbe = useCallback(
    async (devId: string, proto: string, targetPort: number, force = false) => {
      setProbing(true)
      try {
        const res = await raApi.probeDevice(devId, { protocol: proto, port: targetPort, force })
        setProbe(res)
      } catch (e: any) {
        setProbe({
          device_id: devId,
          protocol: proto,
          target_addr: '',
          port: targetPort,
          node_online: false,
          reachable: false,
          latency_ms: 0,
          status: 'denied',
          hint: e.message,
          probed_at: new Date().toISOString(),
          cached: false,
        })
      } finally {
        setProbing(false)
      }
    },
    [],
  )

  useEffect(() => {
    ++prepareVersion.current
    if (!open || !device) {
      setPassword('')
      setKeyContent('')
      setKeyPassphrase('')
      setPrep(null)
      return
    }
    setPreparing(false)
    setSubmitting(false)
    setErrMsg('')
    setIdentityChanged(false)
    setFingerprint('')
    setTlsPin('')
    setPassword('')
    setKeyContent('')
    setKeyPassphrase('')
    setRememberProfile(true)
    setSaveCredential(false)
    setAcceptNewHostKey(false)
    setProbe(null)
    if (initialPrep && initialPrep.device_id === device.id && initialPrep.purpose === purpose) {
      applyPrepared(device, initialPrep)
      void runProbe(device.id, initialPrep.protocol, initialPrep.port, false)
    } else {
      void runPrepare(device).then((res) => {
        if (res) void runProbe(device.id, res.protocol, res.port, false)
      })
    }
  }, [open, device, purpose, initialPrep, applyPrepared, runPrepare, runProbe])

  if (!open || !device) return null

  const handleProtocolChange = (nextProto: string) => {
    const nextPort = nextProto === 'rdp' ? 3389 : nextProto === 'vnc' ? 5900 : 22
    const nextAuth =
      nextProto === 'tailscale_ssh'
        ? 'tailscale_ssh'
        : nextProto === 'rdp' || nextProto === 'vnc'
          ? 'password'
          : authType === 'tailscale_ssh'
            ? 'password'
            : authType
    // 切换协议会更换身份验证方式，清除仅供前一次登录使用的表单内容。
    if (nextProto !== protocol) {
      setPassword('')
      setKeyContent('')
      setKeyPassphrase('')
      setSaveCredential(false)
    }
    setProtocol(nextProto)
    setPort(nextPort)
    setAuthType(nextAuth)
    void runPrepare(device, { protocol: nextProto, port: nextPort, auth_type: nextAuth, open_mode: openMode }).then((res) => {
      if (res) void runProbe(device.id, nextProto, nextPort, false)
    })
  }

  const handleConnect = async () => {
    if (!prep || !device) return
    const ctl = new AbortController()
    connecting.current = ctl
    setSubmitting(true)
    setErrMsg('')
    setIdentityChanged(false)
    try {
      // 上一次 prepare_id 已被后端消费（例如遇到主机指纹变化 IDENTITY_CHANGED 或口令错误后重试），
      // 重试前自动重新申请新的短期 prepare_id，同时保留用户当前输入与 acceptNewHostKey 确认项。
      let prepareId = prep.prepare_id
      if (prepConsumedRef.current) {
        const fresh = await raApi.prepareConnection({
          device_id: device.id,
          purpose,
          protocol,
          open_mode: openMode,
          profile_id: prep.profile_id || undefined,
          username: username.trim() || undefined,
          domain: domain.trim() || undefined,
          port,
          auth_type: authType,
          host_ref_id: hostRefId || undefined,
          ssh_key_ref_id: sshKeyRefId || undefined,
          local_key_path: keyPath.trim() || undefined,
          use_tmux: useTmux,
          tmux_session_name: tmuxName.trim() || undefined,
          read_only: readOnly,
        })
        if (ctl.signal.aborted) return
        setPrep(fresh)
        prepareId = fresh.prepare_id
      }
      prepConsumedRef.current = true
      const requestId = `req-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
      const sess = await raApi.createSession({
        prepare_id: prepareId,
        request_id: requestId,
        username: username.trim(),
        domain: domain.trim(),
        port,
        auth_type: authType,
        // noVNC 自己处理认证，创建会话无需发送浏览器内的 VNC 口令。
        password: protocol === 'vnc' || authType !== 'password' ? undefined : password,
        key_path: keyPath.trim(),
        key_content: authType === 'key_content' ? keyContent : undefined,
        key_passphrase: authType === 'key_content' || authType === 'key_file' ? keyPassphrase : undefined,
        host_ref_id: hostRefId,
        ssh_key_ref_id: sshKeyRefId,
        open_mode: openMode,
        use_tmux: useTmux,
        tmux_session_name: tmuxName.trim(),
        read_only: readOnly,
        initial_cwd: initialCwd || '',
        accept_new_host_key: acceptNewHostKey && !!fingerprint,
        confirmed_fingerprint: acceptNewHostKey ? fingerprint : '',
        tls_pin: protocol === 'rdp' ? tlsPin.trim() : '',
        remember_profile: rememberProfile,
        save_credential: saveCredential,
      }, ctl.signal)
      if (ctl.signal.aborted) return
      onConnected(sess, protocol === 'vnc' ? password : undefined)
      onClose()
    } catch (e: any) {
      if (ctl.signal.aborted) return
      const msg = e.message || '连接失败'
      setErrMsg(msg)
      if (msg.includes('指纹') || msg.includes('IDENTITY_CHANGED') || msg.includes('封存')) {
        setFingerprint(msg.match(/实际 (SHA256:[A-Za-z0-9+/=]+)/)?.[1] || '')
        setAcceptNewHostKey(false)
        setIdentityChanged(true)
      }
    } finally {
      if (connecting.current === ctl) {
        connecting.current = null
        setSubmitting(false)
      }
    }
  }

  const isDesktop = purpose === 'desktop'
  const purposeLabel = purpose === 'terminal' ? '快速终端' : purpose === 'desktop' ? '远程桌面' : 'SFTP 文件'

  return (
    <Dialog
      open={open}
      wide
      title={`${purposeLabel} · ${device.display_name}`}
      description={prep?.route_display ? `连接路径：${prep.route_display}` : `${device.primary_ip || device.host_name}`}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            取消
          </button>
          <button
            type="button"
            disabled={submitting || preparing || !prep}
            onClick={() => void handleConnect()}
            className="ui-btn ui-btn-primary"
          >
            {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {acceptNewHostKey ? '确认新指纹并连接' : '立即连接'}
          </button>
        </>
      }
    >
      <div className="space-y-3 text-[13px]">
        {/* 已存档案切换 */}
        {device.profiles && device.profiles.filter((p) => p.purpose === purpose).length > 0 && (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted">已存档案：</span>
            {device.profiles
              .filter((p) => p.purpose === purpose)
              .map((p) => (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => void runPrepare(device, { profile_id: p.id })}
                  className={`rounded-md border px-2 py-1 text-xs ${
                    profileId === p.id ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-hairline-soft text-body'
                  }`}
                >
                  {p.name || `${p.username}@${p.protocol}`}
                  {p.has_saved_secret ? ' · 已存凭据' : ''}
                </button>
              ))}
          </div>
        )}

        {/* 按需服务探测条：依次展示节点在线状态、端口可达性与身份验证就绪状态（Q10） */}
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <Pill tone={device.online ? 'ok' : 'warn'}>{device.online ? '1. 节点在线' : '1. 节点离线'}</Pill>
            {probing ? (
              <span className="inline-flex items-center gap-1 text-muted">
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> 2. 探测端口 {port}...
              </span>
            ) : probe ? (
              <Pill tone={probe.reachable ? 'ok' : 'warn'}>
                {probe.reachable
                  ? `2. 端口 ${probe.port} 可达 (${probe.latency_ms}ms)`
                  : `2. ${
                      probe.status === 'timeout'
                        ? '探测超时'
                        : probe.status === 'refused'
                          ? '连接被拒绝'
                          : probe.status === 'denied'
                            ? '策略拒绝'
                            : probe.status === 'offline'
                              ? '节点离线'
                              : '端口状态未知'
                    }`}
              </Pill>
            ) : (
              <span className="text-muted">2. 等待探测</span>
            )}
            <Pill tone={prep && (!prep.required_fields || prep.required_fields.length === 0) ? 'ok' : 'info'}>
              {prep && (!prep.required_fields || prep.required_fields.length === 0) ? '3. 认证已就绪' : '3. 待补齐认证'}
            </Pill>
            {probe?.banner && <Pill tone="info">{probe.banner}</Pill>}
            {prep?.host_key_verified && (
              <Pill tone="ok">
                <ShieldCheck className="mr-1 inline h-3 w-3" /> 已核验指纹
              </Pill>
            )}
          </div>
          <button
            type="button"
            disabled={probing}
            onClick={() => void runProbe(device.id, protocol || 'ssh', port, true)}
            className="inline-flex items-center gap-1 text-muted hover:text-ink"
          >
            <RefreshCw className={`h-3 w-3 ${probing ? 'animate-spin' : ''}`} /> 刷新检测
          </button>
        </div>
        {probe?.hint && <div className="text-xs text-muted">{probe.hint}</div>}

        {/* 协议与打开方式 */}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label className="mb-1 block text-xs text-muted">连接协议</label>
            {isDesktop ? (
              <Segmented<'rdp' | 'vnc'>
                value={(protocol as 'rdp' | 'vnc') || 'rdp'}
                onChange={(v) => handleProtocolChange(v)}
                options={[
                  { value: 'rdp', label: 'RDP (3389)' },
                  { value: 'vnc', label: 'VNC (5900)' },
                ]}
              />
            ) : purpose === 'files' ? (
              <div className="ui-input flex items-center text-xs text-muted">SFTP（经由 SSH 子系统）</div>
            ) : (
              <Segmented<'tailscale_ssh' | 'ssh'>
                value={protocol === 'tailscale_ssh' ? 'tailscale_ssh' : 'ssh'}
                onChange={(v) => handleProtocolChange(v)}
                options={[
                  { value: 'tailscale_ssh', label: device.recommended_terminal === 'tailscale_ssh' ? 'Tailscale SSH（推荐）' : 'Tailscale SSH' },
                  { value: 'ssh', label: '普通 SSH' },
                ]}
              />
            )}
          </div>
          <div>
            <label className="mb-1 block text-xs text-muted">端口</label>
            <input
              type="number"
              min={1}
              max={65535}
              value={port}
              onChange={(e) => setPort(Number(e.target.value) || 22)}
              onBlur={() => {
                if (device && port !== prep?.port && port >= 1 && port <= 65535) {
                  void runPrepare(device, { protocol, port, auth_type: authType, open_mode: openMode }).then((res) => {
                    if (res) void runProbe(device.id, protocol || 'ssh', port, true)
                  })
                }
              }}
              className="ui-input w-full font-mono"
            />
          </div>
        </div>

        {protocol === 'rdp' && openMode === 'embedded' && (
          <label className="block text-xs">已核验的 RDP 证书指纹（可选）
            <input className="ui-input mt-1 w-full" value={tlsPin} onChange={(e) => setTlsPin(e.target.value)} placeholder="留空时使用网关默认证书验证" />
          </label>
        )}
        {isDesktop && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <label className="mb-1 block text-xs text-muted">打开方式</label>
              <Segmented<'embedded' | 'native'>
                value={openMode}
                onChange={(v) => {
                  setOpenMode(v)
                  void runPrepare(device, { protocol, port, auth_type: authType, open_mode: v })
                }}
                options={[
                  { value: 'embedded', label: '浏览器内嵌桌面' },
                  { value: 'native', label: '系统原生客户端' },
                ]}
              />
            </div>
            <label className="mt-4 inline-flex cursor-pointer items-center gap-2 text-xs text-body">
              <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} />
              <span>只读观看（后端同步拦截输入与写入）</span>
            </label>
          </div>
        )}

        {protocol === 'vnc' && openMode === 'embedded' && (
          <p className="text-xs text-muted">内嵌 VNC 已自带转发，无需安装 guacd。Mac 请开启屏幕共享，按目标要求使用获准的 Mac 账户或单独设置的 VNC 密码。</p>
        )}
        {purpose === 'terminal' && /mac|darwin/i.test(device.os || '') && (
          <p className="text-xs text-muted">Mac 的「系统设置 → 通用 → 共享 → 远程登录」使用普通 SSH。请填写目标 Mac 的账户短名称。仅在目标另行启用 Tailscale SSH 时选择该协议。</p>
        )}

        {/* 身份与认证方式 */}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label className="mb-1 block text-xs text-muted">远端用户名</label>
            <input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder={protocol === 'vnc' ? 'VNC 可选用户名' : '例如 root / ubuntu / administrator'}
              className="ui-input w-full"
            />
          </div>
          {protocol === 'rdp' ? (
            <div>
              <label className="mb-1 block text-xs text-muted">Windows 域（可选）</label>
              <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="WORKGROUP" className="ui-input w-full" />
            </div>
          ) : protocol !== 'tailscale_ssh' && protocol !== 'vnc' ? (
            <div>
              <label className="mb-1 block text-xs text-muted">认证方式（单一严格认证，不自动轮试）</label>
              <select value={authType} onChange={(e) => setAuthType(e.target.value)} className="ui-input w-full">
                <option value="password">密码</option>
                <option value="managed_key">托管 SSH 密钥库</option>
                <option value="host_ref">复用已纳管机器凭据</option>
                <option value="key_file">本机私钥文件路径</option>
                <option value="key_content">临时粘贴私钥</option>
              </select>
            </div>
          ) : null}
        </div>

        {/* 动态凭据输入框 */}
        {(authType === 'password' || protocol === 'rdp' || protocol === 'vnc') && openMode === 'embedded' && (
          <div>
            <label className="mb-1 block text-xs text-muted">
              登录密码 {prep?.profile_id && !prep.required_fields?.includes('password') ? '（留空则复用已存凭据）' : ''}
            </label>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="输入本次登录密码"
              className="ui-input w-full"
              autoComplete="off"
            />
          </div>
        )}

        {authType === 'managed_key' && (
          <div>
            <label className="mb-1 block text-xs text-muted">选择托管 SSH 密钥</label>
            <select value={sshKeyRefId} onChange={(e) => setSshKeyRefId(e.target.value)} className="ui-input w-full">
              <option value="">-- 请选择 --</option>
              {sshKeys.map((k) => (
                <option key={k.id} value={k.id}>
                  {k.name}
                </option>
              ))}
            </select>
          </div>
        )}

        {authType === 'host_ref' && (
          <div>
            <label className="mb-1 block text-xs text-muted">
              复用已纳管机器凭据（仍拨向当前已核实的组网目标 {device.primary_ip}）
            </label>
            {hosts.length === 0 ? (
              <div className="rounded-md border border-tone-warn/40 bg-tone-warn-soft px-2.5 py-2 text-xs text-tone-warn">
                主机凭据库当前不可用或暂无已纳管机器，需要重新选择凭据来源（例如密码、托管密钥或临时私钥）。
              </div>
            ) : (
              <select value={hostRefId} onChange={(e) => setHostRefId(e.target.value)} className="ui-input w-full">
              <option value="">-- 请选择机器 --</option>
              {hosts.map((h) => (
                <option key={h.id} value={h.id}>
                  {h.name} ({h.username}@{h.host})
                </option>
                ))}
              </select>
            )}
          </div>
        )}

        {authType === 'key_file' && (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs text-muted">本机私钥路径（仅本机生效，绝不上传）</label>
              <input value={keyPath} onChange={(e) => setKeyPath(e.target.value)} placeholder="~/.ssh/id_ed25519" className="ui-input w-full font-mono" />
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">私钥口令（如加密）</label>
              <input type="password" value={keyPassphrase} onChange={(e) => setKeyPassphrase(e.target.value)} className="ui-input w-full" />
            </div>
          </div>
        )}

        {authType === 'key_content' && (
          <div className="space-y-2">
            <label className="block text-xs text-muted">临时私钥内容（PEM）</label>
            <textarea
              rows={4}
              value={keyContent}
              onChange={(e) => setKeyContent(e.target.value)}
              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
              className="ui-input w-full font-mono text-xs"
            />
            <input type="password" value={keyPassphrase} onChange={(e) => setKeyPassphrase(e.target.value)} placeholder="私钥口令（可选）" className="ui-input w-full" />
          </div>
        )}

        {/* 终端专属选项：tmux 持久化 */}
        {purpose === 'terminal' && (
          <div className="flex flex-wrap items-center gap-3 rounded-lg border border-hairline-soft bg-surface/60 px-3 py-2 text-xs">
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input type="checkbox" checked={useTmux} onChange={(e) => setUseTmux(e.target.checked)} />
              <span>使用远端 tmux（跨服务重启保持会话）</span>
            </label>
            {useTmux && (
              <input
                value={tmuxName}
                onChange={(e) => setTmuxName(e.target.value)}
                placeholder="tmux 会话名（留空自动生成）"
                className="ui-input-sm w-48 font-mono"
              />
            )}
          </div>
        )}

        {/* 记住配置（默认勾选）与保存凭据（默认关闭） */}
        <div className="flex flex-wrap items-center gap-4 border-t border-hairline-soft pt-2.5 text-xs">
          <label className="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" checked={rememberProfile} onChange={(e) => setRememberProfile(e.target.checked)} />
            <span>记住连接配置（不含密码）</span>
          </label>
          {protocol === 'vnc' || authType === 'host_ref' || authType === 'managed_key' || authType === 'tailscale_ssh' ? (
            <span className="text-muted">当前方式仅记住连接参数，不保存登录凭据</span>
          ) : prep?.allow_save_credential ? (
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input
                type="checkbox"
                checked={saveCredential}
                disabled={!rememberProfile}
                onChange={(e) => setSaveCredential(e.target.checked)}
              />
              <KeyRound className="h-3 w-3 text-muted" />
              <span>加密保存本次登录凭据</span>
            </label>
          ) : (
            <span className="text-muted">保存凭据已由本机安全策略默认关闭</span>
          )}
        </div>

        {/* 警告与错误提示 */}
        {prep?.warnings && prep.warnings.length > 0 && (
          <Notice tone="warn" icon={AlertTriangle}>
            <div className="space-y-1">
              {prep.warnings.map((w, idx) => (
                <div key={idx}>· {w}</div>
              ))}
            </div>
          </Notice>
        )}

        {errMsg && (
          <Notice tone="error" icon={ShieldAlert}>
            <div>{errMsg}</div>
            {identityChanged && fingerprint && (
              <label className="mt-2 inline-flex cursor-pointer items-center gap-1.5 font-medium">
                <input
                  type="checkbox"
                  checked={acceptNewHostKey}
                  onChange={(e) => setAcceptNewHostKey(e.target.checked)}
                />
                <span>我已核实目标设备变更原因，信任新的主机公钥指纹并继续</span>
              </label>
            )}
          </Notice>
        )}
      </div>
    </Dialog>
  )
}
