// 项目侧用本模块的真实任务仓储和本地协议清单验证来源与结束版本，不引入日程实现。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// TestTodayFinishedDuringConfirmation 接收 t（*testing.T），无返回值。用独立能力处理器在收到确认后推进任务状态，
// 不依赖计时或另一模块的实现。锁住连接、漏送来源版本、重复提交或误报成功都会失败。
func TestTodayFinishedDuringConfirmation(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	// 单连接可揭示跨能力调用仍持有事务的问题。任务更新在处理器内顺序提交，避免依赖协程调度。
	wb.DB().SetMaxOpenConns(1)
	p, err := st.CreateProject(Project{Name: "交错排程"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "先完成", Status: TaskTodo, RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 测试总线允许内置能力，关闭受限模式。两个回调只返回固定开关，不接触用户配置。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	start := time.Now().UTC().Add(time.Hour)
	slot := todaySlot{Start: start, End: start.Add(30 * time.Minute)}
	calls := 0
	// confirm 接收上下文、认证身份及 JSON 消息，返回已提交的有效回执或仓储错误。
	// 回调只改变来源任务，不自行唤醒核对线程，便于区分处理器是否真的安排了后续检查。
	confirm := func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
		calls++
		var req todayRequest
		if json.Unmarshal(raw, &req) != nil || caller.ID != m.ID() || req.Ref != task.ID ||
			req.SourceVersion == nil || !req.SourceVersion.Equal(task.UpdatedAt) {
			t.Fatal("确认未携带读取时的任务版本")
		}
		edit := *task
		edit.Status = TaskDone
		if _, err := st.UpdateTask(task.ID, edit); err != nil {
			return nil, err
		}
		return todayReply{Ref: task.ID, Date: start.Format(time.DateOnly), Operation: req.Operation,
			Saved: true, Existing: []todaySlot{slot}}, nil
	}
	if err = m.Broker.Provide("schedule", module.CapabilitySpec{ID: todayConfirm, Visibility: "compiled_only", Effect: "write"}, confirm); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"project_id": p.ID, "expected_updated_at": task.UpdatedAt, "operation": "preview", "selected": []todaySlot{slot}}
	path := "tasks/" + task.ID + "/today"
	got := aiPost(t, m, path, body)
	if got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "安排已写入") || len(m.scheduleWake) == 0 {
		t.Fatal("旧确认回执未触发核对", got.Code, got.Body.String())
	}
	if retry := aiPost(t, m, path, body); retry.Code != http.StatusConflict || calls != 1 {
		t.Fatal("旧版本重试再次提交了安排", retry.Code, calls)
	}
}

// TestTodayReleaseAfterRestore 接收 t（*testing.T），无返回值。验证同秒结束的任务经过快照后
// 仍能提供精确的结束时间，另一任务的时钟异常不应阻塞整页。截断、漏页或误释放时失败。
func TestTodayReleaseAfterRestore(t *testing.T) {
	ctx := t.Context()
	_, source := openTestProjectsStore(t)
	p, err := source.CreateProject(Project{Name: "异地安排"})
	if err != nil {
		t.Fatal(err)
	}
	// 同一秒内先确认再结束。用固定时间和远端静默写入构造样本，避免依赖机器速度和系统时间粒度。
	ended := time.Date(2024, 12, 8, 8, 10, 11, 987654321, time.FixedZone("东八区", 8*3600))
	booked := ended.Add(-time.Nanosecond)
	ahead := time.Now().UTC().Add(24 * time.Hour)
	for i, sample := range []struct {
		id string
		at time.Time
	}{{"ready", ended}, {"skewed", ahead}} {
		task := Task{ID: sample.id, ProjectID: p.ID, Number: i + 1,
			Title: "跨端核对", Status: TaskDone, CreatedAt: booked.Add(-time.Hour), DoneAt: &sample.at}
		if _, err := source.SyncUpsertTask(task); err != nil {
			t.Fatal(err)
		}
	}
	adapter := NewProjectsAdapter(source)
	one, err := adapter.ExportEntity(ctx, "task", "ready", syncer.ExportOpts{})
	if err != nil || one == nil {
		t.Fatal("单项导出失败", err)
	}
	all, err := adapter.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wb, dest := openTestProjectsStore(t)
	restore := NewProjectsAdapter(dest)
	if _, err = restore.RestoreSnapshot(ctx, all, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	got, err := restore.ExportEntity(ctx, "task", "ready", syncer.ExportOpts{})
	if err != nil || got == nil || got.Hash != one.Hash {
		t.Fatal("恢复前后任务摘要不一致", err)
	}
	m := NewWithStore(dest)
	// 内置能力固定启用、受限模式固定关闭。两个布尔回调只提供测试配置，不访问用户设置。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	// pending 接收上下文、调用者和游标消息，返回两页未来占用或解码错误。首条和第三条分别缺少
	// 可信的任务版本和块版本，夹在中间的有效块和下一页都必须被处理。
	pending := func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
		var request struct{ After string }
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		switch request.After {
		case "":
			return map[string]any{"next": "c", "items": []futureSlot{
				{ID: "a", Ref: "skewed", Updated: booked},
				{ID: "b", Ref: "ready", Updated: booked},
				{ID: "c", Ref: "ready"},
			}}, nil
		case "c":
			return map[string]any{"items": []futureSlot{{ID: "d", Ref: "ready", Updated: booked}}}, nil
		}
		t.Fatal("异常的分页游标", request.After)
		return nil, nil
	}
	var released []string
	// release 接收上下文、调用者和释放消息。每页只允许一个有效块，返回本次确认数量或解码错误。
	release := func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
		var request struct{ Items []futureSlot }
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		if len(request.Items) != 1 {
			t.Fatal("异常块混入释放清单", len(request.Items))
		}
		item := request.Items[0]
		if !item.Updated.Equal(booked) || !item.Ended.Equal(ended) || item.Version.Before(item.Ended) {
			t.Fatal("跨端回执丢失版本或时间精度", item)
		}
		released = append(released, item.ID)
		return map[string]int{"released": 1}, nil
	}
	if err = m.Broker.Provide("schedule", module.CapabilitySpec{ID: todayPending, Visibility: "compiled_only", Effect: "read"}, pending); err != nil {
		t.Fatal(err)
	}
	if err = m.Broker.Provide("schedule", module.CapabilitySpec{ID: todayRelease, Visibility: "compiled_only", Effect: "write"}, release); err != nil {
		t.Fatal(err)
	}
	m.releaseFinished(ctx)
	if strings.Join(released, ",") != "b,d" {
		t.Fatal("有效占用未按页释放", released)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("恢复或只读核对重复登记了任务", n, err)
	}
}

// TestTodayReceiptCoverage 接收 t（*testing.T），无返回值。回执可以包含原有占用，但必须完整覆盖本次选择。
// 同一瞬间的其他时区表达应匹配。时段缺失、时长不符或重复选择被当作完整确认时失败。
func TestTodayReceiptCoverage(t *testing.T) {
	start := time.Date(2027, 1, 7, 9, 0, 0, 0, time.FixedZone("东八区", 8*3600))
	first := todaySlot{Start: start, End: start.Add(30 * time.Minute)}
	second := todaySlot{Start: start.Add(time.Hour), End: start.Add(90 * time.Minute)}
	reply := todayReply{Existing: []todaySlot{second, {Start: first.Start.UTC(), End: first.End.UTC()}}}
	if !reply.covers([]todaySlot{first}) || !reply.covers([]todaySlot{first, second}) {
		t.Fatal("乱序或跨时区回执未匹配")
	}
	if reply.covers([]todaySlot{first, first}) || reply.covers([]todaySlot{{Start: first.Start, End: second.End}}) {
		t.Fatal("重复选择或不等长时段被确认")
	}
	reply.Existing = []todaySlot{first, first}
	if reply.covers([]todaySlot{first, second}) {
		t.Fatal("缺失的第二块被同数量回执掩盖")
	}
}

// TestPromotedTaskPlanning 接收 t（隔离数据库），无返回值。来源重复、旧表单丢失约束或重开后仍释放时终止。
func TestPromotedTaskPlanning(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "升级"})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{Title: "验证升级", ProjectID: p.ID, Work: &board.Work{Timing: &board.Timing{Minutes: 90, Earliest: "2026-12-08T09:00:00+08:00"}}}
	saved, created, err := st.promoteTodo(task, "source")
	if err != nil || !created {
		t.Fatal(err)
	}
	again, created, err := st.promoteTodo(task, "source")
	if err != nil || created || again.ID != saved.ID || again.details().SourceTodo != "source" {
		t.Fatal(again, err)
	}
	saved.Status = TaskDone
	saved.Work = &board.Work{Estimate: 3, SourceTodo: "伪造"}
	done, err := st.UpdateTask(saved.ID, *saved)
	if err != nil || done.details().SourceTodo != "source" || done.details().Timing == nil || done.details().Timing.Earliest != "2026-12-08T01:00:00Z" {
		t.Fatal(done, err)
	}
	if _, _, err = st.promoteTodo(task, "source"); err == nil {
		t.Fatal("修改后不能把原待办当作刚刚成功转入")
	}
	slots := []futureSlot{{ID: "one", Ref: saved.ID, Updated: time.Now().UTC()}, {ID: "two", Ref: "missing"}}
	finished, err := st.finishedSlots(t.Context(), slots)
	if err != nil || len(finished) != 1 || !finished[0].Version.Equal(done.UpdatedAt) || !finished[0].Ended.Equal(*done.DoneAt) {
		t.Fatal(finished, err)
	}
	done.Status = TaskTodo
	done.Work = &board.Work{Timing: &board.Timing{}}
	reopened, err := st.UpdateTask(saved.ID, *done)
	if err != nil || reopened.details().Timing != nil || !reopened.Schedulable {
		t.Fatal(reopened, err)
	}
	if after, err := st.finishedSlots(t.Context(), slots); err != nil || len(after) != 0 {
		t.Fatal(after, err)
	}
}
