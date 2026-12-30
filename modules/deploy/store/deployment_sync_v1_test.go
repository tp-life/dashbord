// 验证部署分区在没有项目提供者的独立数据库中也能安全恢复，不依赖其他业务模块的夹具。
package deploystore

import (
	"errors"
	"testing"

	wbstore "github.com/tp-life/workbench/store"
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

// TestDeploymentWriteReceipt 接收 t（*testing.T，独占单连接夹具），无返回值。
// 登记后的确认中断不能吞掉本机变更，也不能在恢复时接受旧墓碑或重复发布。任一条件不符即报告失败。
func TestDeploymentWriteReceipt(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	owner := NewDeploymentSyncV1(f.wb)
	f.projects["app"] = Project{ID: "app", Name: "应用", Slug: "app", ServiceType: "binary"}
	if err := f.st.SyncUpsertHost(HostSyncRow{ID: "node", Host: "node.test", Username: "ops"}, false); err != nil {
		t.Fatal(err)
	}
	// 触发器只中断待办清理。业务提交与内核登记是真实写入，不需要访问内核账本私表。
	if _, err := f.st.db.Exec(`CREATE TRIGGER stop_write_ack BEFORE UPDATE OF sync_pending_at ON deployments
        WHEN OLD.sync_pending_at IS NOT NULL AND NEW.sync_pending_at IS NULL
        BEGIN SELECT RAISE(ABORT,'ack'); END`); err != nil {
		t.Fatal(err)
	}
	dep, err := f.st.CreateDeployment(Deployment{HostID: "node", ProjectID: "app"})
	if err != nil || !dep.SyncPending {
		t.Fatal("创建未返回本机待登记状态", err)
	}
	if err = f.st.UpdateDeploymentRuntime(dep.ID, "", "running", "", false); err != nil {
		t.Fatal(err)
	}
	current, err := f.st.GetDeployment(dep.ID)
	if err != nil || !current.SyncPending || !current.UpdatedAt.Equal(dep.UpdatedAt) {
		t.Fatal("巡检改变了待办或编辑版本", err)
	}
	rec := syncer.ChangeRecord{EntityType: "deployment", EntityID: dep.ID, Deleted: true}
	if result, err := owner.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{}); err != nil || !result.Deferred {
		t.Fatal("未暂缓旧墓碑", err)
	}
	if _, err = owner.ExportAll(ctx, syncer.ExportOpts{}); !errors.Is(err, ErrDeploymentPending) {
		t.Fatal("导出绕过待办", err)
	}
	if _, err = owner.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{}); !errors.Is(err, ErrDeploymentPending) {
		t.Fatal("恢复绕过待办", err)
	}
	if _, err = f.st.db.Exec("DROP TRIGGER stop_write_ack"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = f.st.RecoverPendingChanges(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].Deleted || rows[0].EntityID != dep.ID || rows[0].EntityType != "deployment" {
		t.Fatal("启动时未复用完整回执", err)
	}
	if err = f.st.SetDeploymentAutoStart(dep.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.UpdateDeployment(dep.ID, *dep); !errors.Is(err, ErrDeploymentChanged) {
		t.Fatal("旧表单覆盖了新配置", err)
	}
	if current, err = f.st.GetDeployment(dep.ID); err != nil || current.SyncPending || !current.AutoStart {
		t.Fatal("新配置或登记结果不正确", err)
	}
}

// TestDeploymentRestoreWindow 接收 t（*testing.T，临时仓储），无返回值。按顺序模拟同库的多个仓储和连接池。
// 发布中进入恢复、普通写入绕过占用、过期交付重放、阻塞纯探活或恢复结束后残留占用都会使测试失败。
func TestDeploymentRestoreWindow(t *testing.T) {
	f := openFixture(t)
	owner := NewDeploymentSyncV1(f.wb)
	ctx := t.Context()
	empty := map[string]string{}
	// 独立连接池不共享进程内名册。主库已经迁移，元信息查询在发布登记前完成，不持有事务。
	var path string
	if err := f.wb.DB().QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	second, err := wbstore.Open(path, f.wb.Cipher())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	peer := NewStore(second, Hooks{})
	stop, err := f.st.BeginDeploymentOperation()
	if err != nil {
		t.Fatal(err)
	}
	if _, release, err := owner.BeginDeploymentRestoreV1(ctx, empty); err == nil {
		release()
		t.Fatal("发布结束前取得了恢复权")
	}
	otherStop, err := peer.BeginDeploymentOperation()
	if err != nil {
		t.Fatal("跨池普通发布应能并存", err)
	}
	stop()
	if _, release, err := owner.BeginDeploymentRestoreV1(ctx, empty); err == nil {
		release()
		t.Fatal("另一池发布回执前取得了恢复权")
	}
	if _, err := owner.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{}); !errors.Is(err, ErrDeploymentRestoring) {
		t.Fatal("直接恢复越过跨池发布", err)
	}
	otherStop()
	deliver, release, err := owner.BeginDeploymentRestoreV1(ctx, empty)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	stop()
	rec, err := deploymentRecord(DeploymentSyncRow{ID: "instance", ProjectID: "missing", HostID: "machine", InstanceName: "还原实例"}, false)
	if err != nil {
		t.Fatal(err)
	}
	rows := []syncer.ChangeRecord{rec}
	opts := syncer.ApplyOpts{}
	if result, err := owner.ApplyRemote(ctx, rec, nil, opts); err != nil || !result.Deferred {
		t.Fatal("合入未保留远端进度", err)
	}
	if _, err := owner.RestoreCheckedV1(ctx, rows, opts, empty); !errors.Is(err, ErrDeploymentRestoring) {
		t.Fatal("直接恢复绕过本轮占用", err)
	}
	if n, err := deliver(ctx, rows, opts); err != nil || n != 1 {
		t.Fatal("本次交付未完成", n, err)
	}
	if err := f.st.UpdateDeploymentRuntime(rec.EntityID, "", "running", "", false); err != nil {
		t.Fatal("纯探活被阻塞", err)
	}
	if done, err := peer.BeginDeploymentOperation(); !errors.Is(err, ErrDeploymentRestoring) {
		if done != nil {
			done()
		}
		t.Fatal("另一连接池在账本确认前执行发布", err)
	}
	if err := f.st.SyncDeleteDeployment(rec.EntityID); !errors.Is(err, ErrDeploymentRestoring) {
		t.Fatal("回执前删除了恢复结果", err)
	}
	if _, err := deliver(ctx, rows, opts); err == nil {
		t.Fatal("同一交付重复执行")
	}
	release()
	if _, done, err := owner.BeginDeploymentRestoreV1(ctx, empty); err == nil {
		done()
		t.Fatal("旧保护摘要允许进入下一轮")
	}
	if err := f.st.SyncDeleteDeployment(rec.EntityID); err != nil {
		t.Fatal("预检失败未释放保护", err)
	}
}
