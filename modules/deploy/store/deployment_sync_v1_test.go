// 验证部署分区在没有项目提供者的独立数据库中也能安全恢复，不依赖其他业务模块的夹具。
package deploystore

import (
	"errors"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// TestDeploymentSyncV1Restore 用 t（*testing.T）验证悬空引用、批内回滚和本机实例隔离。
// 无返回值。部分恢复、误删本机配置、回环或缺少关联时丢失部署均使测试失败。
func TestDeploymentSyncV1Restore(t *testing.T) {
	f := openFixture(t)
	owner := NewDeploymentSyncV1(f.wb)
	ctx := t.Context()
	opts := syncer.ApplyOpts{}
	rec, err := deploymentRecord(DeploymentSyncRow{ID: "remote", ProjectID: "unavailable", HostID: "host", InstanceName: "original"}, false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := owner.ApplyRemote(ctx, rec, nil, opts)
	if err != nil || !result.Applied {
		t.Fatalf("缺失的项目应保留标识 %v %v", result, err)
	}
	row, err := f.st.GetDeploymentForSync(rec.EntityID)
	if err != nil || row.ProjectID != "unavailable" {
		t.Fatalf("关联未保存 %v", err)
	}

	// 模拟已绑定进程的本机部署。远端不能通过复用其标识覆盖目录或用墓碑删除本机服务。
	f.projects["local-project"] = Project{ID: "local-project", Name: "local", Slug: "local"}
	local, err := f.st.CreateDeployment(Deployment{ProjectID: "local-project", HostID: LocalHostID, ProcessMode: "process", ExecStart: "./local"})
	if err != nil {
		t.Fatal(err)
	}
	collision := rec
	collision.EntityID = local.ID
	first := rec
	first.EntityID = "new-first"
	for _, second := range []syncer.ChangeRecord{collision, first, {EntityType: "deployment", EntityID: "invalid", Payload: []byte("{")}} {
		n, err := owner.RestoreSnapshot(ctx, []syncer.ChangeRecord{first, second}, opts)
		if err == nil || n != 0 {
			t.Fatalf("无效的后续记录未阻止提交 %d %v", n, err)
		}
		if _, err := f.st.GetDeploymentForSync(first.EntityID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("前一条记录没有回滚 %v", err)
		}
	}
	if err := f.st.SyncDeleteDeployment(local.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.st.GetDeployment(local.ID); err != nil || got.ExecStart != "./local" || !IsLocalHostID(got.HostID) {
		t.Fatalf("本机部署受损 %v", err)
	}
	if n, err := owner.RestoreSnapshot(ctx, []syncer.ChangeRecord{first}, opts); err != nil || n != 1 {
		t.Fatalf("合法恢复失败 %d %v", n, err)
	}
	if n, err := f.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatalf("产生意外出站 %d %v", n, err)
	}
}

// TestDeploymentSyncV1CorruptConfig 用 t（*testing.T）模拟旧数据无法读取，不返回值。
// 导出、合入和恢复均应中止，禁止在读取旧凭据失败后以空值覆盖或将损坏记录作为删除。
func TestDeploymentSyncV1CorruptConfig(t *testing.T) {
	f := openFixture(t)
	owner := NewDeploymentSyncV1(f.wb)
	row := DeploymentSyncRow{ID: "dep", HostID: "host", ProjectID: "p"}
	if err := f.st.SyncUpsertDeployment(row, true); err != nil {
		t.Fatal(err)
	}
	// 夹具独占临时库，单行注入故障，无并发写入，无需跨操作事务。
	if _, err := f.wb.DB().Exec("UPDATE deployments SET env_vars_json='invalid' WHERE id=?", row.ID); err != nil {
		t.Fatal(err)
	}
	// 启动修复不能把损坏值重新加密成看似有效的配置。在线编辑与同步均应中止且不改原始值。
	if err := RepairLegacyConfig(f.wb.DB(), f.wb.Cipher()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateDeployment(row.ID, Deployment{}); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatal("编辑入口忽略了不可读凭据")
	}
	var original string
	if err := f.wb.DB().QueryRow("SELECT env_vars_json FROM deployments WHERE id=?", row.ID).Scan(&original); err != nil || original != "invalid" {
		t.Fatal("损坏的原始配置被改写", err)
	}
	if _, err := owner.ExportEntity(t.Context(), row.ID, syncer.ExportOpts{}); err == nil {
		t.Fatal("损坏的凭据被当作空值")
	}
	if _, err := owner.ExportAll(t.Context(), syncer.ExportOpts{}); err == nil {
		t.Fatal("损坏的凭据进入全量导出")
	}
	if err := f.st.SyncUpsertDeployment(row, false); err == nil {
		t.Fatal("合入覆盖了不可读凭据")
	}
	rec, err := deploymentRecord(row, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := owner.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{rec}, syncer.ApplyOpts{}); err == nil || n != 0 {
		t.Fatal("恢复覆盖了不可读凭据")
	}
}

// TestDeploymentRestoreBaseline 接收 t（*testing.T），无返回值。使用独立库验证空集、同标识编辑及重新保护。
// 任何漏检或失败后仍有提交都中止测试，使用顺序写入模拟两次请求，无需依赖时序。
func TestDeploymentRestoreBaseline(t *testing.T) {
	f := openFixture(t)
	owner := NewDeploymentSyncV1(f.wb)
	ctx := t.Context()
	row := DeploymentSyncRow{ID: "instance", HostID: "host", ProjectID: "project", InstanceName: "历史配置"}
	rec, err := deploymentRecord(row, false)
	if err != nil {
		t.Fatal(err)
	}
	source := []syncer.ChangeRecord{rec}
	if n, err := owner.RestoreCheckedV1(ctx, source, syncer.ApplyOpts{}, nil); err == nil || n != 0 {
		t.Fatal("未取得保护范围仍写入部署")
	}
	if n, err := owner.RestoreCheckedV1(ctx, source, syncer.ApplyOpts{}, map[string]string{}); err != nil || n != 1 {
		t.Fatal("空库恢复失败", err)
	}
	before, err := owner.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil || len(before) != 1 {
		t.Fatal("未取得保护版本", err)
	}
	row.InstanceName = "本机新编辑"
	if err := f.st.SyncUpsertDeployment(row, true); err != nil {
		t.Fatal(err)
	}
	if n, err := owner.RestoreCheckedV1(ctx, source, syncer.ApplyOpts{}, map[string]string{row.ID: before[0].Hash}); err == nil || n != 0 {
		t.Fatal("未检测到同一实例内容变化")
	}
	if got, err := f.st.GetDeploymentForSync(row.ID); err != nil || got.InstanceName != row.InstanceName {
		t.Fatal("本机修改丢失", err)
	}
	after, err := owner.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil || len(after) != 1 {
		t.Fatal("重新取得保护版本失败", err)
	}
	if n, err := owner.RestoreCheckedV1(ctx, source, syncer.ApplyOpts{}, map[string]string{row.ID: after[0].Hash}); err != nil || n != 1 {
		t.Fatal("重新确认后恢复失败", err)
	}
}
