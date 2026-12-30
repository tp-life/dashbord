// 宿主只通过项目公开接口修改任务和目标。离线并发、收敛与恢复均通过真实项目同步适配器完成。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"

	"github.com/go-chi/chi/v5"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectProgressSync 接收 t（设备测试环境），无返回值。独立字段互相覆盖、取消记录丢失、回环或备份不一致时终止。
func TestProjectProgressSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	project, err := a.projects.CreateProject(projects.Project{Name: "交付进度"})
	if err != nil {
		t.Fatal(err)
	}
	goal, err := a.projects.CreateMilestone(projects.Milestone{ProjectID: project.ID, Title: "交付"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.projects.CreateTask(projects.Task{ProjectID: project.ID, Title: "交付准备", MilestoneID: goal.ID, DevelopmentEdit: []string{"branch:old"}})
	if err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	// 同一个目标在甲端设置零权重、乙端验收。任务在甲端取消、乙端修改说明，两组操作均可独立保留。
	// 甲端解除旧分支并确认提交，乙端仍持有原分支并添加构建。同步必须同时保留两个新增目标和移除版本。
	const commit = "commit:0123456789abcdef0123456789abcdef01234567"
	const ci = "ci:https://git.example/o/repo/actions/runs/12"
	for _, device := range []*listViewDevice{a, b} {
		m, err := device.projects.GetMilestone(goal.ID)
		if err != nil {
			t.Fatal(err)
		}
		row, err := device.projects.GetTask(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if device == a {
			zero := 0
			m.Weight = &zero
			row.DevelopmentEdit = []string{commit}
			row.Status, row.EndReason = projects.TaskDone, "cancelled"
		} else {
			m.Done = true
			row.DevelopmentEdit = []string{"branch:old", ci}
			row.Description = "保留审阅依据"
			// 通过公开任务消息加入排程字段。另一端的取消和结束时间不应覆盖这一组输入。
			if err := json.Unmarshal([]byte(`{"work":{"timing":{"minutes":90,"earliest":"2026-12-08T09:00:00+08:00"}}}`), row); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = device.projects.UpdateMilestone(m.ID, *m); err != nil {
			t.Fatal(err)
		}
		if _, err = device.projects.UpdateTask(row.ID, *row); err != nil {
			t.Fatal(err)
		}
	}
	syncViewDevices(t, a, b, a, b)
	be.ResetStats()
	syncViewDevices(t, b, a)
	if be.UploadedBytes != 0 {
		t.Fatal("收敛后仍上传", be.UploadedBytes)
	}
	records, err := projects.NewProjectsAdapter(a.projects).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", true)
	if _, err = projects.NewProjectsAdapter(c.projects).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	backup, err := b.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	d := newViewDevice(t, be, "D", true)
	if _, err = d.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	for _, device := range []*listViewDevice{a, b, c, d} {
		m, err := device.projects.GetMilestone(goal.ID)
		if err != nil || !m.Done || m.Weight == nil || *m.Weight != 0 {
			t.Fatal("丢失验收或权重", err)
		}
		row, err := device.projects.GetTask(task.ID)
		if err != nil || row.MilestoneID != goal.ID || row.Status != projects.TaskDone || row.EndReason != "cancelled" || row.Description != "保留审阅依据" || row.Work == nil || row.Work.Timing == nil ||
			row.Work.Timing.Minutes != 90 || row.Work.Timing.Earliest != "2026-12-08T01:00:00Z" {
			t.Fatal("取消、排程约束、说明或归属丢失", err)
		}
		// 使用公开回读结果，不依赖项目私有表或内部身份生成函数。两台恢复设备也应保留同一明确删除。
		seen := map[string]uint32{}
		for _, ref := range row.Work.Development {
			seen[ref.Value] = ref.Version
		}
		if len(row.Work.Development) != 3 || seen[commit] != 1 || seen[ci] != 1 || seen[""] != 2 || row.Work.Acceptance != "" {
			t.Fatal("合并或恢复丢失研发关联，或自动写入验收", seen)
		}
	}
	if err = b.projects.MoveTasks(project.ID, projects.TaskTodo, []string{task.ID}); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, b, a, b)
	row, err := a.projects.GetTask(task.ID)
	if err != nil || row.Status != projects.TaskTodo || row.EndReason != "" {
		t.Fatal("远端重开未清除取消原因", err)
	}
}

// TestProjectIssueSync 使用 t（双端同步环境）还原一条已确认来源的公开任务快照，无返回值。
// 两端分别编辑说明与标签，若来源丢失、回环或两种备份恢复不一致则失败。宿主不需要平台账号或项目内部包。
func TestProjectIssueSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "议题交换"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := a.projects.CreateTask(projects.Task{ProjectID: p.ID, Title: "已确认标题"})
	if err != nil {
		t.Fatal(err)
	}
	adapter := projects.NewProjectsAdapter(a.projects)
	records, err := adapter.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	// 仅从公开快照格式注入已确认的绑定。普通任务编辑不能创建来源，测试不访问业务表或第三方服务。
	for i := range records {
		rec := &records[i]
		if rec.EntityType != "task" || rec.EntityID != row.ID {
			continue
		}
		var payload map[string]json.RawMessage
		if err = json.Unmarshal(rec.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		payload["issue"], err = json.Marshal(map[string]any{"key": row.ID, "number": 12, "url": "https://forge.invalid/team/repo/issues/12",
			"base": map[string]any{"title": map[string]any{"revision": 1, "digest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}}})
		if err != nil {
			t.Fatal(err)
		}
		payload["issue_labels"] = json.RawMessage(`["原始"]`)
		rec.Payload, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		rec.Hash, err = syncer.CanonicalHash(payload)
		if err != nil {
			t.Fatal(err)
		}
		rec.FieldHLCs = nil
	}
	if _, err = adapter.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	// 只有项目公开计划接口可以调整区间。甲端批准改期时乙端仍离线，后续独立编辑必须保留该区间。
	router := chi.NewRouter()
	projects.NewWithStore(a.projects).Mount(router)
	// call 接收 method（读取或提交）、body（可选命令），返回版本或预览摘要。未收到成功回执时终止。
	call := func(method string, body map[string]any) map[string]any {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, "/projects-hub/"+p.ID+"/plan/timeline", bytes.NewReader(data)))
		var reply map[string]any
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil {
			t.Fatal(response.Code, response.Body.String())
		}
		return reply
	}
	cmd := map[string]any{"id": row.ID, "version": call("GET", nil)["version"], "span": map[string]string{"start": "2027-01-02", "end": "2027-01-06"}}
	cmd["confirm"] = call("POST", cmd)["token"]
	call("POST", cmd)
	for _, device := range []*listViewDevice{a, b} {
		task, err := device.projects.GetTask(row.ID)
		if err != nil || task.Work == nil || task.Work.Issue == nil {
			t.Fatal("缺少来源", err)
		}
		if device == a {
			task.Work.IssueLabels = []string{"本地标签"}
		} else {
			task.Description = "另一端说明"
		}
		if _, err = device.projects.UpdateTask(row.ID, *task); err != nil {
			t.Fatal(err)
		}
	}
	syncViewDevices(t, a, b, a, b)
	be.ResetStats()
	syncViewDevices(t, b, a)
	if be.UploadedBytes != 0 {
		t.Fatal("议题数据反复上传", be.UploadedBytes)
	}
	c, d := newViewDevice(t, be, "C", true), newViewDevice(t, be, "D", true)
	records, err = adapter.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = projects.NewProjectsAdapter(c.projects).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	backup, err := b.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	for _, device := range []*listViewDevice{a, b, c, d} {
		task, err := device.projects.GetTask(row.ID)
		if err != nil || task.Description != "另一端说明" || task.Work == nil || task.Work.Issue == nil || task.Work.Issue.Key != row.ID ||
			task.Work.PlanSpan == nil || task.Work.PlanSpan.Start != "2027-01-02" || task.Work.PlanSpan.End != "2027-01-06" || task.Work.Issue.Base["title"].Revision != 1 || len(task.Work.IssueLabels) != 1 || task.Work.IssueLabels[0] != "本地标签" {
			t.Fatal("丢失字段或来源", err)
		}
	}
}
