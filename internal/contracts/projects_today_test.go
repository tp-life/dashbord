// 宿主联验通过项目页面消息、授权日程能力和通用同步适配器核对任务与时间块，不读取业务私表。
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
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/syncer"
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
	// pending 接收 target（隔离宿主），返回公开能力中属于本任务的待执行块数量，读取失败时终止。
	pending := func(target hubEnv) int {
		t.Helper()
		type page struct{ Items []struct{ Ref string } }
		result, err := broker.Invoke[map[string]string, page](t.Context(), target.app.Broker(), "projects", "schedule.pending_refs.v1", map[string]string{"after": ""})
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
	// reconcile 接收 target（隔离宿主）、want（int，待释放数量）和 late（bool，是否已经启动后才到达）。
	// 无返回值。先确认实际占用，再等待释放，避免漏块也能通过。五秒上限小于一分钟的兜底轮询周期。
	reconcile := func(target hubEnv, want int, late bool) {
		t.Helper()
		if pending(target) != want {
			t.Fatal("核对前的未来占用数量不符", want)
		}
		if late {
			// 手动合入适配器不会经过宿主同步引擎，补发相同的公开刷新通知，不能重启后台掩盖漏唤醒。
			target.app.Bus().Publish(events.Event{Source: "sync", Type: "schedule.changed"})
		} else {
			// 保持后台运行，直到重开与再次排程核对完毕。关闭先于宿主拆卸。
			target.pm.Start()
			t.Cleanup(target.pm.Stop)
		}
		deadline := time.Now().Add(5 * time.Second)
		for pending(target) != 0 {
			if time.Now().After(deadline) {
				t.Fatal("后台未释放未来占用", want, late)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// 先传递来源端尚未释放的时间块。若先启动本机核对，接收端会直接拿到已释放状态，无法验证乱序合入。
	checkTodayArrivalOrder(t, e, project.ID, item.ID, now, reconcile)
	reconcile(e, 2, false)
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
	if pending(e) != 2 {
		t.Fatal("重新安排后未保留两块未来占用")
	}
}

// checkTodayArrivalOrder 接收 t（测试环境）、source（发送宿主）、project、task（稳定标识）、
// now（核对时刻）和 reconcile（接收宿主、预期数量、迟到标记的核对回调），无返回值。只传递同步协议记录，
// 检查两个模块的首次到达顺序及运行中补到的未来块。缺少版本、丢失已开始的块或误删历史时失败。
func checkTodayArrivalOrder(t *testing.T, source hubEnv, project, task string, now time.Time, reconcile func(hubEnv, int, bool)) {
	t.Helper()
	ctx := t.Context()
	opts := syncer.ExportOpts{DeviceID: "sender"}
	clock := syncer.NewClock(opts.DeviceID)
	var tasks, blocks []syncer.ChangeRecord
	// 项目归属先于任务，跨模块通道独立。发送端的账本尚未推送，补上正常日志封装时分配的设备与时钟。
	for _, key := range [][2]string{{"project", project}, {"task", task}} {
		row, err := source.pm.SyncAdapter().ExportEntity(ctx, key[0], key[1], opts)
		if err != nil || row == nil {
			t.Fatal("项目同步记录缺失", key[0], err)
		}
		row.DeviceID, row.HLC, row.At = opts.DeviceID, clock.Next(), time.Now().UTC()
		tasks = append(tasks, *row)
	}
	rows, err := source.sm.SyncAdapter().ExportAll(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.EntityType == "time_block" {
			row.DeviceID, row.HLC, row.At = opts.DeviceID, clock.Next(), time.Now().UTC()
			blocks = append(blocks, row)
		}
	}
	if len(blocks) != 3 {
		t.Fatal("发送端应含三块执行时间")
	}
	// 按绝对起点挑选迟到样本，不假设导出顺序。验收时仍按原身份回读全部三块。
	type projection struct {
		Start   time.Time `json:"start_at"`
		End     time.Time `json:"end_at"`
		Version time.Time `json:"external_version"`
		Status  string    `json:"status"`
	}
	var initial, late []syncer.ChangeRecord
	for _, row := range blocks {
		var block projection
		if err := json.Unmarshal(row.Payload, &block); err != nil {
			t.Fatal(err)
		}
		if block.Start.After(now) && len(late) == 0 {
			late = append(late, row)
		} else {
			initial = append(initial, row)
		}
	}
	for _, first := range []string{"projects", "schedule"} {
		target := newHubEnv(t)
		// 无参时钟返回相同的绝对时刻，不依赖接收端时区。启动前固定，后台退出前不再改写。
		target.sm.SetClock(func() time.Time { return now })
		device := "receiver-" + first
		apply := syncer.ApplyOpts{LocalDeviceID: device, Clock: syncer.NewClock(device), ApplyMode: "auto"}
		// deliver 接收 ad（模块注册的通用适配器）和 records（该通道的首批记录），无返回值。
		// 每份记录均为首次到达，不能用另一个模块的基线替代。推迟合入或出现冲突均不算成功。
		deliver := func(ad syncer.Adapter, records []syncer.ChangeRecord) {
			t.Helper()
			for _, row := range records {
				apply.Clock.Observe(row.HLC)
				result, err := ad.ApplyRemote(ctx, row, nil, apply)
				if err != nil || !result.Applied || result.Deferred || result.Conflict != nil {
					t.Fatal("首次合入失败", first, row.EntityType, err)
				}
			}
		}
		if first == "projects" {
			deliver(target.pm.SyncAdapter(), tasks)
			deliver(target.sm.SyncAdapter(), initial)
			reconcile(target, 1, false)
			// 第一块释放成功证明启动扫描已经读完当前唯一一页。下一块只能由后续信号触发核对。
			deliver(target.sm.SyncAdapter(), late)
			reconcile(target, 1, true)
		} else {
			deliver(target.sm.SyncAdapter(), blocks)
			deliver(target.pm.SyncAdapter(), tasks)
			reconcile(target, 2, false)
		}
		// 仅数未来占用无法区分释放、删除和错误移动。逐项核对同一标识的状态、原时段与来源版本。
		for _, row := range blocks {
			got, err := target.sm.SyncAdapter().ExportEntity(ctx, row.EntityType, row.EntityID, syncer.ExportOpts{})
			var before, after projection
			if err != nil || got == nil || json.Unmarshal(row.Payload, &before) != nil || json.Unmarshal(got.Payload, &after) != nil {
				t.Fatal("时间块历史缺失", first, err)
			}
			// 便携载荷省略默认 planned 状态。只有未来两块可以由默认状态改成已释放。
			if before.Start.After(now) {
				before.Status = "released"
			}
			if before.Version.IsZero() || !before.Version.Equal(after.Version) || !before.Start.Equal(after.Start) ||
				!before.End.Equal(after.End) || before.Status != after.Status {
				t.Fatal("执行时段、来源版本或释放状态不符", first)
			}
		}
	}
}
