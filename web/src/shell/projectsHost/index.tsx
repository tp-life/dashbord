import { configureProjectsIntegrations } from '@workbench-modules/projects/integrations'
import { useDeployController } from '@workbench-modules/deploy/DeployModule'
import { LOCAL_KEYS, useLocalController } from '@workbench-modules/localsvc/LocalModule'
import { HostLink } from '@workbench-modules/frp/FrpPages'
import { ServiceTypeBadge } from '@workbench-modules/deploy/components/ServiceTypeBadge'
import { LocalRunCard } from './LocalRunCard'
import { lazyComponent } from '../../ui/lazyComponent'

/*
 * 项目's cross-module integrations in the flagship (contract v2): the 部署 and 本机服务 controllers,
 * service editors, 素材 and frp host links. Shell services come from @workbench/shell directly.
 */

const ProjectAssetsCard = lazyComponent(() => import('@workbench-modules/assets/ProjectAssetsCard').then((m) => m.ProjectAssetsCard))
const FolderPickerModal = lazyComponent(() => import('@workbench-modules/deploy/components/FolderPickerModal').then((m) => m.FolderPickerModal))
const ServiceEditorModal = lazyComponent(() => import('@workbench-modules/deploy/components/ServiceEditor').then((m) => m.ServiceEditorModal))

configureProjectsIntegrations({
  useDeployController: useDeployController as any,
  useLocalController: useLocalController as any,
  LOCAL_KEYS,
  ServiceEditorModal,
  ServiceTypeBadge,
  FolderPickerModal,
  ProjectAssetsCard,
  LocalRunCard,
  HostLink,
})
