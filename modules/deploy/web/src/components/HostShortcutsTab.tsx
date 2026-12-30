import { useEffect, useMemo, useState } from 'react'
import { Check, ClipboardCopy, HardDrive, KeyRound, Loader2, Pin, Play, Power, ScrollText, Terminal, X } from 'lucide-react'
import { api } from '../runtime'
import type { ConfirmState } from '../runtime'
import type { Host, InitScript, SSHKey } from '../runtime'
import { Card, EmptyState, Pill, Segmented, Tag } from '../runtime'
import { buildSSHCommand, copyText } from '../hostActions'
import { isDarwin, platformsLabel, scriptMatchesHost } from '../platform'

export function ShortcutsTab({
  host,
  allHosts,
  scripts,
  managedKeys,
  onScriptsChanged,
  onTasksChange,
  onOpenTerminal,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  allHosts: Host[]
  scripts: InitScript[]
  managedKeys: SSHKey[]
  onScriptsChanged: () => void
  onTasksChange: () => void
  onOpenTerminal: (h: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [copiedSSH, setCopiedSSH] = useState(false)
  const [keySource, setKeySource] = useState<'managed' | 'custom'>(managedKeys.length > 0 ? 'managed' : 'custom')
  const [selectedKeyId, setSelectedKeyId] = useState(managedKeys[0]?.id || '')
  const [customPubKey, setCustomPubKey] = useState('')
  const [pushingKey, setPushingKey] = useState(false)

  const [runningScriptId, setRunningScriptId] = useState<string | null>(null)
  const [pinningId, setPinningId] = useState<string | null>(null)

  const [maintBusy, setMaintBusy] = useState<string | null>(null)
  const [maintOutput, setMaintOutput] = useState<{ title: string; content: string } | null>(null)

  useEffect(() => {
    if (!selectedKeyId && managedKeys.length > 0) {
      setSelectedKeyId(managedKeys[0].id)
      if (!customPubKey) setKeySource('managed')
    }
  }, [managedKeys, selectedKeyId, customPubKey])

  const sshCmd = useMemo(() => buildSSHCommand(host, allHosts), [host, allHosts])

  /** 无参数，返回 Promise<void>。链路缺失时阻止复制，剪贴板不可用时提示手动复制。 */
  const copySSHCmd = async () => {
    if (!sshCmd) return
    const ok = await copyText(sshCmd)
    if (ok) {
      setCopiedSSH(true)
      onNotify('已复制 SSH 连接命令')
      setTimeout(() => setCopiedSSH(false), 1800)
    } else {
      onNotify('复制失败，请手动选中复制', true)
    }
  }

  const pushKey = async () => {
    if (keySource === 'managed' && !selectedKeyId) {
      onNotify('请先选择一个托管 SSH 密钥', true)
      return
    }
    if (keySource === 'custom' && !customPubKey.trim()) {
      onNotify('请粘贴 OpenSSH 公钥内容（ssh-ed25519 / ssh-rsa ...）', true)
      return
    }
    setPushingKey(true)
    try {
      const res = await api<{ message: string; fingerprint: string }>(`/api/hosts/${host.id}/ssh/push-key`, {
        method: 'POST',
        body: JSON.stringify(
          keySource === 'managed' ? { ssh_key_id: selectedKeyId } : { public_key: customPubKey.trim() },
        ),
      })
      onNotify(res.message || '公钥已推送')
      if (keySource === 'custom') setCustomPubKey('')
    } catch (e: any) {
      onNotify(e.message || '分发公钥失败', true)
    } finally {
      setPushingKey(false)
    }
  }

  const compatibleScripts = useMemo(() => {
    const list = scripts.filter((sc) => scriptMatchesHost(sc.platforms || '', host.os_family))
    return [...list].sort((a, b) => Number(Boolean(b.pinned_to_host_menu)) - Number(Boolean(a.pinned_to_host_menu)))
  }, [scripts, host.os_family])

  const runScriptBackground = async (sc: InitScript) => {
    setRunningScriptId(sc.id)
    try {
      await api('/api/init-tasks', {
        method: 'POST',
        body: JSON.stringify({ host_ids: [host.id], script_ids: [sc.id], custom_script: '' }),
      })
      onNotify(`已在后台启动「${sc.name}」(${host.name})，可在任务托盘或初始化页查看实时日志`)
      onTasksChange()
    } catch (e: any) {
      onNotify(e.message || '启动任务失败', true)
    } finally {
      setRunningScriptId(null)
    }
  }

  const sendScriptToTerminal = (sc: InitScript) => {
    onOpenTerminal(host, { label: sc.name, command: sc.script })
  }

  const togglePin = async (sc: InitScript) => {
    setPinningId(sc.id)
    try {
      await api(`/api/init-scripts/${sc.id}/quick`, {
        method: 'PATCH',
        body: JSON.stringify({
          pinned_to_host_menu: !sc.pinned_to_host_menu,
          exec_mode: sc.exec_mode || 'task',
        }),
      })
      onScriptsChanged()
    } catch (e: any) {
      onNotify(e.message || '更新钉选失败', true)
    } finally {
      setPinningId(null)
    }
  }

  const runSystemAction = (action: 'docker_prune' | 'journal_vacuum' | 'reboot', label: string, desc: string, danger = false) => {
    onRequestConfirm({
      title: `${label} · ${host.name}`,
      description: desc,
      confirmLabel: `确认${label}`,
      danger,
      scene: 'host_danger',
      onConfirm: async () => {
        setMaintBusy(action)
        try {
          const res = await api<{ output: string }>(`/api/hosts/${host.id}/ops/action`, {
            method: 'POST',
            body: JSON.stringify({ action, confirm: true }),
          })
          onNotify(`${label}已执行`)
          setMaintOutput({ title: label, content: res.output || '执行完成（无额外输出）' })
        } catch (e: any) {
          onNotify(e.message || `${label}失败`, true)
        } finally {
          setMaintBusy(null)
        }
      },
    })
  }

  const viewSystemLogs = async () => {
    setMaintBusy('logs')
    try {
      const res = await api<{ content: string }>(`/api/hosts/${host.id}/ops/logs?kind=system&lines=200`)
      setMaintOutput({ title: '系统日志 (journalctl)', content: res.content || '（暂无系统日志）' })
    } catch (e: any) {
      onNotify(e.message || '读取系统日志失败', true)
    } finally {
      setMaintBusy(null)
    }
  }

  return (
    <div className="space-y-6">
      {/* 1. Quick Commands & Pinned Init Scripts */}
      <Card
        title="快捷命令与初始化脚本"
        description="支持一键在后台流式执行，或直接发往交互式 Web 终端；点图钉可钉选到机器页行菜单。"
      >
        {compatibleScripts.length === 0 ? (
          <EmptyState icon={Terminal} title="暂无适用脚本" description="可在「初始化脚本」页新增常用运维命令或脚本。" />
        ) : (
          <div className="divide-y divide-hairline-soft">
            {compatibleScripts.map((sc) => (
              <div key={sc.id} className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink">{sc.name}</span>
                    {sc.pinned_to_host_menu && (
                      <Pill tone="info">
                        <Pin className="h-3 w-3" /> 已钉选
                      </Pill>
                    )}
                    <Tag>{platformsLabel(sc.platforms || '')}</Tag>
                    <Tag>{sc.exec_mode === 'terminal' ? '默认发终端' : '默认后台'}</Tag>
                  </div>
                  {sc.description && <div className="mt-0.5 truncate text-[12px] text-muted">{sc.description}</div>}
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <button
                    type="button"
                    disabled={pinningId === sc.id}
                    onClick={() => togglePin(sc)}
                    title={sc.pinned_to_host_menu ? '取消钉选到机器行菜单' : '钉选到机器行菜单'}
                    className={`ui-icon-btn h-7 w-7 ${sc.pinned_to_host_menu ? '!text-primary' : ''}`}
                  >
                    <Pin className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={runningScriptId === sc.id}
                    onClick={() => runScriptBackground(sc)}
                    className="ui-btn h-7 px-2.5 text-[12px]"
                  >
                    {runningScriptId === sc.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
                    后台执行
                  </button>
                  <button
                    type="button"
                    onClick={() => sendScriptToTerminal(sc)}
                    className="ui-btn h-7 px-2.5 text-[12px]"
                  >
                    <Terminal className="h-3 w-3" /> 发往终端
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* 2. SSH Connection Helper & Push Public Key */}
      <Card
        title="SSH 连接助手与免密分发"
        description="快速复制本机终端直连命令（自动包含 -J 跳板机链与端口），或将托管 SSH 公钥安全写入目标机 authorized_keys。"
      >
        <div className="space-y-4">
          <div>
            <div className="ui-label">完整 SSH 命令</div>
            <div className="flex items-center gap-2">
              <code className="flex-1 overflow-x-auto rounded-lg border border-hairline bg-surface px-3 py-2 font-mono text-[12.5px] text-ink">
                {sshCmd || '跳板链不可用，请先编辑机器并修复跳板配置'}
              </code>
              <button type="button" disabled={!sshCmd} onClick={copySSHCmd} className="ui-btn shrink-0">
                {copiedSSH ? <Check className="h-3.5 w-3.5 text-tone-ok" /> : <ClipboardCopy className="h-3.5 w-3.5" />}
                {copiedSSH ? '已复制' : '复制命令'}
              </button>
            </div>
          </div>

          <div className="border-t border-hairline-soft pt-4">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <span className="text-[12.5px] font-medium text-ink">一键分发公钥至 ~/.ssh/authorized_keys</span>
              <Segmented<'managed' | 'custom'>
                value={keySource}
                onChange={setKeySource}
                options={[
                  { value: 'managed', label: '托管 SSH 密钥', count: managedKeys.length },
                  { value: 'custom', label: '手动粘贴公钥' },
                ]}
              />
            </div>

            {keySource === 'managed' ? (
              managedKeys.length === 0 ? (
                <div className="rounded-lg border border-hairline-soft bg-surface px-3.5 py-3 text-[12px] text-muted">
                  密钥库中暂无托管密钥，请先在机器页右上角「SSH 密钥库」添加，或切换到「手动粘贴公钥」。
                </div>
              ) : (
                <div className="flex flex-wrap items-center gap-2">
                  <select
                    value={selectedKeyId}
                    onChange={(e) => setSelectedKeyId(e.target.value)}
                    className="ui-input h-9 min-w-[220px] flex-1 text-[13px]"
                  >
                    {managedKeys.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.name} ({k.fingerprint})
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={pushingKey}
                    onClick={pushKey}
                    className="ui-btn ui-btn-primary h-9"
                  >
                    {pushingKey ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
                    推送公钥（去重 + 校验权限）
                  </button>
                </div>
              )
            ) : (
              <div className="space-y-2">
                <textarea
                  rows={3}
                  value={customPubKey}
                  onChange={(e) => setCustomPubKey(e.target.value)}
                  placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... user@host"
                  className="ui-textarea font-mono text-[12px]"
                />
                <div className="flex justify-end">
                  <button
                    type="button"
                    disabled={pushingKey || !customPubKey.trim()}
                    onClick={pushKey}
                    className="ui-btn ui-btn-primary h-8"
                  >
                    {pushingKey ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
                    推送公钥
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      </Card>

      {/* 3. System Maintenance Actions */}
      <Card
        title="系统维护与日志"
        description="受控内置系统运维指令；具有影响的操作均会二次确认。"
      >
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" disabled={maintBusy !== null} onClick={viewSystemLogs} className="ui-btn">
            {maintBusy === 'logs' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ScrollText className="h-3.5 w-3.5" />}
            查看系统日志
          </button>
          <button
            type="button"
            disabled={maintBusy !== null}
            onClick={() =>
              runSystemAction(
                'docker_prune',
                '清理 Docker 无用资源',
                '将执行 `docker system prune -f`，清理已停止的容器、悬空镜像、未使用网络和构建缓存（不影响正在运行的容器与数据卷）。',
              )
            }
            className="ui-btn"
          >
            {maintBusy === 'docker_prune' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <HardDrive className="h-3.5 w-3.5" />}
            清理 Docker 缓存
          </button>
          <button
            type="button"
            disabled={maintBusy !== null || isDarwin(host)}
            onClick={() =>
              runSystemAction(
                'journal_vacuum',
                '清理系统日志',
                '将执行 `journalctl --vacuum-time=7d --vacuum-size=200M`，仅保留最近 7 天且不超过 200 MB 的系统日志。',
              )
            }
            className="ui-btn"
          >
            {maintBusy === 'journal_vacuum' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ScrollText className="h-3.5 w-3.5" />}
            清理 systemd 日志
          </button>
          <button
            type="button"
            disabled={maintBusy !== null}
            onClick={() =>
              runSystemAction(
                'reboot',
                '安全重启机器',
                `确定重启「${host.name} (${host.host})」吗？所有正在运行的服务和 SSH 会话都会短暂中断，等待机器恢复后可点击刷新探测。`,
                true,
              )
            }
            className="ui-btn ml-auto hover:!text-tone-error"
          >
            {maintBusy === 'reboot' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Power className="h-3.5 w-3.5" />}
            安全重启机器
          </button>
        </div>

        {maintOutput && (
          <div className="mt-4 overflow-hidden rounded-xl border border-hairline">
            <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3.5 py-2 text-[12px] font-medium text-ink">
              <span>{maintOutput.title}</span>
              <button
                type="button"
                onClick={() => setMaintOutput(null)}
                aria-label="关闭输出"
                title="关闭输出"
                className="text-muted hover:text-ink"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
            <pre className="max-h-64 overflow-auto bg-canvas p-3.5 font-mono text-[12px] leading-relaxed text-body whitespace-pre-wrap break-all">
              {maintOutput.content}
            </pre>
          </div>
        )}
      </Card>
    </div>
  )
}
