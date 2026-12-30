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
