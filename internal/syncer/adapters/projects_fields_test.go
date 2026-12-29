// 项目字段合并使用两台独立设备，通过宿主公开的项目接口和同步账本观察结果，不读取业务私表。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsFieldConvergence 接收 t（*testing.T，管理两台设备的测试环境），无返回值。
// 独立修改丢失、清空操作被旧值覆盖、收敛后重复上传或冲突候选缺少非竞争字段时终止测试。
func TestProjectsFieldConvergence(t *testing.T) {
	be := syncer.NewMemoryBackend()
	// device 接收 name（string，设备名），返回注册项目同步适配器的 *testDevice，迁移错误由测试框架报告。
	device := func(name string) *testDevice {
		d := newProjectsTestDevice(t, be, name, map[string]bool{store.SyncModProjects: true})
		d.eng.UseDatasetBackend(be)
		d.eng.Register(modprojects.NewWithStore(d.st.ProjectsStore()).SyncAdapter())
		return d
	}
	// run 依次同步 devices（若干 *testDevice），无返回值，遇到传输或模块错误时停止。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if report, err := d.eng.RunSync(t.Context(), []string{store.SyncModProjects}); err != nil || report.Error != "" {
				t.Fatal(report.Error, err)
			}
		}
	}
	a, b := device("编辑资料"), device("更新进度")
	sa, sb := a.st.ProjectsStore(), b.st.ProjectsStore()
	p, err := sa.CreateProject(modprojects.Project{Name: "原项目"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := sa.CreateMilestone(modprojects.Milestone{ProjectID: p.ID, Title: "原里程碑"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := sa.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "原任务", MilestoneID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b)

	// 两边均从同一版本编辑，乙端同时清空弱关联和完成任务。状态、完成时间必须成组出现。
	name, pinned := "修订项目", true
	if _, err = sa.UpdateProjectMeta(p.ID, modprojects.ProjectMeta{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err = sb.UpdateProjectMeta(p.ID, modprojects.ProjectMeta{Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	mb, err := sb.GetMilestone(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.Title, mb.Done = "修订里程碑", true
	if _, err = sa.UpdateMilestone(m.ID, *m); err != nil {
		t.Fatal(err)
	}
	if _, err = sb.UpdateMilestone(m.ID, *mb); err != nil {
		t.Fatal(err)
	}
	tb, err := sb.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	task.Title, tb.Status, tb.MilestoneID = "修订任务", modprojects.TaskDone, ""
	if _, err = sa.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	if _, err = sb.UpdateTask(tb.ID, *tb); err != nil {
		t.Fatal(err)
	}
	run(a, b, a, b)
	for _, d := range []*testDevice{a, b} {
		st := d.st.ProjectsStore()
		if got, err := st.GetProject(p.ID); err != nil || got.Name != name || !got.Pinned {
			t.Fatal("项目名称或置顶丢失", err)
		}
		if got, err := st.GetMilestone(m.ID); err != nil || got.Title != m.Title || !got.Done {
			t.Fatal("里程碑标题或完成标记丢失", err)
		}
		if got, err := st.GetTask(task.ID); err != nil || got.Title != task.Title || got.MilestoneID != "" || got.Status != modprojects.TaskDone || got.DoneAt == nil {
			t.Fatal("任务正文、完成状态或解绑结果丢失", err)
		}
		if cs, err := d.st.ListSyncConflictsFiltered(true, store.SyncModProjects); err != nil || len(cs) != 0 {
			t.Fatal("独立修改被错误标记为冲突", len(cs), err)
		}
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("收敛后仍有重复上传", be.UploadedBytes)
	}

	// 本轮标题竞争，说明与优先级各只有一位编辑者。选回任一标题时都要保留这两个独立字段。
	ta, err := sa.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	tb, err = sb.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	ta.Title, ta.Description = "甲的标题", "补充说明"
	tb.Title, tb.Priority = "乙的标题", 1
	if _, err = sa.UpdateTask(ta.ID, *ta); err != nil {
		t.Fatal(err)
	}
	if _, err = sb.UpdateTask(tb.ID, *tb); err != nil {
		t.Fatal(err)
	}
	run(a, b, a, b)
	cs, err := b.st.ListSyncConflictsFiltered(true, store.SyncModProjects)
	if err != nil || len(cs) != 1 || cs[0].Kind != "field_conflict" || cs[0].EntityID != task.ID {
		t.Fatal("未保留标题冲突", len(cs), err)
	}
	for title, raw := range map[string]string{ta.Title: cs[0].RemotePayload, tb.Title: cs[0].LocalPayload} {
		var choice modprojects.Task
		if err := json.Unmarshal([]byte(raw), &choice); err != nil || choice.Title != title || choice.Description != ta.Description || choice.Priority != tb.Priority {
			t.Fatal("选择标题会撤销其他独立编辑", title, err)
		}
	}

	// 从真实模块入口预览。模拟查看期间又编辑说明，过期确认不能抹掉新值或关闭冲突。
	router := chi.NewRouter()
	modprojects.NewWithStore(sb).Mount(router)
	url := "/projects-hub/field-conflicts/" + cs[0].ID
	// request 接收 method（HTTP 方法）、body（提交对象）与 status（预期状态），返回响应字节，编码或状态异常时终止测试。
	request := func(method string, body any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, url, bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatal("冲突处理响应异常", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	// preview 无参数，返回带确认摘要的标题决议。非争议字段进入可写清单或缺少任一候选时失败。
	preview := func() map[string]any {
		t.Helper()
		var view struct {
			Token string `json:"token"`
			Rows  []struct {
				Key                    string
				Local, Remote, Current map[string]string
			}
		}
		if err := json.Unmarshal(request(http.MethodGet, nil, 200), &view); err != nil || view.Token == "" || len(view.Rows) != 1 {
			t.Fatal("争议字段范围错误", err)
		}
		row := view.Rows[0]
		if row.Key != "title" || row.Current["title"] == "" || row.Local["title"] != tb.Title || row.Remote["title"] != ta.Title {
			t.Fatal("三版标题不完整")
		}
		return map[string]any{"token": view.Token, "choices": map[string]any{"title": map[string]string{"source": "edit", "text": "共同确认的标题"}}}
	}
	stale := preview()
	current, err := sb.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.Description = "查看期间新增的说明"
	if _, err = sb.UpdateTask(task.ID, *current); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, stale, http.StatusConflict)
	confirmed := preview()
	request(http.MethodPost, confirmed, http.StatusOK)
	request(http.MethodPost, confirmed, http.StatusConflict)
	run(b, a, b)
	for _, d := range []*testDevice{a, b} {
		got, err := d.st.ProjectsStore().GetTask(task.ID)
		if err != nil || got.Title != "共同确认的标题" || got.Description != current.Description || got.Priority != tb.Priority {
			t.Fatal("手动合并覆盖了后续编辑或没有同步", err)
		}
	}
	if open, err := b.st.ListSyncConflictsFiltered(true, store.SyncModProjects); err != nil || len(open) != 0 {
		t.Fatal("已确认冲突仍在待处理列表", err)
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("手动合并后仍重复上传", be.UploadedBytes)
	}
}
