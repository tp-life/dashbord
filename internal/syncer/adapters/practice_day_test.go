// 通过学习模块公开 HTTP 入口写入，模拟两台设备离线安排任务、继续专注及按快照恢复。
package adapters_test

import (
	"bytes"
	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"net/http/httptest"
	"testing"
	"time"
)

// TestPracticeDaySync 接收测试上下文 t，无返回值。任一设备丢失计划、停点、去重时间或出现重复上传时失败。
func TestPracticeDaySync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "day-a", be), newPracticeDevice(t, "day-b", be)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	d := domain.Day{Zone: "UTC", Date: now.Format(time.DateOnly)}
	// request 接收设备和可选命令，返回接口响应。重复提交时使用同一份请求体，模拟回执丢失。
	request := func(dev *testDevice, event *domain.StudyEvent) []byte {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: dev.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method := "GET"
		if event != nil {
			method = "POST"
		}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/study-day?device_zone=Asia%2FShanghai", bytes.NewReader(data)))
		if rec.Code != 200 {
			t.Fatalf("%s 返回 %d %s", method, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	// submit 接收设备与不可变命令，无返回值。两次提交的结果必须逐字相同。
	submit := func(dev *testDevice, e domain.StudyEvent) {
		t.Helper()
		first := request(dev, &e)
		if !bytes.Equal(first, request(dev, &e)) {
			t.Fatal("重试创建了不同事件")
		}
	}
	// exchange 接收有序设备，逐个完成双向同步，无返回值。网络或实体合入错误立即失败。
	exchange := func(devices ...*testDevice) {
		t.Helper()
		for _, dev := range devices {
			if _, err := dev.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// read 接收设备，返回用户可见的计划，解析失败终止当前用例。
	read := func(dev *testDevice) domain.Agenda {
		t.Helper()
		var result struct {
			Agenda domain.Agenda `json:"agenda"`
		}
		if err := json.Unmarshal(request(dev, nil), &result); err != nil {
			t.Fatal(err)
		}
		return result.Agenda
	}
	for i, dev := range []*testDevice{a, b} {
		task := domain.Task{Kind: "manual", Ref: uuid.NewString(), Title: "继续阅读", Minutes: 10, Locked: i == 0}
		submit(dev, domain.StudyEvent{Day: d, ID: uuid.NewString(), Plan: &domain.Plan{Budget: 45, Items: []domain.Task{task}}})
	}
	exchange(a, b, a, b)
	plan := read(a)
	if plan.Day != d || !plan.Merged || plan.Plan == nil || len(plan.Plan.Items) != 2 || read(b).Version != plan.Version {
		t.Fatal("离线计划未合并", plan)
	}
	// 并发合并后的授权先降为手动。用户在甲端重新授权后，乙端完成任务应产生且仅产生一份自动修订。
	if plan.Rules().Mode != "manual" {
		t.Fatal("并发授权未等待重新确认")
	}
	goalID := uuid.NewString()
	goal := domain.Goal{Title: "并发", Subject: "Go", Status: "active", Criteria: "独立实现", Minutes: 20, Nodes: []domain.Node{{ID: "next", Title: "理解关闭", Minutes: 10}}}
	if err := application.ConfirmGoal(ctx, a.st.PracticeStore(), application.GoalEdit{ID: goalID, Operation: goalID, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	// 展示偏好复用原有设置实体，验证与当日授权一起往返，同时不改变其他练习选项。
	cfg := practice.DefaultPracticeSettings()
	cfg.Density = "pro"
	cfg.HideStreak = true
	if err := a.st.PracticeStore().SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	plan.Plan.Parent = plan.Version
	plan.Plan.Dispatch = &domain.Dispatch{Mode: "auto", Goals: map[string]domain.Allocation{goalID: {Priority: 1, Weight: 20, Auto: true}}}
	submit(a, domain.StudyEvent{Day: d, ID: uuid.NewString(), Plan: plan.Plan})
	plan = read(a)
	task := plan.Plan.Items[0]
	id := uuid.NewString()
	submit(a, domain.StudyEvent{Day: d, ID: id, Focus: &domain.Focus{Task: task, Mode: "free", Work: 25, Rest: 5}})
	exchange(a, b)
	start := now.Unix()
	now = now.Add(90 * time.Second)
	note := "第 3 页，回去看锁的范围"
	submit(a, domain.StudyEvent{Day: d, ID: uuid.NewString(), Point: &domain.Checkpoint{Session: id, Note: &note, Spans: []domain.Span{{From: start, To: start + 60}}}})
	submit(b, domain.StudyEvent{Day: d, ID: uuid.NewString(), Point: &domain.Checkpoint{Session: id, Done: true, Spans: []domain.Span{{From: start + 30, To: start + 90}}}})
	exchange(b, a, b, a)
	updated := read(b)
	if updated.Version == plan.Version || len(updated.History) != len(plan.History)+1 || len(updated.Plan.Items) != 3 || updated.Plan.Items[2].Ref != "next" {
		t.Fatal("完成后未按授权补充路线", updated)
	}
	// 自动安排完成后，从另一台设备核对上一版。只读核对没有出站变更，正式确认应产生唯一的新修订。
	// 恢复之前确认的安排，检查修改会保留当前权限以及两端合并后的成绩。
	query := domain.PlanComparison{Day: d, Version: updated.Version, Revision: plan.History[len(plan.History)-1].ID}
	review, err := application.CompareStudyPlan(ctx, a.st.PracticeStore(), query, now)
	if err != nil || len(review.Plan.Items) != 2 || review.Plan.Parent != updated.Version || read(a).Version != updated.Version {
		t.Fatal("核对自动调整时写入或丢失任务", review, err)
	}
	idle, err := a.eng.RunSync(ctx, nil)
	if err != nil || idle.Modules[store.SyncModPractice].Pushed != 0 {
		t.Fatal("只读核对产生出站变更", idle, err)
	}
	submit(a, domain.StudyEvent{Day: d, ID: uuid.NewString(), Plan: &review.Plan})
	exchange(a, b, a, b)
	recovered := read(b)
	if recovered.Version == updated.Version || len(recovered.History) != len(updated.History)+1 || len(recovered.Plan.Items) != 2 {
		t.Fatal("撤销未作为独立修订同步", recovered)
	}
	records, err := newPracticeAdapter(t, a.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "day-c", be)
	if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []*testDevice{a, b, c} {
		if got, err := dev.st.PracticeStore().GetPracticeSettings(); err != nil || got != cfg {
			t.Fatalf("学习展示设置未恢复 %+v %v", got, err)
		}
		view := read(dev)
		if !view.Done[task.ID] || view.Seconds != 90 || len(view.Sessions) != 1 || view.Sessions[0].Note != note || view.Version != recovered.Version || len(view.Plan.Items) != 2 || !view.Rules().Goals[goalID].Auto {
			t.Fatalf("跨端停点或时长不一致 %+v", view)
		}
	}
	report, err := a.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := report.Modules[store.SyncModPractice]; r.Pushed != 0 || r.Pulled != 0 {
		t.Fatal("收敛后仍有变更", r)
	}
}
