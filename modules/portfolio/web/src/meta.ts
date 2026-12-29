/** 侧栏只登记入口，不展示持仓摘要或资产金额。 */
import { Wallet } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'
export const portfolioMeta: WorkbenchModuleMeta = {
  id: 'portfolio',
  title: '投资组合',
  subtitle: '账户、交易与收益分析',
  group: '效率',
  icon: 'Wallet',
  iconComponent: Wallet,
  isNew: true,
}
