// 项目计划回收使用实际的版本化对象后端和模块路由。测试只通过公开接口读取项目，不访问模块私有存储。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsRecycleConvergence 用 t（*testing.T）管理两台离线设备和独立恢复目标，无返回值。
// 任务内容、标识、原归属、回收版本丢失，旧前缀出现写入或收敛后继续上传时失败。
func TestProjectsRecycleConvergence(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	// device 接收设备名称，返回已启用隔离通道的设备。初始化或迁移失败由测试框架中止。
	device := func(name string) *testDevice {
		d := newProjectsTestDevice(t, be, name, map[string]bool{store.SyncModProjects: true})
		d.eng.UseDatasetBackend(be)
		d.eng.Register(modprojects.NewWithStore(d.st.ProjectsStore()).SyncAdapter())
		return d
	}
	// run 接收若干测试设备，按顺序同步，无返回值，传输或模块错误均中止。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if report, err := d.eng.RunSync(ctx, []string{store.SyncModProjects}); err != nil || report.Error != "" {
				t.Fatal(report.Error, err)
			}
		}
	}
	// request 接收设备、方法、模块相对路径及请求体，返回成功响应体，错误时直接终止测试。
	request := func(d *testDevice, method, path string, body any) []byte {
		t.Helper()
		r := chi.NewRouter()
		modprojects.NewWithStore(d.st.ProjectsStore()).Mount(r)
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+path, bytes.NewReader(data)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	a, b := device("回收"), device("编辑")
	st := a.st.ProjectsStore()
	p, err := st.CreateProject(modprojects.Project{Name: "回收站"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMilestone(modprojects.Milestone{ProjectID: p.ID, Title: "本周"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "原任务", MilestoneID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b)
	draft, err := b.st.ProjectsStore().GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft.Title = "离线修订"
	if _, err = b.st.ProjectsStore().UpdateTask(task.ID, *draft); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"project_id": {p.ID}, "expected_updated_at": {task.UpdatedAt.Format(time.RFC3339Nano)}}
	request(a, http.MethodPost, "tasks/"+task.ID+"/recycle?"+q.Encode(), nil)
	run(a, b, a, b)
	// check 接收设备，返回该设备当前恢复所需的确认字段。正常任务列表出现回收数据或未保留编辑时失败。
	check := func(d *testDevice) map[string]any {
		t.Helper()
		if _, err := d.st.ProjectsStore().GetTask(task.ID); !errors.Is(err, modprojects.ErrNotFound) {
			t.Fatal("回收记录仍可操作", err)
		}
		var page struct {
			Items []struct {
				ID      string `json:"id"`
				Title   string `json:"title"`
				Updated string `json:"updated_at"`
				Life    struct {
					Batch string `json:"batch"`
				} `json:"lifecycle"`
			} `json:"items"`
		}
		if err := json.Unmarshal(request(d, http.MethodGet, p.ID+"/recycle", nil), &page); err != nil || len(page.Items) != 1 {
			t.Fatal("回收摘要丢失", err)
		}
		it := page.Items[0]
		if it.Title != draft.Title || it.ID != task.ID || it.Life.Batch == "" {
			t.Fatal("回收覆盖离线编辑或身份")
		}
		return map[string]any{"kind": "task", "id": task.ID, "batch": it.Life.Batch, "expected_updated_at": it.Updated}
	}
	batch := check(a)["batch"]
	if check(b)["batch"] != batch {
		t.Fatal("双端批次不一致")
	}
	if legacy, err := be.List(ctx, "sync/projects/"); err != nil || len(legacy) != 0 {
		t.Fatal("新记录进入旧通道", err)
	}
	backup, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	restored := device("还原")
	if _, err = restored.eng.RestoreDeviceBackup(ctx, backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	if check(restored)["batch"] != batch {
		t.Fatal("整机备份恢复批次变化")
	}
	request(b, http.MethodPost, p.ID+"/recycle/restore", check(b))
	run(b, a, b)
	got, err := st.GetTask(task.ID)
	if err != nil || got.Title != draft.Title || got.MilestoneID != m.ID || got.Number != task.Number {
		t.Fatal("原标识或归属恢复失败", err)
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("恢复后重复上传", be.UploadedBytes)
	}

	// projectAction 接收设备 d 和动作 action，返回服务端已确认的原批次。读取或操作失败直接中止。
	projectAction := func(d *testDevice, action string) string {
		t.Helper()
		var preview struct {
			Token string `json:"token"`
			Batch string `json:"batch"`
		}
		if err := json.Unmarshal(request(d, http.MethodGet, p.ID+"/recycle/preview", nil), &preview); err != nil || preview.Token == "" {
			t.Fatal("项目预览失败", err)
		}
		request(d, http.MethodPost, p.ID+"/recycle/project", map[string]string{"token": preview.Token, "action": action, "batch": preview.Batch})
		return preview.Batch
	}
	// 设备甲回收项目，乙离线改名。合入后两端须保留改名、原任务与同一项目批次。
	projectAction(a, "recycle")
	name := "另一端已改名"
	if _, err = b.st.ProjectsStore().UpdateProjectMeta(p.ID, modprojects.ProjectMeta{Name: &name}); err != nil {
		t.Fatal(err)
	}
	run(a, b, a, b)
	// hiddenProject 接收设备 d，返回回收站中的批次。日常查询仍可见或丢失离线编辑时失败。
	hiddenProject := func(d *testDevice) string {
		t.Helper()
		if _, err := d.st.ProjectsStore().GetProject(p.ID); !errors.Is(err, modprojects.ErrNotFound) {
			t.Fatal("项目可见性未同步", err)
		}
		if _, err := d.st.ProjectsStore().GetTask(task.ID); !errors.Is(err, modprojects.ErrNotFound) {
			t.Fatal("父项目未遮挡任务", err)
		}
		var page struct {
			Items []struct{ ID, Name, Batch string }
		}
		if err := json.Unmarshal(request(d, http.MethodGet, "recycled-projects", nil), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != p.ID || page.Items[0].Name != name || page.Items[0].Batch == "" {
			t.Fatal("回收站丢失改名或批次", err)
		}
		return page.Items[0].Batch
	}
	group := hiddenProject(a)
	if hiddenProject(b) != group {
		t.Fatal("项目批次未收敛")
	}
	archive, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	copyDevice := device("项目批次还原")
	if _, err = copyDevice.eng.RestoreDeviceBackup(ctx, archive["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	if hiddenProject(copyDevice) != group || projectAction(copyDevice, "restore") != group {
		t.Fatal("备份批次不可恢复")
	}
	if projectAction(b, "restore") != group {
		t.Fatal("恢复目标不一致")
	}
	run(b, a, b)
	for _, d := range []*testDevice{a, b, copyDevice} {
		current, err := d.st.ProjectsStore().GetProject(p.ID)
		if err != nil || current.Name != name {
			t.Fatal("恢复后项目正文丢失", err)
		}
		item, err := d.st.ProjectsStore().GetTask(task.ID)
		if err != nil || item.MilestoneID != m.ID || item.Title != draft.Title || item.Number != task.Number {
			t.Fatal("恢复后任务内容或原归属丢失", err)
		}
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("项目恢复后重复上传", be.UploadedBytes)
	}
}
