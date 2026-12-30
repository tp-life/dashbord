// 旗舰组合根只连接已完成迁移和注册的同步提供者。历史通道的载荷、删除和恢复规则归各自所有者。
package main

import (
	"github.com/tp-life/workbench"

	"dashbord/internal/store"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/syncledger"
	"dashbord/modules/projects"
)

// projectPartitionReceiver 是项目适配器在启动期开放的装配入口。暂停适配器不接收写入端口。
type projectPartitionReceiver interface {
	// BindDeploymentSyncV1 接收部署所有者提供的版本化能力，不返回值或错误，仅在启动阶段调用。
	BindDeploymentSyncV1(projects.DeploymentSyncV1)
}

// bindProjectPartitions 接收 modules（工作台完成注册后的同步声明副本），原地绑定或暂停不兼容的通道，无返回值或错误。
// 同时检查拥有者与通道标识，避免同名的其他提供者取得分区。先收集双方再装配，不依赖注册顺序。
// 通道勾选只决定本轮同步范围，不能用来判断提供者缺席，否则会影响单独备份和恢复。
func bindProjectPartitions(modules []workbench.SyncModule) {
	var receiver projectPartitionReceiver
	var provider *deploystore.HostsAdapter
	projectIndex, hasDeployment := -1, false
	for i, entry := range modules {
		if entry.Adapter == nil {
			continue
		}
		switch {
		case entry.ModuleID == "projects" && entry.Adapter.Module() == store.SyncModProjects:
			projectIndex = i
			receiver, _ = entry.Adapter.(projectPartitionReceiver)
		case entry.ModuleID == "deploy" && entry.Adapter.Module() == store.SyncModHosts:
			hasDeployment = true
			provider, _ = entry.Adapter.(*deploystore.HostsAdapter)
		}
	}
	if receiver == nil {
		return
	}
	// 同一项目仓储可能曾被其他组合使用。缺少部署所有者时清除旧授权，禁止从遗留表推测模块可用。
	if provider == nil {
		receiver.BindDeploymentSyncV1(nil)
		// 已注册但无法提供兼容分区时，即使本机还没有实例基线也可能存在未备份的实例。
		// 仅阻止本次启动的项目同步及整机归档，不能把这种异常降级为正常的纯项目发行版。
		if hasDeployment {
			modules[projectIndex].Adapter = syncledger.Paused(store.SyncModProjects)
		}
		return
	}
	receiver.BindDeploymentSyncV1(provider.DeploymentPartitionV1())
}
