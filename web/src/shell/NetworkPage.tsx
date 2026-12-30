/** 组网页组合根只装配各模块公开的第一版插槽，业务数据由提供者读取并裁剪。 */
import { useFeatures } from '@workbench/shell'
import { CredentialChoicesV1, remoteAccessV1 } from '@workbench-modules/remoteaccess/setup'
import { useNetworkMachinesV1 } from '@workbench-modules/deploy/networkPorts'
import { FrpMachinesV1, useFrpNetworkV1 } from '@workbench-modules/frp/NetworkWorkspace'
import { TailscaleModule } from '../modules/tailscale/TailscaleModule'
import { NetworkMachinesV1 } from '../modules/tailscale/machines'

/** 接收 active（boolean，前台状态），返回组网页。功能关闭时撤下端口，避免隐藏页面继续持有凭据候选或会话入口。 */
export function NetworkPage({ active }: { active: boolean }) {
  const { enabled } = useFeatures()
  const network = enabled('network')
  const available = network && enabled('remote_access')
  const directory = useNetworkMachinesV1()
  const machines = network && enabled('projects') ? directory : null
  const tunnels = useFrpNetworkV1(active && network)
  if (!network) return null
  return (
    <CredentialChoicesV1.Provider value={available && machines ? machines.readCredentialChoices : null}>
      <NetworkMachinesV1.Provider value={machines?.navigation ?? null}>
        <FrpMachinesV1.Provider value={machines?.installers ?? null}>
          <TailscaleModule active={active} tunnels={tunnels} remote={available ? remoteAccessV1 : undefined} />
        </FrpMachinesV1.Provider>
      </NetworkMachinesV1.Provider>
    </CredentialChoicesV1.Provider>
  )
}
