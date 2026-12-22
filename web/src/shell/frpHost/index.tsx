import { configureFrpIntegrations } from '@workbench-modules/frp/runtime'
import { openDeployHost } from '@workbench-modules/deploy/runtime'

// frp's integration with 部署 · 机器 in the flagship (contract v2): shell services come from @workbench/shell.
configureFrpIntegrations({ openDeployHost: openDeployHost as any })
