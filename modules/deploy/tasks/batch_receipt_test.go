// 批量回执测试仅使用本模块临时数据库和内存执行函数，不访问真实目标。
package tasks

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
)

// TestBatchReceiptPositions 接收 t（测试上下文），无返回值。首发顺序、进程中断、终态冲突与脱敏任一不符合即失败。
func TestBatchReceiptPositions(t *testing.T) {
	st := deploytest.Open(t)
	m := NewDeployManager(st, nil)
	req := DeployTaskRequest{RequestID: uuid.NewString(), Kind: "batch", Action: "deploy", Strategy: "canary",
		DeploymentIDs: []string{"private-a", "private-b", "private-first", "private-last"},
		Rollout:       &delivery.Rollout{CanaryID: "private-first", MaxUnavailable: 2, ObserveSeconds: 5}}
	plan, err := req.wavePlan()
	if err != nil {
		t.Fatal(err)
	}
	slots, positions, err := plan.ReceiptSlots()
	if err != nil {
		t.Fatal(err)
	}
	req.slots = slots
	req.digest, err = req.inputDigest()
	if err != nil {
		t.Fatal(err)
	}
	job := &deployTask{id: req.RequestID, kind: "batch", action: "deploy", startedAt: time.Now(), status: "running"}
	if prior, err := m.admit(req, job); err != nil || prior != nil {
		t.Fatal(prior, err)
	}
	// 接收实例标识、状态和原摘要，返回仓储推进错误。没有独立事务，仓储通过条件更新排斥过期状态。
	advance := func(id, state, digest string) error {
		slot := positions[id]
		slot.State = state
		return st.AdvanceDeliverySlot(req.RequestID, digest, slot)
	}
	for _, err := range []error{
		advance("private-first", "success", req.digest),
		advance("private-first", "started", "wrong"),
		advance("private-b", "started", req.digest),
	} {
		if !errors.Is(err, delivery.ErrRequestConflict) {
			t.Fatal("非法状态被接受", err)
		}
	}
	// 同批第二台先完成，第一台在启动登记后丢失终态。恢复管理器不能按完成顺序重新编号。
	for _, step := range [][2]string{{"private-first", "started"}, {"private-first", "success"}, {"private-b", "started"}, {"private-a", "started"}, {"private-b", "failed"}} {
		if err = advance(step[0], step[1], req.digest); err != nil {
			t.Fatal(err)
		}
	}
	restarted := NewDeployManager(st, nil)
	// 接收预期整批状态和末批状态，无返回值。返回了运行标识、原摘要或丢失已确认的同批结论即失败。
	assertProgress := func(status, last string) {
		t.Helper()
		snap, err := restarted.Receipt(req.RequestID)
		want := [][]string{{"success"}, {"unverified", "failed"}, {last}}
		if err != nil || snap.Status != status || !snap.ReceiptOnly || !reflect.DeepEqual(snap.BatchProgress, want) {
			t.Fatal(snap, err)
		}
		raw, err := json.Marshal(snap)
		if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), req.digest) {
			t.Fatal("泄漏执行输入", err)
		}
	}
	assertProgress("unverified", "queued")
	if err = advance("private-last", "started", req.digest); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatal("失败后仍能放量", err)
	}
	job.finish("error", "本机明细", "")
	assertProgress("error", "skipped")
	if err = advance("private-a", "success", req.digest); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatal("任务关闭后改写位置", err)
	}
}

// TestBatchReceiptWriteFault 接收 t（测试上下文），无返回值。模拟首次登记、执行前或观察后写盘失败。
// 任何登记不完整、未登记就执行、丢失结果后继续放量的情况均失败。
func TestBatchReceiptWriteFault(t *testing.T) {
	st := deploytest.Open(t)
	db := st.Kernel.DB()
	plan, err := delivery.PlanWaves([]string{"first", "last"}, "serial", delivery.Rollout{})
	if err != nil {
		t.Fatal(err)
	}
	slots, positions, err := plan.ReceiptSlots()
	if err != nil {
		t.Fatal(err)
	}
	r := delivery.Receipt{ID: uuid.NewString(), Digest: strings.Repeat("a", 64), Kind: "batch", Action: "deploy", StartedAt: time.Now(), Slots: slots}
	// 接收测试库 DDL，无返回值。调度前串行安装临时故障，不持锁等待协程；无法安装或撤销即终止。
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER reject_slot BEFORE INSERT ON deploy_delivery_slots WHEN NEW.wave=2 BEGIN SELECT RAISE(ABORT,'insert'); END")
	if ok, err := st.ClaimDelivery(r); err == nil || ok {
		t.Fatal("部分位置仍受理成功")
	}
	if got, err := st.DeliveryReceipt(r.ID); err != nil || got != nil {
		t.Fatal("失败受理残留主回执", got, err)
	}
	exec("DROP TRIGGER reject_slot")
	for _, fault := range []string{"started", "success"} {
		if ok, err := st.ClaimDelivery(r); err != nil || !ok {
			t.Fatal(ok, err)
		}
		exec("CREATE TRIGGER reject_state BEFORE UPDATE ON deploy_delivery_slots WHEN NEW.state='" + fault + "' BEGIN SELECT RAISE(ABORT,'update'); END")
		task := &deployTask{id: r.ID, digest: r.Digest, receipts: st, instanceStatus: map[string]DeployInstanceState{}}
		calls := 0
		// 接收实例标识，返回模拟成功。串行计划仅允许第一台进入，调用次数在调度完成后读取。
		deploy := func(id string) waveResult {
			calls++
			if id != "first" {
				t.Error("回执故障后继续放量")
			}
			return waveResult{status: "success"}
		}
		// 接收分批实例标识，返回带真实本机回执的模拟结果，无外部访问。
		run := func(id string) waveResult { return task.runRecorded(t.Context(), positions[id], id, deploy) }
		status, summary := runWaves(t.Context(), plan, run, task.setInstanceState, nil)
		if status != "error" || task.instanceStatus["first"].Status != "unverified" || task.instanceStatus["last"].Status != "skipped" ||
			(fault == "started" && calls != 0) || (fault == "success" && calls != 1) {
			t.Fatal(status, summary, calls)
		}
		task.finish(status, summary, summary)
		exec("DROP TRIGGER reject_state")
		r.ID = uuid.NewString()
	}
}

// TestMissingWaveReceipt 接收 t（*testing.T），无返回值。前批曾全部成功但丢失一个位置时，后续批次不得继续。
// 用独占临时库在两个批次之间模拟损坏，各次条件更新独立提交，无并发写入或需跨步骤持有的事务。
func TestMissingWaveReceipt(t *testing.T) {
	st := deploytest.Open(t)
	plan, err := delivery.PlanWaves([]string{"a", "b", "c"}, "rolling", delivery.Rollout{MaxUnavailable: 2})
	if err != nil {
		t.Fatal(err)
	}
	slots, positions, err := plan.ReceiptSlots()
	if err != nil {
		t.Fatal(err)
	}
	r := delivery.Receipt{ID: uuid.NewString(), Digest: strings.Repeat("b", 64), Kind: "batch", Action: "deploy", StartedAt: time.Now(), Slots: slots}
	if ok, err := st.ClaimDelivery(r); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, id := range []string{"a", "b"} {
		slot := positions[id]
		for _, state := range []string{"started", "success"} {
			slot.State = state
			if err := st.AdvanceDeliverySlot(r.ID, r.Digest, slot); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.Kernel.DB().Exec("DELETE FROM deploy_delivery_slots WHERE request_id=? AND wave=1 AND position=2", r.ID); err != nil {
		t.Fatal(err)
	}
	next := positions["c"]
	next.State = "started"
	if err := st.AdvanceDeliverySlot(r.ID, r.Digest, next); !errors.Is(err, delivery.ErrRequestConflict) {
		t.Fatal("前批缺少回执仍启动后批", err)
	}
}
