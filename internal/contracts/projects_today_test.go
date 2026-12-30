// 宿主联验只使用项目页面消息和授权的日程能力，不引用业务包或读取各模块的存储。
package contracts_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
)

// TestProjectTimelineAndToday 接收 t（*testing.T，隔离宿主），无返回值。
// 甘特图不得移动执行时间块，结束只能释放未来占用，重开要重新安排。任一消息缺项、冲突误写或重复创建均失败。
func TestProjectTimelineAndToday(t *testing.T) {
	e := newHubEnv(t)
	// 项目完成时刻来自真实时钟。把临时日程的规划日固定在本次运行的当地 08:00，
	// 再推进至 09:15，让第一块已开始、另两块仍在未来，避免依赖执行机器的工作时段和时区。
	now := time.Now().UTC().Truncate(time.Minute)
	base := now.Add(-75 * time.Minute)
	offset := (8*60-base.Hour()*60-base.Minute()+36*60)%(24*60) - 12*60
	e.sm.Loc = time.FixedZone("排程联验", offset*60)
	// 无参时钟返回预览时刻，不读取宿主配置或产生错误。启动后台核对前完成时钟切换。
	e.sm.SetClock(func() time.Time { return base })

	// call 接收 method、path（请求方法和项目路径）、in（消息）、want（预期状态码）、out（可选结果指针）。
	// 无返回值。经宿主路由解码，不用模块内部测试工具，不打印任务正文、令牌或已有时间段。
	call := func(method, path string, in any, want int, out any) {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/projects-hub/"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s 得到 %d，期望 %d", method, path, w.Code, want)
		}
		if strings.HasSuffix(path, "/today") && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("空档或确认回执允许缓存")
		}
		if out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s 响应格式错误", path)
		}
	}

	// 本地协议投影只保留版本、计划和执行区间，不要求两端共享实现类型。
	type slot struct {
		Start time.Time `json:"start"`
		End   time.Time `json:"end"`
	}
	type day struct {
		Operation string
		Existing  []slot
		Remaining int
		Saved     bool
	}
	type task struct {
		ID      string
		Updated time.Time `json:"updated_at"`
		Due     time.Time `json:"due_at"`
		Work    struct {
			Span   *struct{ Start, End string } `json:"plan_span"`
			Timing struct{ Minutes int }
		}
	}
	var project struct{ ID string }
	call("POST", "empty", map[string]string{"name": "日程联验", "operation_id": uuid.NewString()}, 201, &project)
	due := base.Add(30 * time.Hour)
	var item task
	call("POST", project.ID+"/tasks", map[string]any{
		"title": "分批执行", "operation_id": uuid.NewString(), "work": map[string]any{"timing": map[string]int{"minutes": 90}},
		"status": "todo", "due_at": due, "remind_minutes": 15,
	}, 200, &item)
	path := "tasks/" + item.ID
	preview := map[string]any{"project_id": project.ID, "expected_updated_at": item.Updated}
	var initial day
	call("POST", path+"/today", preview, 200, &initial)
	if initial.Operation == "" || initial.Remaining != 90 || initial.Saved || len(initial.Existing) != 0 {
		t.Fatal("初次预览占用时间或估时错误")
	}
	var selected []slot
	for _, hours := range []int{1, 2, 6} {
		start := base.Add(time.Duration(hours) * time.Hour)
		selected = append(selected, slot{start, start.Add(30 * time.Minute)})
	}
	booking := map[string]any{"project_id": project.ID, "expected_updated_at": item.Updated, "operation": initial.Operation,
		"selected": []slot{selected[2], selected[0], selected[1]}}
	// checkDay 接收 req（预览或确认消息）和 saved（是否要求确认），无返回值。
	// 逐项比较绝对时刻和时长，防止数量相同但某块移位。重试和改期后顺序也须一致。
	checkDay := func(req any, saved bool) {
		t.Helper()
		var reply day
		call("POST", path+"/today", req, 200, &reply)
		if reply.Saved != saved || len(reply.Existing) != 3 || reply.Remaining != 0 {
			t.Fatal("安排数量、执行结果或剩余估时异常")
		}
		for i, block := range reply.Existing {
			if !block.Start.Equal(selected[i].Start) || !block.End.Equal(selected[i].End) {
				t.Fatal("执行时间被改变", i)
			}
		}
	}
	checkDay(booking, true)
	checkDay(booking, true)

	// 先预览再审批，读取计划版本后重放旧安排必须被项目端拦截，不能借日程端的相同操作号跳过来源复核。
	chart := project.ID + "/plan/timeline"
	var view struct{ Version string }
	call("GET", chart, nil, 200, &view)
	start := base.AddDate(0, 0, 3).Format(time.DateOnly)
	end := base.AddDate(0, 0, 5).Format(time.DateOnly)
	change := map[string]any{"version": view.Version, "id": item.ID, "span": map[string]string{"start": start, "end": end}}
	var proposal struct{ Token string }
	call("POST", chart, change, 200, &proposal)
	if proposal.Token == "" {
		t.Fatal("改期未生成批准凭据")
	}
	checkDay(preview, false)
	change["confirm"] = proposal.Token
	call("POST", chart, change, 200, nil)
	call("POST", path+"/today", booking, 409, nil)
	var plan struct{ Tasks []task }
	call("GET", project.ID+"/plan", nil, 200, &plan)
	if len(plan.Tasks) != 1 || plan.Tasks[0].ID != item.ID {
		t.Fatal("计划任务缺失")
	}
	updated := plan.Tasks[0]
	span := updated.Work.Span
	if span == nil || span.Start != start || span.End != end || updated.Work.Timing.Minutes != 90 || !updated.Due.Equal(due) {
		t.Fatal("改期未生效或改变了截止、估时")
	}
	preview["expected_updated_at"] = updated.Updated
	checkDay(preview, false)

	// 暂停日程期间仍可完成任务。恢复后启动项目后台核对，不能直接调用另一模块的释放实现。
	if err := e.app.Features().Set("schedule", false); err != nil {
		t.Fatal(err)
	}
	call("POST", path+"/today", preview, 503, nil)
	// changeStatus 接收 row（当前任务投影）、status（目标状态），返回新版任务。冲突或写入失败终止用例。
	changeStatus := func(row task, status string) task {
		t.Helper()
		var result task
		call("PUT", path, map[string]any{"project_id": project.ID, "title": "分批执行", "expected_updated_at": row.Updated,
			"status": status, "due_at": due, "remind_minutes": 15}, 200, &result)
		return result
	}
	done := changeStatus(updated, "done")
	// 无参时钟返回首次执行中途的时刻。启动后保持不变，避免后台读取与测试调整时钟竞争。
	e.sm.SetClock(func() time.Time { return now })
	if err := e.app.Features().Set("schedule", true); err != nil {
		t.Fatal(err)
	}
	// pending 无参数，返回公开能力中属于本任务的待执行块数量，能力缺失或读取失败时终止。
	pending := func() int {
		t.Helper()
		type page struct{ Items []struct{ Ref string } }
		result, err := broker.Invoke[map[string]string, page](t.Context(), e.app.Broker(), "projects", "schedule.pending_refs.v1", map[string]string{"after": ""})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range result.Items {
			if row.Ref == item.ID {
				n++
			}
		}
		return n
	}
	if pending() != 2 {
		t.Fatal("恢复前应保留两块未来占用")
	}
	e.pm.Start()
	defer e.pm.Stop()
	// 后台任务由生命周期启动，按可观测的能力回执等待，不假定调度延迟或自行重发写请求。
	deadline := time.Now().Add(5 * time.Second)
	for pending() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("后台未释放两块未来占用")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reopened := changeStatus(done, "todo")
	preview["expected_updated_at"] = reopened.Updated
	var after day
	call("POST", path+"/today", preview, 200, &after)
	if after.Operation == "" || after.Operation == initial.Operation || after.Remaining != 60 || len(after.Existing) != 1 ||
		!after.Existing[0].Start.Equal(selected[0].Start) || !after.Existing[0].End.Equal(selected[0].End) {
		t.Fatal("重开后已开始的安排丢失或已释放时间块复活")
	}
	// 即使用新版任务提交，截短的旧批次也不能伪装成已完成的安排。只接受新预览后明确选择的两块。
	booking["expected_updated_at"] = reopened.Updated
	booking["selected"] = selected[:1]
	call("POST", path+"/today", booking, 409, nil)
	booking["operation"] = after.Operation
	booking["selected"] = selected[1:]
	checkDay(booking, true)
	checkDay(booking, true)
	if pending() != 2 {
		t.Fatal("重新安排后未保留两块未来占用")
	}
}
