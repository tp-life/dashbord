// 本场景只使用部署模块自己的仓储和任务管理器，模拟受理后失联、终态落库及进程重启，不访问远端。
package tasks

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
)

// TestDeliveryReceiptSurvivesRestart 接收 t（*testing.T，测试上下文），无返回值。回执丢失、重复授权或历史泄露时报告失败。
// 通过真实的迁移库共享两份独立内存现场，直接控制首次受理和终态提交的先后，不依赖网络、定时等待或真实进程退出。
func TestDeliveryReceiptSurvivesRestart(t *testing.T) {
	st := deploytest.Open(t)
	first := NewDeployManager(st, nil)
	restarted := NewDeployManager(st, nil)
	now := time.Now().UTC()
	req := DeployTaskRequest{
		RequestID: uuid.NewString(), Kind: "batch", ProjectID: "project", DeploymentIDs: []string{"a", "b"},
		Action: "deploy", Strategy: "rolling", ExpectedVersions: delivery.TargetVersions{"a": now, "b": now},
		Notes: "仅存在于提交请求的说明",
	}
	digest, err := req.inputDigest()
	if err != nil {
		t.Fatal(err)
	}
	req.digest = digest
	candidate := &deployTask{id: req.RequestID, kind: req.Kind, action: req.Action, startedAt: now, status: "running"}
	if prior, err := first.admit(req, candidate); prior != nil || err != nil {
		t.Fatalf("首次受理失败 %v %v", prior, err)
	}
	// 第二个管理器模拟已经通过预检的竞争提交。数据库主键必须阻止再次启动，缺少执行现场时只能核实。
	other := &deployTask{id: req.RequestID, kind: req.Kind, action: req.Action, startedAt: now, status: "running"}
	prior, err := restarted.admit(req, other)
	if err != nil || prior == nil || !prior.Replayed || !prior.ReceiptOnly || prior.Status != "unverified" || len(restarted.List(false)) != 0 {
		t.Fatalf("重复受理没有保留待核实状态 %v %v", prior, err)
	}
	changed := req
	changed.DeploymentIDs = []string{"b", "a"}
	if _, err := first.Start(changed); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatalf("顺序变化仍被接受 %v", err)
	}
	candidate.finish("success", "包含本机运行信息的完成说明", "")
	if first.ClearFinished() != 1 {
		t.Fatal("完成现场未清除")
	}
	// 发布改变了当前目标版本，重放必须按用户最初确认的输入读取结果，不能重建目标或触发执行。
	newer := delivery.TargetVersions{"a": now.Add(time.Minute), "b": now}
	snap, err := restarted.StartAuthorized(t.Context(), req, newer)
	if err != nil || snap == nil || !snap.ReceiptOnly || !snap.Replayed || snap.Status != "success" || snap.FinishedAt == nil ||
		snap.Summary == candidate.summary || len(snap.Logs) != 0 || len(snap.DeploymentIDs) != 0 {
		t.Fatalf("重启后未取得最小终态回执 %v %v", snap, err)
	}
	if err = st.FinishDelivery(req.RequestID, digest, "error", now); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatalf("重复终态覆盖原结果 %v", err)
	}
	if snap, err = first.Get(req.RequestID, true); err != nil || snap == nil || snap.Status != "success" {
		t.Fatalf("按原号读取回执失败 %v %v", snap, err)
	}
}
