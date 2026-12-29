// 项目冲突超过内核列表上限时，验证宿主装配的完整索引和项目分页。只使用公开账本与注册路由。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// TestProjectsOlderConflict 接收 t（*testing.T，隔离设备环境），无返回值。
// 同一时间写入 201 条冲突，只有最早的冲突副本指向目标项目。漏计、跨页遗漏、泄露候选或允许覆盖时失败。
func TestProjectsOlderConflict(t *testing.T) {
	d := newProjectsTestDevice(t, syncer.NewMemoryBackend(), "分页设备", map[string]bool{store.SyncModProjects: true})
	st := d.st.ProjectsStore()
	p, err := st.CreateProject(modprojects.Project{Name: "旧冲突"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "保留的任务"})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	modprojects.NewWithStore(st).Mount(router)
	// get 接收 path（项目路由后缀）与 status（期望响应码），返回响应正文。状态不符或包含私有载荷时报错。
	get := func(path string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+path, nil))
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte("secret-marker")) {
			t.Fatal("冲突读取状态或投影错误", w.Code)
		}
		return w.Body.Bytes()
	}
	at := time.Now().UTC().Truncate(time.Second)
	for i := 0; i <= 200; i++ {
		id := fmt.Sprintf("conflict-%03d", i)
		c := store.SyncConflict{ID: id, Module: store.SyncModProjects, EntityType: "task", EntityID: "source-" + id, Kind: "edit_conflict", CreatedAt: at, LocalPayload: `{"title":"secret-marker"}`}
		if i <= 50 {
			c.Kind = "field_conflict"
		}
		if i == 0 {
			c.CopyID = task.ID
			c.CreatedAt = at.Add(-time.Hour)
		}
		if err = d.st.AddSyncConflict(c); err != nil {
			t.Fatal(err)
		}
	}
	var report struct{ Conflicts int }
	if err = json.Unmarshal(get(p.ID+"/recycle/preview", 200), &report); err != nil || report.Conflicts != 1 {
		t.Fatal("未核对旧冲突副本", report.Conflicts, err)
	}
	var page struct {
		Items        []struct{ ID string }
		Next         string
		Other, Total int
		Limited      bool
	}
	if err = json.Unmarshal(get("field-conflicts", 200), &page); err != nil || page.Limited || len(page.Items) != 50 || page.Total != 51 || page.Other != 150 || page.Next != "conflict-001" {
		t.Fatal("第一页未按字段冲突过滤或同时间排序不稳定", err)
	}
	next := "field-conflicts?after=" + url.QueryEscape(page.Next)
	if err = json.Unmarshal(get(next, 200), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != "conflict-000" || page.Next != "" {
		t.Fatal("旧冲突未进入第二页", err)
	}
	if err = d.st.ResolveSyncConflict("conflict-001"); err != nil {
		t.Fatal(err)
	}
	get(next, http.StatusConflict)

	// 未经过预览的兼容调用也不能绕开写入前核对，旧对象保持不变。
	a := modprojects.NewProjectsAdapter(st)
	row, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || row == nil {
		t.Fatal(err)
	}
	task.Title = "备份之后的编辑"
	if _, err = st.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	if res, err := a.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{*row}, syncer.ApplyOpts{}); err == nil || res.Restored != 0 {
		t.Fatal("绕过冲突保护写入了旧任务", res)
	}
	if got, err := st.GetTask(task.ID); err != nil || got.Title != task.Title {
		t.Fatal("恢复改写了原任务", err)
	}
}
