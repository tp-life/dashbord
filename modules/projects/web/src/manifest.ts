import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 项目's pure-metadata frontend manifest (zero React/component imports).
 * Referenced by setup.tsx for slot registration.
 */
export const projectsManifest: ModuleFrontendManifest = {
  id: 'projects',
  provides: [
    { id: 'projects.list_deployment_configs.v1', title: '读取部署模板', description: '仅向部署模块提供已启用服务的配置和版本' },
    { id: 'projects.save_deployment_config.v1', title: '保存部署模板', description: '仅允许部署模块创建服务或按原版本提交项目部署配置' },
    { id: 'projects.import_remote.v1', title: '导入远端 Git 仓库为项目', description: '将 GitHub/GitLab/Gitea 远端仓库登记为受管项目' },
    { id: 'projects.open_clone_dialog.v1', title: '打开克隆项目弹窗', description: '弹出本地克隆仓库对话框并跟踪进度' },
    { id: 'projects.render_readme.v1', title: '渲染仓库 README HTML', description: '将远端仓库 README 渲染为可展示的 HTML 片段' },
    { id: 'projects.open_local.v1', title: '用本机工具打开项目目录', description: '调用已配置的编辑器或终端打开指定项目路径' },
    { id: 'projects.mark_deployable.v1', title: '标记项目为可部署', description: '将项目类型切换为可部署项目（kind=deploy）' },
    { id: 'projects.list_scripts.v1', title: '查询项目脚本与运行目标', description: '返回项目自定义脚本与检测到的可运行目标列表' },
    { id: 'projects.open_task_editor.v1', title: '打开项目任务编辑弹窗', description: '供日程与待办视图直接编辑含里程碑和提醒的项目看板任务' },
  ],
  slots: [
    { id: 'projects.nav.sections', kind: 'panel', title: '项目侧栏分区', description: '项目侧栏中由其他模块提供的页面分区（部署的概览 / 机器、本机等）' },
    { id: 'projects.overview.sections', kind: 'panel', title: '概览页分区', description: '研发概览的可选扩展分区' },
    { id: 'projects.detail.cards', kind: 'panel', title: '项目概览卡片', description: '项目概览右栏中由其他模块提供的卡片（日程的近期安排等）' },
    { id: 'projects.detail.panels', kind: 'panel', title: '项目详情面板', description: '项目概览下方由其他模块提供的整行面板（素材等）' },
    { id: 'projects.plan.sections', kind: 'panel', title: '项目计划附加区', description: '项目计划看板下方由其他模块提供的区块（关联的个人待办等）' },
  ],
  consumes: [
    { id: 'codelab.open_project_file.v1', optional: true, layer: 'frontend', degradation: '保留提交文件浏览、历史、行来源与编辑器定位' },
    { id: 'notes.create.v1', optional: true, layer: 'backend', degradation: '禁用在项目详情页一键新建关联笔记' },
    { id: 'notes.append.v1', optional: true, layer: 'backend', degradation: '禁用向项目关联笔记追加内容' },
    { id: 'notes.search.v1', optional: true, layer: 'backend', degradation: '项目关联笔记选择器不可用' },
    { id: 'schedule.reminder_options.v1', optional: true, layer: 'frontend', degradation: '项目任务提醒下拉回退为默认选项' },
    { id: 'deploy.show_host.v1', optional: true, layer: 'frontend', degradation: '点击部署主机标签不跳转主机详情' },
    { id: 'deploy.pick_path.v1', optional: true, layer: 'frontend', degradation: '禁用通过部署模块选择本机或远端路径' },
    { id: 'deploy.open_service_editor.v1', optional: true, layer: 'frontend', degradation: '隐藏从项目快速创建部署服务入口' },
  ],
}
