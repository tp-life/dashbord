// 宿主只使用项目公开入口和同步引擎，核对列定义与任务工作流独立传输、合并和还原。
package adapters_test

import (
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// deviceColumns 接收 t（测试上下文）、d（隔离设备）及 id（项目标识），返回按项目顺序读取的列。
// 读取失败或缺失列时终止，不用客户端默认值代替服务端回执。
func deviceColumns(t *testing.T, d *listViewDevice, id string) []map[string]string {
	t.Helper()
	var plan struct {
		Columns []map[string]string `json:"columns"`
	}
	requestProjectPlan(t, d, id+"/plan", nil, &plan)
	if len(plan.Columns) == 0 {
		t.Fatal("项目未返回列定义")
	}
	return plan.Columns
}

// TestProjectBoardSync 接收 t（*testing.T，三台隔离设备），无返回值。
// 异端改列与卡片移动不能互相覆盖。收敛后重复上传、还原丢失重开位置或列语义都终止本例。
func TestProjectBoardSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "多端看板"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.projects.CreateTask(projects.Task{ProjectID: p.ID, Title: "自测", Status: projects.TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	before, after := deviceColumns(t, a, p.ID), deviceColumns(t, a, p.ID)
	if len(before) != 5 || before[3]["id"] != "verify" {
		t.Fatal("新项目缺少待验证列")
	}
	after[3]["name"] = "等待复核"
	command := map[string]any{"expected": before, "columns": after, "mapping": map[string]string{}}
	var preview struct {
		Token string `json:"token"`
	}
	requestProjectPlan(t, a, p.ID+"/plan/columns", command, &preview)
	if preview.Token == "" {
		t.Fatal("未收到确认令牌")
	}
	command["confirm"] = preview.Token
	requestProjectPlan(t, a, p.ID+"/plan/columns", command, nil)
	// 设备乙仍用旧列名定位，移动按稳定标识生效。随后完成，再通过整机备份验证重开依据。
	other, err := b.projects.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	requestProjectPlan(t, b, p.ID+"/tasks/position", map[string]any{"id": task.ID, "updated_at": other.UpdatedAt, "from": "doing", "to": "doing", "from_column": "doing", "to_column": "verify"}, nil)
	if err = b.projects.MoveTasks(p.ID, projects.TaskDone, []string{task.ID}); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a, b)
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("看板收敛后仍有重复上传", be.UploadedBytes)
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
		columns := deviceColumns(t, d, p.ID)
		if len(columns) != 5 || columns[3]["name"] != "等待复核" || columns[3]["semantic"] != "verify" {
			t.Fatal("列定义丢失")
		}
		row, err := d.projects.GetTask(task.ID)
		if err != nil || row.Status != projects.TaskDone || row.ReturnID != "verify" || row.ReturnSemantic != "verify" {
			t.Fatal("原工作列丢失", err)
		}
	}
}
