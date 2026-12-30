// 宿主只用公开的项目计划入口和同步引擎模拟设备，避免直接访问项目私有表。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// requirementView 仅解析本场景需要核对的可见字段，更新时间只用于本机写入校验。
type requirementView struct {
	ID       string            `json:"id"`
	Updated  string            `json:"updated_at"`
	Title    string            `json:"title"`
	Criteria string            `json:"criteria"`
	Links    map[string]uint32 `json:"task_links"`
}

// requestProjectPlan 接收 t（测试上下文）、d（设备）、path（项目路由）、body（可选表单）、result（结果指针）。
// 无返回值。非成功状态或无法解析回执时立即终止，不把失败请求当成空列表。
func requestProjectPlan(t *testing.T, d *listViewDevice, path string, body, result any) {
	t.Helper()
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/projects-hub/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("计划请求失败 %d %s", w.Code, w.Body.String())
	}
	if result != nil {
		if err = json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}

// deviceRequirements 接收 t（测试上下文）、d（设备）与 project（项目标识），返回日常可见需求。接口缺失集合时失败。
func deviceRequirements(t *testing.T, d *listViewDevice, project string) []requirementView {
	t.Helper()
	var response struct {
		Requirements []requirementView `json:"requirements"`
	}
	requestProjectPlan(t, d, project+"/plan", nil, &response)
	if response.Requirements == nil {
		t.Fatal("缺少需求集合")
	}
	return response.Requirements
}

// TestProjectRequirementSync 接收 t（*testing.T，隔离设备和模拟后端），无返回值。
// 双端离线新增不同关联、编辑不同字段、重复上传、整机恢复或回收传播异常均使测试失败。
func TestProjectRequirementSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "需求同步"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, title := range []string{"转换", "核对"} {
		task, err := a.projects.CreateTask(projects.Task{ProjectID: p.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	var original requirementView
	requestProjectPlan(t, a, p.ID+"/requirements", map[string]any{"operation_id": uuid.NewString(), "title": "报告", "task_ids": []string{}}, &original)
	syncViewDevices(t, a, b, a)
	// 各自使用本机刚读到的版本，不能拿设备甲的时间戳授权设备乙。
	for i, d := range []*listViewDevice{a, b} {
		rows := deviceRequirements(t, d, p.ID)
		if len(rows) != 1 || rows[0].ID != original.ID {
			t.Fatal("需求未到达")
		}
		cmd := map[string]any{"id": original.ID, "operation_id": uuid.NewString(), "expected_updated_at": rows[0].Updated, "task_ids": []string{ids[i]}, "title": original.Title}
		if i == 0 {
			cmd["title"] = "导出报告"
		} else {
			cmd["criteria"] = "字段一致"
		}
		requestProjectPlan(t, d, p.ID+"/requirements", cmd, nil)
	}
	syncViewDevices(t, a, b, a, b)
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("需求收敛后仍有上传", be.UploadedBytes)
	}
	backup, err := b.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", true)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*listViewDevice{a, b, c} {
		rows := deviceRequirements(t, d, p.ID)
		if len(rows) != 1 || rows[0].ID != original.ID || rows[0].Title != "导出报告" || rows[0].Criteria != "字段一致" || rows[0].Links[ids[0]] != 1 || rows[0].Links[ids[1]] != 1 {
			t.Fatal("独立编辑或关联在同步、还原后丢失", rows)
		}
	}
	version := deviceRequirements(t, b, p.ID)[0].Updated
	requestProjectPlan(t, b, "requirements/"+original.ID+"/recycle?"+url.Values{"project_id": {p.ID}, "expected_updated_at": {version}}.Encode(), struct{}{}, nil)
	syncViewDevices(t, b, a, b)
	if len(deviceRequirements(t, a, p.ID)) != 0 {
		t.Fatal("回收未传播")
	}
	if _, err = a.projects.GetTask(ids[0]); err != nil {
		t.Fatal("回收需求影响任务", err)
	}
}
