// 只依赖日程自身的数据库与认证消息，验证同一批次在重试、过期和来源隔离条件下的占用。
package schedule

import (
	"encoding/json"
	"testing"
	"time"

	"dashbord/modules/schedule/domain"
	"github.com/tp-life/workbench/broker"
)

// TestReferenceBatchLifecycle 接收 t（临时数据库测试环境），无返回值。重复创建、误释放历史或重开复用旧块时失败。
func TestReferenceBatchLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	m, _, _ := newTestModule(t, now)
	caller := broker.BuiltinCaller("fixture")
	// message 接收任意协议对象，返回消息字节，编码异常终止用例。
	message := func(value any) json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	req := batchRequest{Ref: "task", Minutes: 90, Title: "准备交付"}
	preview, err := m.arrangeBatch(t.Context(), caller, message(req), false)
	if err != nil || len(preview.Free) == 0 || len(preview.Suggested) != 0 {
		t.Fatal(preview, err)
	}
	req.Operation = preview.Operation
	first := now.Add(time.Hour)
	second := first.Add(time.Hour)
	req.Selected = []domain.Interval{{Start: second, End: second.Add(30 * time.Minute)}, {Start: first, End: first.Add(30 * time.Minute)}}
	saved, err := m.arrangeBatch(t.Context(), caller, message(req), true)
	if err != nil || !saved.Saved || len(saved.Existing) != 2 || saved.Remaining != 30 {
		t.Fatal(saved, err)
	}
	again, err := m.arrangeBatch(t.Context(), caller, message(req), true)
	if err != nil || !again.Saved || len(again.Existing) != 2 {
		t.Fatal(again, err)
	}
	// 完成时第一块已经开始。重复投递只释放第二块，来自其他来源的同名任务没有释放权限。
	ended := first.Add(10 * time.Minute)
	// 替换时钟的无参回调只返回本次结束时刻，无错误。
	m.SetClock(func() time.Time { return ended })
	items := []map[string]any{}
	for _, slot := range saved.Existing {
		items = append(items, map[string]any{"id": slot.ID, "ref": req.Ref, "version": ended, "ended": ended, "updated_at": now})
	}
	body := message(map[string]any{"items": items})
	for i, want := range []int{0, 1, 0} {
		source := caller
		if i == 0 {
			source = broker.BuiltinCaller("other")
		}
		result, err := m.releaseReferenceBlocks(t.Context(), source, body)
		if err != nil || result.(map[string]int)["released"] != want {
			t.Fatal(result, err)
		}
	}
	reopened, err := m.arrangeBatch(t.Context(), caller, message(req), false)
	if err != nil || len(reopened.Existing) != 1 || !reopened.Existing[0].Start.Equal(first) || reopened.Operation == req.Operation {
		t.Fatal(reopened, err)
	}
	if _, err = m.arrangeBatch(t.Context(), caller, message(req), true); err == nil {
		t.Fatal("旧确认不能重新创建已释放块")
	}
	// 原请求故意倒序提交，最早的一块在归一化后对应序号零。末块已释放也不能让截短的旧确认成功。
	req.Selected = []domain.Interval{{Start: first, End: first.Add(30 * time.Minute)}}
	if reply, err := m.arrangeBatch(t.Context(), caller, message(req), true); err == nil || reply.Saved {
		t.Fatal("释放末块后误认截短重试")
	}
}
