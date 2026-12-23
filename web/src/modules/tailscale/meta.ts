import { Network } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const networkMeta: WorkbenchModuleMeta = {
  id: 'network',
  title: '组网',
  subtitle: 'Tailscale · Headscale · frp 内网穿透',
  icon: 'Network',
  iconComponent: Network,
  group: '工作',
}
