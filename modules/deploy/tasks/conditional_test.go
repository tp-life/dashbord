// 定时受理边界只使用内存会话。通过取消上下文和已结束的窗口覆盖等待，不依赖真实定时器唤醒顺序。
package tasks

import (
	"context"
	"dashbord/modules/deploy/deployer"
	"errors"
	"strings"
	"testing"
	"time"

	"dashbord/modules/deploy/domain/delivery"
)

// TestScheduledSession 接收 t（*testing.T，测试上下文），无返回值。未启用、缺少独立授权、混用参数或重启后沿用旧许可均失败。
func TestScheduledSession(t *testing.T) {
	m := new(DeployManager)
	from := time.Now().UTC().Add(time.Hour)
	req := DeployTaskRequest{Level: delivery.Conditional, Kind: "single", Mode: "deploy", Action: "deploy", DeploymentID: "instance", ArtifactID: "artifact", CIRun: "123", StartAt: &from}
	if _, err := m.scheduleScope(req); err == nil {
		t.Fatal("未启用时签发了计划")
	}
	m.SetAutomaticSession(true)
	defer m.SetAutomaticSession(false)
	session, err := m.scheduleScope(req)
	if err != nil || session == nil {
		t.Fatal("未取得当前会话", err)
	}
	for i := 0; i < 7; i++ {
		bad := req
		switch i {
		case 0:
			bad.Level = delivery.Assisted
		case 1:
			bad.Kind = "batch"
		case 2:
			bad.OverrideConfigs = []string{"config"}
		case 3:
			bad.Incremental = true
		case 4:
			bad.StartAt = nil
		case 5:
			bad.CIRun = ""
		case 6:
			bad.BuildNow = true
		}
		if _, err = m.scheduleScope(bad); err == nil {
			t.Fatal("接受不完整的定时范围", i)
		}
	}
	permit := reviewPermit{session: session, expires: from, plan: delivery.ConditionalPlan{From: from}}
	req.Confirmation = "pending"
	m.reviews = map[string]reviewPermit{req.Confirmation: permit, "human": {}}
	if _, err = m.confirmReview(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("未授权仍可领取", err)
	}
	req.scheduled = &permit
	cancelled, stop := context.WithCancel(session.ctx)
	stop()
	if _, err = m.awaitSchedule(cancelled, req); !errors.Is(err, context.Canceled) {
		t.Fatal("取消后仍等待", err)
	}
	permit.plan.From = time.Now().Add(-2 * delivery.StartWindow)
	if _, err = m.awaitSchedule(session.ctx, req); !errors.Is(err, delivery.ErrAutomationUnavailable) {
		t.Fatal("错过窗口后仍尝试执行", err)
	}
	// 只有首帧还未到达时，旧预览也已属于原会话。单独重开定时发布必须拒绝它，且保留人工许可。
	attempt := m.BeginReview()
	m.SetAutomaticSession(false)
	m.SetAutomaticSession(true)
	if _, err = attempt.Prepare(t.Context(), req); !errors.Is(err, delivery.ErrReviewRequired) {
		t.Fatal("定时预览借用了重新启用的会话", err)
	}
	if session.ctx.Err() == nil || session == m.session || len(m.reviews) != 1 || m.reviews[req.Confirmation].session != nil {
		t.Fatal("启停未撤销旧授权或误删了人工确认")
	}
}

// TestWaitingInstanceReservation 接收 t（*testing.T，测试上下文），无返回值。相交批次漏拦、同号重放被拦或终态继续占用时失败。
func TestWaitingInstanceReservation(t *testing.T) {
	queued := &deployTask{id: "queued", deploymentIDs: []string{"a"}, conditional: true, status: "running"}
	batch := &deployTask{id: "batch", deploymentIDs: []string{"b", "a"}, status: "running"}
	m := &DeployManager{tasks: map[string]*deployTask{"queued": queued}}
	if !m.conflictsWithSchedule(batch) || m.conflictsWithSchedule(queued) {
		t.Fatal("排队期间不能插入其他批次")
	}
	m.tasks = map[string]*deployTask{"batch": batch}
	if !m.conflictsWithSchedule(queued) {
		t.Fatal("定时任务不能插入已受理的批次")
	}
	batch.status = "success"
	if m.conflictsWithSchedule(queued) {
		t.Fatal("终态未释放本机占用")
	}
}

// TestScheduledRequestBinding 接收 t（*testing.T，测试上下文），无返回值。预览号只能用于关联本次请求。
// 确认必须使用派生后的任务号，授权勾选不能影响回执摘要，修改开始时间则必须重新申请。
func TestScheduledRequestBinding(t *testing.T) {
	now := time.Now().UTC()
	from := now.Add(time.Hour)
	req := DeployTaskRequest{RequestID: "preview", Kind: "single", Mode: "deploy", Action: "deploy", Level: delivery.Conditional, DeploymentID: "instance", ArtifactID: "archive", CIRun: "123", StartAt: &from}
	run := delivery.CheckRun{Provider: "github", Run: 123, Workflow: 2, Attempt: 1, Branch: "main", Commit: strings.Repeat("a", 40), Updated: now, Matched: true, BranchHead: true, Revision: strings.Repeat("b", 64)}
	view := DeliveryReview{RequestID: req.RequestID, CI: &run, Targets: []ReviewTarget{{ID: req.DeploymentID, HostID: "host"}}}
	permit := reviewPermit{session: &automaticSession{id: "device", ctx: t.Context()}, ciSnapshot: run, source: deployer.ReviewedSource{ArtifactID: req.ArtifactID, SHA256: strings.Repeat("c", 64), Commit: run.Commit}}
	permit.plan.Environment = delivery.Environment{ID: "env", ProjectID: "project", Name: "测试", Risk: "test"}
	if err := permit.bindSchedule(req, &view); err != nil || view.RequestID == req.RequestID || view.Schedule == nil || !view.Schedule.Until.Equal(from.Add(delivery.StartWindow)) {
		t.Fatal("未绑定正式任务号和时段", err)
	}
	req.RequestID, req.AuthorizeOnce, req.AcknowledgeWarnings = view.RequestID, true, true
	if digest, err := req.inputDigest(); err != nil || digest != permit.input {
		t.Fatal("授权后无法按原号确认", err)
	}
	next := from.Add(time.Minute)
	req.StartAt = &next
	if digest, err := req.inputDigest(); err != nil || digest == permit.input {
		t.Fatal("修改时段未撤销旧确认", err)
	}
}
