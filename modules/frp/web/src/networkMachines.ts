/** FRP 消费侧只声明机器展示字段和安装进度，不引入部署档案、任务日志或凭据类型。 */
import { createContext } from 'react'

export interface MachineChoice {
  id: string
  name: string
  host: string
  os_family?: string
  status: string
}
export interface Installation {
  id: string
  status: string
  error?: string
}
interface Machines {
  version: 1
  list(): Promise<MachineChoice[]>
  installation(id: string, hostId: string): Promise<Installation>
}
export const FrpMachinesV1 = createContext<Machines | null>(null)
