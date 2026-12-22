import { configureLocalIntegrations } from '@workbench-modules/localsvc/runtime'
import { lazyComponent } from '../../ui/lazyComponent'

// 本机服务's integration with frp (暴露到公网) in the flagship (contract v2): shell services come from @workbench/shell.
const QuickExposeModal = lazyComponent(() => import('@workbench-modules/frp/QuickExposeModal').then((m) => m.QuickExposeModal))

configureLocalIntegrations({ QuickExposeModal })
