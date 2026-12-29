/** 宿主只负责插槽的装配与开关，不转发任何业务类型或设备数据。 */
import { shellApi, useFeatures } from '@workbench/shell'
import { CredentialChoicesV1, remoteAccessV1 } from '@workbench-modules/remoteaccess/setup'
import { TailscaleModule } from '../modules/tailscale/TailscaleModule'

/** 适配宿主保留的机器和密钥目录接口，无参数。返回展示字段，任一来源不可用时只清空对应列表。 */
async function readCredentialChoices() {
  type Host = { id: string; name: string; username: string; host: string }
  type Key = { id: string; name: string; fingerprint?: string }
  const [hosts, keys] = await Promise.all([
    shellApi<Host[]>('/api/hosts').catch(() => []),
    shellApi<{ ssh_keys: Key[] }>('/api/ssh-keys').then((res) => res.ssh_keys).catch(() => []),
  ])
  return {
    hosts: (hosts ?? []).map(({ id, name, username, host }) => ({ id, name, username, host })),
    sshKeys: (keys ?? []).map(({ id, name, fingerprint }) => ({ id, name, fingerprint })),
  }
}

/** 按 active（布尔前台标记）装配组网页，返回页面。停用时移除远程动作和工作区。 */
export function NetworkPage({ active }: { active: boolean }) {
  const { enabled } = useFeatures()
  const available = enabled('network') && enabled('remote_access')
  return (
    <CredentialChoicesV1.Provider value={available ? readCredentialChoices : null}>
      <TailscaleModule active={active} remote={available ? remoteAccessV1 : undefined} />
    </CredentialChoicesV1.Provider>
  )
}
