// 删除恢复测试只在独立部署库内注入中断，使用内核公开接口核对同步回执。
package deploystore

import (
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// TestRemovalReceiptRecovery 接收 t（*testing.T，测试上下文），无返回值。
// 覆盖业务事务失败、登记后确认中断、登记前退出及重复启动，回滚或回执归属错误时终止。
func TestRemovalReceiptRecovery(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	const id = "shared-id"
	host := HostSyncRow{ID: id, Name: "测试机器", Host: "node.test", Username: "ops"}
	if err := f.st.SyncUpsertHost(host, false); err != nil {
		t.Fatal(err)
	}
	// exec 接收 statement（string，固定的故障注入语句），无返回值。夹具独占数据库，无并发改表，执行失败即终止。
	exec := func(statement string) {
		t.Helper()
		if _, err := f.st.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	// 待办不可写时业务删除必须回滚，且不发布本机事件。随后模拟登记完成、清理待办时进程中断。
	exec(`CREATE TRIGGER block_stage BEFORE INSERT ON deploy_pending_removals BEGIN SELECT RAISE(ABORT,'stage'); END`)
	if err := f.st.DeleteHost(id); err == nil || len(f.deleted) != 0 {
		t.Fatal("写入待办失败仍然发布了删除事件")
	}
	if _, err := f.st.GetHost(id); err != nil {
		t.Fatal("待办失败未回滚主机", err)
	}
	exec("DROP TRIGGER block_stage")
	exec(`CREATE TRIGGER block_ack BEFORE DELETE ON deploy_pending_removals BEGIN SELECT RAISE(ABORT,'ack'); END`)
	if err := f.st.DeleteHost(id); !errors.Is(err, ErrRemovalPending) || len(f.deleted) != 1 {
		t.Fatal("未区分删除提交与登记确认失败", err)
	}
	exec("DROP TRIGGER block_ack")

	// 登记未确认时不得覆盖同标识的旧删除。另一通道仍可独立导出。
	a := NewHostsAdapter(f.st)
	if _, err := a.ExportAll(ctx, syncer.ExportOpts{}); !errors.Is(err, ErrRemovalPending) {
		t.Fatal("导出了未确认的主机删除", err)
	}
	if res, err := a.ApplyRemote(ctx, syncer.ChangeRecord{EntityType: "host", EntityID: id, Deleted: true}, nil, syncer.ApplyOpts{}); err != nil || !res.Deferred {
		t.Fatal("合入未保留日志位置", err)
	}
	if err := f.st.SyncUpsertHost(host, false); err == nil {
		t.Fatal("恢复越过未确认的主机删除")
	}
	owner := NewDeploymentSyncV1(f.wb)
	if _, err := owner.ExportAll(ctx, syncer.ExportOpts{}); err != nil {
		t.Fatal("主机故障阻塞实例导出", err)
	}

	// 模拟同标识的实例已删除、尚未调用内核登记时退出。仅插入本机待办，不伪造内核账本。
	if _, err := f.st.db.Exec("INSERT INTO deploy_pending_removals(entity_type,entity_id,changed_at) VALUES('deployment',?,?)", id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{}); !errors.Is(err, ErrRemovalPending) {
		t.Fatal("实例恢复越过未登记删除", err)
	}
	restarted := NewStore(f.wb, Hooks{})
	for range 2 {
		if err := restarted.RecoverPendingChanges(); err != nil {
			t.Fatal(err)
		}
	}
	for channel, kind := range map[string]string{SyncModHosts: "host", SyncModProjects: "deployment"} {
		rows, err := f.wb.ListSyncOutbox(channel)
		if err != nil || len(rows) != 1 || !rows[0].Deleted || rows[0].EntityType != kind || rows[0].EntityID != id {
			t.Fatal("墓碑重复或通道归属错误", channel, err)
		}
		if err := restarted.requireRemovalReceipts(kind); err != nil {
			t.Fatal(err)
		}
	}
	if err := restarted.SyncUpsertHost(host, false); err != nil {
		t.Fatal("登记完成后仍无法恢复原标识", err)
	}
}

// TestHostSnapshotRecovery 接收 t（*testing.T，测试上下文），无返回值。
// 只在独占夹具注入脚本写入失败。若机器未随脚本回滚、重试覆盖本机密码或恢复产生出站记录，则终止用例。
func TestHostSnapshotRecovery(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	a := NewHostsAdapter(f.st)
	const id = "snapshot-host"
	if err := f.st.SyncUpsertHost(HostSyncRow{ID: id, Host: "before.test", Password: "local-only"}, true); err != nil {
		t.Fatal(err)
	}
	records := []syncer.ChangeRecord{
		{EntityType: "host", EntityID: id, Payload: []byte(`{"host":"after.test","password":"remote-only","has_secrets":true}`)},
		{EntityType: "init_script", EntityID: "snapshot-script", Payload: []byte(`{"name":"初始化","script":"echo ok"}`)},
		{EntityType: "host_actions_prefs", EntityID: "default", Payload: []byte(`{}`)},
	}
	// 故障点位于主机写入之后。触发器仅对这条测试脚本生效，避免直接操纵内核账本或偏好表。
	if _, err := f.st.db.Exec(`CREATE TRIGGER reject_script BEFORE INSERT ON init_scripts
        WHEN NEW.id='snapshot-script' BEGIN SELECT RAISE(ABORT,'script'); END`); err != nil {
		t.Fatal(err)
	}
	if res, err := a.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err == nil || res.Restored != 0 {
		t.Fatal("脚本错误未中断整批恢复", res, err)
	}
	if h, err := f.st.GetHost(id); err != nil || h.Host != "before.test" {
		t.Fatal("脚本错误未回滚机器档案", err)
	}
	if _, err := f.st.db.Exec("DROP TRIGGER reject_script"); err != nil {
		t.Fatal(err)
	}
	if res, err := a.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil || res.Restored != len(records) {
		t.Fatal("恢复重试失败", res, err)
	}
	if h, err := f.st.GetHost(id); err != nil || h.Host != "after.test" || h.Password != "local-only" {
		t.Fatal("恢复结果或凭据权限异常", err)
	}
	if rows, err := f.wb.ListSyncOutbox(SyncModHosts); err != nil || len(rows) != 0 {
		t.Fatal("恢复重复登记了本机变更", err)
	}
}
