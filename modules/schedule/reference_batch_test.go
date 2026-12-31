// 只依赖日程自身的数据库与认证消息，验证同一批次在重试、过期和来源隔离条件下的占用。
package schedule

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"dashbord/modules/schedule/domain"
	"github.com/tp-life/workbench/broker"
)

// TestReferenceEditLifecycle 接收 t（*testing.T，独立日程库），无返回值。按实际页面接口验证关联块的
// 冲突处理、拆分回滚及复制。越过占用、从已释放的块复制、写入一半或丢失来源版本均失败。
func TestReferenceEditLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.FixedZone("东八区", 8*3600))
	m, h, _ := newTestModule(t, now)
	start := now.Add(time.Hour)
	version := now.Add(-time.Nanosecond)
	original, err := m.st.CreateTimeBlock(TimeBlock{
		Title: "分段执行", PlanDate: now.Format(time.DateOnly), StartAt: start, EndAt: start.Add(time.Hour), Busy: true,
		ExternalSource: "fixture", ExternalRef: "work", ExternalVersion: &version, ExternalBatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/schedule/time-blocks/" + original.ID
	// post 接收 route（string，日程本地路径）、body（any，请求）及 want（int，预期状态码）。
	// 返回响应字节，状态不符时终止。通过公开入口检查错误分支不会成功写入。
	post := func(route string, body any, want int) []byte {
		t.Helper()
		rec := doJSON(t, h, http.MethodPost, route, body)
		if rec.Code != want {
			t.Fatalf("%s 返回 %d，预期 %d", route, rec.Code, want)
		}
		return rec.Body.Bytes()
	}
	// 过期请求选择的时间本身有效，必须由版本检查拒绝，不能把普通的空档冲突误当成版本保护。
	stale := original.UpdatedAt.Add(-time.Nanosecond)
	post(path+"/duplicate", map[string]any{"expected_updated_at": stale}, http.StatusConflict)
	post(path+"/split", map[string]any{"expected_updated_at": stale, "gap_minutes": 10}, http.StatusConflict)
	post(path+"/duplicate", map[string]any{"start_at": start}, http.StatusConflict)
	// 副本在上午十一点占满最后一小时，后续冲突提案即使生成在复制前，采纳时也不能覆盖它。
	taken := start.Add(2 * time.Hour)
	post(path+"/duplicate", map[string]any{"expected_updated_at": original.UpdatedAt, "start_at": taken}, http.StatusOK)
	var result struct{ Moved, Skipped []json.RawMessage }
	body := post("/schedule/scheduling/conflict-apply", map[string]any{"moves": []map[string]any{{
		"block_id": original.ID, "new_start": taken, "new_end": taken.Add(time.Hour),
	}}}, http.StatusOK)
	if json.Unmarshal(body, &result) != nil || len(result.Moved) != 0 || len(result.Skipped) != 1 {
		t.Fatal("冲突调整覆盖了已占用的时段")
	}
	// 只在本测试库拒绝新标识。原行缩短后第二段必然失败，事务回滚应保留完整的一小时。
	if _, err = m.st.db().Exec(`CREATE TRIGGER reject_new_slot BEFORE INSERT ON schedule_time_blocks
 WHEN NOT EXISTS (SELECT 1 FROM schedule_time_blocks WHERE id=NEW.id)
 BEGIN SELECT RAISE(ABORT, '拒绝第二段'); END`); err != nil {
		t.Fatal(err)
	}
	split := map[string]int{"gap_minutes": 10}
	post(path+"/split", split, http.StatusConflict)
	if _, err = m.st.db().Exec("DROP TRIGGER reject_new_slot"); err != nil {
		t.Fatal(err)
	}
	kept, err := m.st.GetTimeBlock(original.ID)
	if err != nil || !kept.StartAt.Equal(start) || !kept.EndAt.Equal(original.EndAt) || !kept.UpdatedAt.Equal(original.UpdatedAt) {
		t.Fatal("拆分失败未回滚原时间块", err)
	}
	post(path+"/split", split, http.StatusOK)
	blocks, err := m.st.ListTimeBlocksByDate(original.PlanDate)
	if err != nil || len(blocks) != 3 || !blocks[0].EndAt.Equal(start.Add(30*time.Minute)) ||
		!blocks[1].StartAt.Equal(start.Add(40*time.Minute)) || !blocks[1].EndAt.Equal(original.EndAt) || !blocks[2].StartAt.Equal(taken) {
		t.Fatal("拆分或复制后的时段不符", err)
	}
	for _, block := range blocks {
		if block.ExternalRef != original.ExternalRef || block.ExternalSource != original.ExternalSource || !sameTime(block.ExternalVersion, &version) {
			t.Fatal("编辑覆盖了来源或确认版本")
		}
		if (block.ID == original.ID && block.ExternalBatchSize != 1) || (block.ID != original.ID && block.ExternalBatchSize != 0) {
			t.Fatal("原始批次数量只应留在原块上")
		}
	}
	release := doJSON(t, h, http.MethodPut, path, map[string]any{"status": "released"})
	if release.Code != http.StatusOK {
		t.Fatal("原块未释放", release.Code)
	}
	post(path+"/duplicate", map[string]any{"start_at": start.Add(5 * time.Hour)}, http.StatusConflict)
	post(path+"/split", split, http.StatusConflict)
	// 原块已经释放。即使固定测试时钟使释放前后的行版本相等，也不能让移除操作清掉历史。
	// remove 接收 b（TimeBlock，目标块）和 at（time.Time，页面所见版本），返回保留纳秒的请求路径，无错误。
	remove := func(b TimeBlock, at time.Time) string {
		return "/schedule/time-blocks/" + b.ID + "?expected_updated_at=" + url.QueryEscape(at.Format(time.RFC3339Nano))
	}
	if r := doJSON(t, h, http.MethodDelete, remove(blocks[0], blocks[0].UpdatedAt), nil); r.Code != http.StatusConflict {
		t.Fatal("已释放的块不应被旧页面删除", r.Code)
	}
	child := blocks[1]
	for _, target := range []string{"/schedule/time-blocks/" + child.ID, remove(child, child.UpdatedAt.Add(-time.Nanosecond))} {
		if r := doJSON(t, h, http.MethodDelete, target, nil); r.Code != http.StatusConflict {
			t.Fatal("缺失或过期的关联版本不能删除时间块", r.Code)
		}
	}
	if r := doJSON(t, h, http.MethodDelete, remove(child, child.UpdatedAt), nil); r.Code != http.StatusOK {
		t.Fatal("当前版本应可移除", r.Code)
	}
	if left, err := m.st.ListTimeBlocksByDate(original.PlanDate); err != nil || len(left) != 2 ||
		left[0].ID != original.ID || left[0].Status != "released" || left[1].ID != blocks[2].ID {
		t.Fatal("移除误伤历史或其他副本", err)
	}
}

// TestReferenceLateCommit 接收 t（*testing.T），无返回值。确认通过后先发生来源结束、再写入时间块。
// 固定日程时钟，分别模拟创建时间晚于结束以及重开后创建时钟落后，检查只释放旧来源的原版本。
func TestReferenceLateCommit(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.FixedZone("东八区", 8*3600))
	m, _, _ := newTestModule(t, now)
	caller := broker.BuiltinCaller("fixture")
	ended := now.Add(-time.Minute)
	original := ended.Add(-time.Nanosecond)
	reopened := ended.Add(time.Nanosecond)
	start := now.Add(2 * time.Hour)
	// message 接收协议值（any），返回编码后的 JSON 字节。错误直接结束用例，避免误测空消息。
	message := func(value any) json.RawMessage {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	// book 接收来源版本（time.Time），返回真实写入的时间块。预览和确认各执行一次，任一失败即停止。
	book := func(version time.Time) *TimeBlock {
		t.Helper()
		input := batchRequest{Ref: "task", Title: "核对来源版本", Minutes: 30}
		preview, err := m.arrangeBatch(t.Context(), caller, message(input), false)
		if err != nil || len(preview.Existing) != 0 {
			t.Fatal("预览发现意外占用", err)
		}
		input.SourceVersion, input.Operation = &version, preview.Operation
		input.Selected = []domain.Interval{{Start: start, End: start.Add(30 * time.Minute)}}
		saved, err := m.arrangeBatch(t.Context(), caller, message(input), true)
		if err != nil || !saved.Saved || len(saved.Existing) != 1 {
			t.Fatal("未能建立独立时间块", err)
		}
		// 原版本可安全补发回执。同一操作号配上另一个任务版本不能复用原占用，也不能替换来源版本。
		if receipt, err := m.arrangeBatch(t.Context(), caller, message(input), true); err != nil || !receipt.Saved {
			t.Fatal("原版本重试失败", err)
		}
		changed := version.Add(time.Second)
		input.SourceVersion = &changed
		if receipt, err := m.arrangeBatch(t.Context(), caller, message(input), true); err == nil || receipt.Saved {
			t.Fatal("另一版本复用了旧回执")
		}
		got, err := m.st.GetTimeBlock(saved.Existing[0].ID)
		if err != nil || !sameTime(got.ExternalVersion, &version) {
			t.Fatal("原始来源版本未保留", err)
		}
		return got
	}
	// release 接收 b（*TimeBlock）、updated（所见块版本）、want（预期释放数），无返回值。重复与迟到回执必须命中零行。
	release := func(b *TimeBlock, updated time.Time, want int) {
		t.Helper()
		raw := message(map[string]any{"items": []map[string]any{{
			"id": b.ID, "ref": b.ExternalRef, "updated_at": updated, "version": ended, "ended": ended,
		}}})
		reply, err := m.releaseReferenceBlocks(t.Context(), caller, raw)
		if err != nil || reply.(map[string]int)["released"] != want {
			t.Fatal("释放结果不符", reply, err)
		}
	}
	old := book(original)
	if !old.CreatedAt.After(ended) {
		t.Fatal("样本没有覆盖结束后才提交的情况")
	}
	release(old, old.UpdatedAt.Add(-time.Second), 0)
	release(old, old.UpdatedAt, 1)
	release(old, old.UpdatedAt, 0)

	// 模拟日程端时钟落后。即使新建时间早于旧结束时刻，也不能释放来源重开后确认的新块。
	// 测试没有后台协程，切换时钟前所有事务已结束。
	m.SetClock(func() time.Time { return ended.Add(-time.Minute) })
	fresh := book(reopened)
	if !fresh.CreatedAt.Before(ended) || fresh.ID == old.ID {
		t.Fatal("重开样本没有生成独立的新安排")
	}
	release(fresh, fresh.UpdatedAt, 0)
}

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
	// 彻底删除后，按连续标识检测下一块已无依据。原首块仍须记住首次确认数量并拒绝截短回执。
	for _, slot := range saved.Existing {
		if slot.Start.Equal(second) {
			if err := m.st.DeleteTimeBlock(slot.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := m.st.ListAllTimeBlocksForSync()
	if err != nil || len(rows) != 1 || rows[0].ExternalBatchSize != 2 {
		t.Fatal("删除末块后原批次数量丢失", err)
	}
	if reply, err := m.arrangeBatch(t.Context(), caller, message(req), true); err == nil || reply.Saved {
		t.Fatal("永久删除末块后误认截短重试")
	}
}
