// 宿主通过项目公开表单和引擎模拟离线编辑。测试只依赖任务消息，不读取项目私表和检查项内部类型。
package adapters_test

import (
	"encoding/json"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectTaskWorkSync 接收 t（*testing.T，独立设备环境），无返回值。
// 任何设备丢失子任务关联、独立检查项、删除历史，或收敛后重复上传都终止本例。
func TestProjectTaskWorkSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	project, err := a.projects.CreateProject(projects.Project{Name: "任务明细同步"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := a.projects.CreateTask(projects.Task{ProjectID: project.ID, Title: "发布报告"})
	if err != nil {
		t.Fatal(err)
	}
	child := projects.Task{ProjectID: project.ID, Title: "核验"}
	// 使用表单线上的字段名验证嵌套结构，不能直接用同步载荷代替用户输入。
	raw, err := json.Marshal(map[string]any{"parent_task_id": parent.ID, "estimate": 3, "acceptance": "已导出"})
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &child.Work); err != nil {
		t.Fatal(err)
	}
	saved, err := a.projects.CreateTask(child)
	if err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	// 两台设备都在同一空清单上离线新增。再次连接后，每端都应保留两项。
	for key, d := range map[string]*listViewDevice{"a": a, "b": b} {
		row, err := d.projects.GetTask(parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal([]byte(`{"checklist":{"`+key+`":{"text":"检查`+key+`"}}}`), &row.Work); err != nil {
			t.Fatal(err)
		}
		if _, err = d.projects.UpdateTask(row.ID, *row); err != nil {
			t.Fatal(err)
		}
	}
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		row, err := d.projects.GetTask(parent.ID)
		if err != nil || row.Work == nil || row.Work.Checks["a"].Text != "检查a" || row.Work.Checks["b"].Text != "检查b" {
			t.Fatal("离线新增未合并", err)
		}
	}
	row, err := b.projects.GetTask(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(row.Work.Checks, "a")
	checked := row.Work.Checks["b"]
	checked.Done = true
	row.Work.Checks["b"] = checked
	if _, err = b.projects.UpdateTask(parent.ID, *row); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, b, a, b)
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("检查清单收敛后仍有上传", be.UploadedBytes)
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
		got, err := d.projects.GetTask(saved.ID)
		if err != nil || got.Work == nil || got.Work.ParentID != parent.ID || got.Work.Estimate != 3 || got.Work.Acceptance != "已导出" || got.ParentUnavailable {
			t.Fatal("父级、估算或验收未还原", err)
		}
		row, err := d.projects.GetTask(parent.ID)
		if err != nil || row.Work == nil || !row.Work.Checks["a"].Deleted || !row.Work.Checks["b"].Done {
			t.Fatal("删除或勾选未还原", err)
		}
	}
}
