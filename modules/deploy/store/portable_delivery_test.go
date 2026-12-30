// 两份独立主库只交换部署分区协议，验证新设备得到版本元数据后仍没有本机包、运行证据或交付回执。
package deploystore

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/deploy/domain/delivery"
)

// TestPortableDeliveryScope 接收 t（*testing.T），无返回值。相同标识的远端合入和恢复不能将保留的密钥与旧运行结果转交另一目标。
func TestPortableDeliveryScope(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	adapter := NewDeploymentSyncV1(f.wb)
	row := DeploymentSyncRow{ID: "instance", ProjectID: "project", HostID: "remote", RemoteDir: "/srv/one",
		CurrentRelease: "v1", CurrentArtifactSHA256: strings.Repeat("a", 64), CreatedAt: time.Now().UTC().Truncate(time.Second),
		EnvVars: []EnvVar{{Key: "TOKEN", Value: "private-token"}}}
	if err := f.st.SyncUpsertDeployment(row, true); err != nil {
		t.Fatal(err)
	}
	// 单条更新模拟目的端已有的运行状态，不改便携配置、不产生待办。其后的恢复操作各自使用独立事务。
	if _, err := f.wb.DB().Exec("UPDATE deployments SET runtime_status='running',last_status_msg='old' WHERE id=?", row.ID); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"host", "project", "version"} {
		other := row
		switch change {
		case "host":
			other.HostID = "another-host"
		case "project":
			other.ProjectID = "another-project"
		case "version":
			other.CurrentRelease, other.CurrentArtifactSHA256 = "../other", ""
		}
		// 直接模拟旧发送端消息，新版导出会在生成记录前拒绝无效版本。
		rec := syncer.ChangeRecord{EntityType: "deployment", EntityID: other.ID}
		rec.Payload, rec.Hash = syncer.MarshalAndHash(toDeploymentSyncPayload(other, false))
		if _, err := adapter.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{}); err == nil {
			t.Fatal("同步接受了目标替换或非法版本", change)
		}
		if n, err := adapter.RestoreSnapshot(ctx, []syncer.ChangeRecord{rec}, syncer.ApplyOpts{}); err == nil || n != 0 {
			t.Fatal("快照接受了目标替换或非法版本", change)
		}
	}
	// 同一主机同名版本在另一个目录并不证明包体相同。旧设备缺少摘要时，不能套用前一目录的摘要。
	row.RemoteDir, row.CurrentArtifactSHA256 = "/srv/two", ""
	row.EnvVars = nil
	rec, err := deploymentRecord(row, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := adapter.RestoreSnapshot(ctx, []syncer.ChangeRecord{rec}, syncer.ApplyOpts{}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	got, err := f.st.GetDeploymentForSync(row.ID)
	if err != nil || got.RemoteDir != row.RemoteDir || got.CurrentArtifactSHA256 != "" ||
		len(got.EnvVars) != 1 || got.EnvVars[0].Value != "private-token" {
		t.Fatal("保留凭据或版本范围错误", err)
	}
	var status, message string
	// 项目能力故意缺席，直接核对部署自己拥有的两列本机状态。只读快照无需写锁。
	if err := f.wb.DB().QueryRow("SELECT runtime_status,last_status_msg FROM deployments WHERE id=?", row.ID).Scan(&status, &message); err != nil || status != "unknown" || message != "" {
		t.Fatal("恢复后仍显示上一目标的本机状态", err)
	}
	if n, err := f.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("接收或恢复产生了回环", n, err)
	}
}

// TestPortableDeliveryMetadata 接收 t（测试上下文），无返回值。摘要丢失、运行数据泄漏、二次导出不一致或额外出站时失败。
// 设备都缺少项目和主机提供者，悬空引用仍须支持协议合入与快照恢复，不能为了恢复元数据创建执行端口。
func TestPortableDeliveryMetadata(t *testing.T) {
	a, b := openFixture(t), openFixture(t)
	source, dest := NewDeploymentSyncV1(a.wb), NewDeploymentSyncV1(b.wb)
	now := time.Now().UTC().Truncate(time.Second)
	ctx := t.Context()
	row := DeploymentSyncRow{ID: "instance", ProjectID: "project", HostID: "remote", ServiceName: "dashbord-demo", ProcessMode: "systemd", AutoStart: true, CurrentRelease: "v1", CurrentArtifactSHA256: strings.Repeat("a", 64), CreatedAt: now, LastDeployedAt: &now}
	original, err := deploymentRecord(row, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = source.ApplyRemote(ctx, original, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	request := uuid.NewString()
	if ok, err := a.st.ClaimDelivery(delivery.Receipt{ID: request, Digest: strings.Repeat("b", 64), Kind: "batch", Action: "deploy", StartedAt: now, Slots: []delivery.ReceiptSlot{{Wave: 1, Position: 1, State: "queued"}}}); err != nil || !ok {
		t.Fatal(err)
	}
	// 通过本机回执端口推进到执行中，不创建任何便携变更。恢复目的设备也不能得到这项占用。
	if err = a.st.AdvanceDeliverySlot(request, strings.Repeat("b", 64), delivery.ReceiptSlot{Wave: 1, Position: 1, State: "started"}); err != nil {
		t.Fatal(err)
	}
	// 单条原子更新模拟来源设备运行现场，不需要跨库事务。禁止携带用户日志、请求号或运行字段。
	if _, err = a.wb.DB().Exec("UPDATE deployments SET runtime_status='running',last_status_msg='private-log' WHERE id=?", row.ID); err != nil {
		t.Fatal(err)
	}
	outgoing, err := source.ExportEntity(ctx, row.ID, syncer.ExportOpts{})
	if err != nil || outgoing == nil {
		t.Fatal("无法导出远端实例", err)
	}
	for _, private := range []string{"private-log", request, "runtime_status", "local_service_id", "recovery", "file_path"} {
		if bytes.Contains(outgoing.Payload, []byte(private)) {
			t.Fatal("携带本机信息", private)
		}
	}
	if result, err := dest.ApplyRemote(ctx, *outgoing, nil, syncer.ApplyOpts{}); err != nil || !result.Applied {
		t.Fatal(result, err)
	}
	if n, err := dest.RestoreSnapshot(ctx, []syncer.ChangeRecord{*outgoing}, syncer.ApplyOpts{}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	got, err := dest.ExportEntity(ctx, row.ID, syncer.ExportOpts{})
	if err != nil || got == nil || !bytes.Equal(got.Payload, outgoing.Payload) || !bytes.Contains(got.Payload, []byte(row.CurrentArtifactSHA256)) {
		t.Fatal("恢复未收敛", err)
	}
	if local, err := b.st.DeliveryReceipt(request); err != nil || local != nil {
		t.Fatal("复制了执行回执", err)
	}
	var copied int
	// 目的库单条只读统计，无并发写入和锁需求。即便缺失父记录，也不允许出现脱离任务的明细。
	if err = b.wb.DB().QueryRow("SELECT count(*) FROM deploy_delivery_slots").Scan(&copied); err != nil || copied != 0 {
		t.Fatal("恢复复制了批次位置", copied, err)
	}
	if packages, err := b.st.ListArtifacts(row.ProjectID); err != nil || len(packages) != 0 {
		t.Fatal("新设备凭空出现了包", err)
	}
	if n, err := b.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("远端写入回环", n, err)
	}
}

// TestPortableDeliveryIdentity 接收 t（*testing.T，独立仓储），无返回值。无效标识不得在预览、恢复、冲突或墓碑入口生效。
// 所有调用串行进行。批量恢复先写入合法行再遇到非法记录，必须由同一事务回滚，不能留下半份实例或出站。
func TestPortableDeliveryIdentity(t *testing.T) {
	f := openFixture(t)
	ctx := t.Context()
	adapter := NewDeploymentSyncV1(f.wb)
	opts := syncer.ApplyOpts{}
	row := DeploymentSyncRow{ID: "instance", ProjectID: "project", HostID: "remote", CurrentRelease: "v1", CreatedAt: time.Now().UTC()}
	good, err := deploymentRecord(row, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{" instance", "instance\n", "old\x00key", "env:" + uuid.NewString()} {
		bad := good
		bad.EntityID = key
		if _, _, _, err := adapter.RestoreComparisonV1(ctx, bad); err == nil {
			t.Fatal("预览接受无效标识", key)
		}
		if n, err := adapter.RestoreSnapshot(ctx, []syncer.ChangeRecord{good, bad}, opts); err == nil || n != 0 {
			t.Fatal("恢复允许混入异常标识", key)
		}
		if rec, err := adapter.ExportEntity(ctx, good.EntityID, syncer.ExportOpts{}); err != nil || rec != nil {
			t.Fatal("恢复失败后仍保留部分写入", err)
		}
		for _, deleted := range []bool{false, true} {
			bad.Deleted = deleted
			if _, err := adapter.ApplyRemote(ctx, bad, nil, opts); err == nil {
				t.Fatal("同步接受无效标识", key, deleted)
			}
			if err := adapter.ResolveConflict(ctx, key, deleted, bad.Payload, opts); err == nil {
				t.Fatal("人工决议接受无效标识", key, deleted)
			}
		}
	}
	for _, field := range []string{"host", "project", "version"} {
		bad := row
		switch field {
		case "host":
			bad.HostID = " remote"
		case "project":
			bad.ProjectID = "p\t1"
		case "version":
			bad.CurrentRelease = "v\u007f1"
		}
		if _, err := deploymentRecord(bad, false); err == nil {
			t.Fatal("导出接受异常元数据", field)
		}
		if err := f.st.SyncUpsertDeployment(bad, false); err == nil {
			t.Fatal("仓储接受异常元数据", field)
		}
		rec := good
		rec.Payload, rec.Hash = syncer.MarshalAndHash(toDeploymentSyncPayload(bad, false))
		if _, err := adapter.ApplyRemote(ctx, rec, nil, opts); err == nil {
			t.Fatal("接收异常元数据", field)
		}
	}
	if n, err := f.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("拒绝异常标识时产生出站", n, err)
	}
}
