/** 部署模块对组网提供的只读目录、机器导航和任务进度。原始主机与托管密钥记录均留在部署适配器内。 */
import { useMemo } from 'react'
import { api, openDeployHost, useShell, type Host, type InitTask, type SSHKey } from './runtime'

/** 无参数，返回 Promise，包含机器选择所需字段。无权或读取失败由调用方关闭选择入口。 */
async function listMachines() {
  const hosts = await api<Host[]>('/api/hosts')
  return (hosts || []).map(({ id, name, host, status, os_family }) => ({ id, name, host, status, os_family }))
}

/** 无参数，返回 Promise，包含远程登录所需的公开候选项。两个来源独立失败，绝不读取本机密钥文件。 */
async function readCredentialChoices() {
  const [hosts, keys] = await Promise.all([
    api<Host[]>('/api/hosts').catch(() => []),
    api<{ ssh_keys: SSHKey[] }>('/api/deploy/ssh-keys').then((data) => data.ssh_keys).catch(() => []),
  ])
  return {
    hosts: (hosts || []).map(({ id, name, username, host }) => ({ id, name, username, host })),
    sshKeys: (keys || []).map(({ id, name, fingerprint }) => ({ id, name, fingerprint })),
  }
}

/**
 * 接收 id（string，安装任务标识）与 hostId（string，所选机器），返回 Promise，仅包含目标任务进度。
 * 任务过期或机器不一致时拒绝继续，防止展示无关安装任务的日志与主机信息。
 */
async function installation(id: string, hostId: string) {
  const task = await api<InitTask>(`/api/init-tasks/${encodeURIComponent(id)}`)
  if (task.id !== id || task.host_id !== hostId) throw new Error('安装任务已失效，请刷新机器状态')
  return { id, status: task.status, error: task.error }
}

/**
 * 无参数，返回第一版组网端口。原始机器只交给宿主终端服务，页面只需传入稳定标识。
 * 机器删除、权限变化或加载失败时拒绝打开。组件卸载或权限失效后不再发起迟到的终端导航。
 */
export function useNetworkMachinesV1() {
  const { openTerminal } = useShell()
  return useMemo(() => {
    // 独立对象避免低权限插槽通过运行时属性访问其他提供者所需的终端和密钥入口。
    const directory = { version: 1 as const, list: listMachines }
    /** 接收 id（string，机器标识）及 signal（AbortSignal，调用周期），返回 Promise<void>，失效时拒绝。 */
    async function terminal(id: string, signal: AbortSignal) {
      const hosts = await api<Host[]>('/api/hosts', { signal })
      if (signal.aborted) return
      const machine = hosts?.find((item) => item.id === id)
      if (!machine) throw new Error('找不到关联的机器')
      openTerminal(machine)
    }
    return {
      navigation: { ...directory, open: openDeployHost, terminal },
      installers: { ...directory, installation },
      readCredentialChoices,
    }
  }, [openTerminal])
}
