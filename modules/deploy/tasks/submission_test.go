// 本场景只使用部署模块自己的仓储和任务管理器，模拟受理后失联、终态落库及进程重启，不访问远端。
package tasks

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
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
	plan, err := req.wavePlan()
	if err != nil {
		t.Fatal(err)
	}
	req.slots, _, err = plan.ReceiptSlots()
	if err != nil {
		t.Fatal(err)
	}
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
	// 整批成功必须由每一项的启动和成功记录共同证明，不能仅凭主任务发出的成功通知。
	if err = st.FinishDelivery(req.RequestID, digest, "success", now); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatal("整批成功缺少单项证据", err)
	}
	for _, slot := range req.slots {
		for _, state := range []string{"started", "success"} {
			slot.State = state
			if err = st.AdvanceDeliverySlot(req.RequestID, digest, slot); err != nil {
				t.Fatal(err)
			}
		}
	}
	candidate.finish("success", "包含本机运行信息的完成说明", "")
	if first.ClearFinished() != 1 {
		t.Fatal("完成现场未清除")
	}
	// 发布改变了当前目标版本，重放必须按用户最初确认的输入读取结果，不能重建目标或触发执行。
	newer := delivery.TargetVersions{"a": now.Add(time.Minute), "b": now}
	snap, err := restarted.StartAuthorized(t.Context(), req, newer)
	if err != nil || snap == nil || !snap.ReceiptOnly || !snap.Replayed || snap.Status != "success" || snap.FinishedAt == nil ||
		!reflect.DeepEqual(snap.BatchProgress, [][]string{{"success"}, {"success"}}) || snap.Summary == candidate.summary || len(snap.Logs) != 0 || len(snap.DeploymentIDs) != 0 {
		t.Fatalf("重启后未取得最小终态回执 %v %v", snap, err)
	}
	if err = st.FinishDelivery(req.RequestID, digest, "error", now); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatalf("重复终态覆盖原结果 %v", err)
	}
	if snap, err = first.Get(req.RequestID, true); err != nil || snap == nil || snap.Status != "success" {
		t.Fatalf("按原号读取回执失败 %v %v", snap, err)
	}
}

// TestExecutionStatus 接收 t（测试上下文），无返回值。发布与回滚不得凭空流水、异实例或缺失目标机收尾确认成功。
func TestExecutionStatus(t *testing.T) {
	fault := errors.New("未收到应答")
	for _, sample := range []struct {
		release *deploymodel.Release
		err     error
		want    string
	}{
		{nil, nil, "unverified"},
		{nil, fault, "failed"},
		{&deploymodel.Release{DeploymentID: "other", Status: "success"}, nil, "unverified"},
		{&deploymodel.Release{DeploymentID: "d", Status: "success"}, nil, "success"},
		{&deploymodel.Release{DeploymentID: "d", Status: "success"}, fault, "unverified"},
		{&deploymodel.Release{DeploymentID: "d", Status: "failed"}, fault, "failed"},
		{&deploymodel.Release{DeploymentID: "d", Status: "unverified"}, fault, "unverified"},
	} {
		if got := executionStatus("d", sample.release, sample.err); got != sample.want {
			t.Fatalf("发布结论 %s，预期 %s", got, sample.want)
		}
	}
}

// TestSingleUnverifiedReceipt 接收 t（测试上下文），无返回值。模拟执行已结束但目标机收尾失联。
// 保留结束时间与原号防重，不能在广播前或重启后把它误认为仍在执行、已失败或已成功。
func TestSingleUnverifiedReceipt(t *testing.T) {
	st := deploytest.Open(t)
	m := NewDeployManager(st, nil)
	for _, action := range []string{"deploy", "rollback", "config_sync"} {
		req := DeployTaskRequest{Kind: "single", RequestID: uuid.NewString(), DeploymentID: "d", Action: action}
		if action == "rollback" {
			req.Mode, req.Action = "rollback", ""
		}
		var err error
		req.digest, err = req.inputDigest()
		if err != nil {
			t.Fatal(err)
		}
		job := &deployTask{id: req.RequestID, kind: "single", action: action, startedAt: time.Now(), status: "running"}
		if prior, err := m.admit(req, job); err != nil || prior != nil {
			t.Fatal(prior, err)
		}
		// 模拟先提交终态、尚未更新内存的窗口。数据库写入使用仓储条件更新，不持有任务锁。
		if err = st.FinishDelivery(job.id, req.digest, "unverified", time.Now()); err != nil {
			t.Fatal(err)
		}
		snap, err := m.Receipt(job.id)
		if err != nil || snap == nil || snap.Status != "unverified" || snap.FinishedAt == nil || len(snap.BatchProgress) != 0 {
			t.Fatal(snap, err)
		}
		restarted := NewDeployManager(st, nil)
		got, err := restarted.Start(req)
		if err != nil || got == nil || !got.Replayed || !got.ReceiptOnly || got.Status != "unverified" || got.FinishedAt == nil || len(restarted.List(false)) != 0 {
			t.Fatal("失联后恢复了执行权", got, err)
		}
		if err = st.FinishDelivery(job.id, req.digest, "success", time.Now()); !errors.Is(err, delivery.ErrRequestConflict) {
			t.Fatal("后到请求覆盖已关闭回执", err)
		}
	}
}
