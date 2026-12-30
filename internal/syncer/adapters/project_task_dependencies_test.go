// 宿主同步集成仅使用项目公开入口和便携消息，不访问任务私表或其他业务模块。
package adapters_test

import (
	"encoding/json"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectDependencyRoundTrip 接收 t（双端模拟环境），无返回值。关联丢失、离线环可排程、上传回环或恢复不完整均终止。
func TestProjectDependencyRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "依赖往返"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := a.projects.CreateProject(projects.Project{Name: "外部交付"})
	if err != nil {
		t.Fatal(err)
	}
	// create 接收 project 和 title（归属和标题），返回任务标识。创建失败终止当前用例。
	create := func(project, title string) string {
		t.Helper()
		row, err := a.projects.CreateTask(projects.Task{ProjectID: project, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	x, y, z := create(p.ID, "发布"), create(q.ID, "审查"), create(q.ID, "回归")
	syncViewDevices(t, a, b, a)
	// edit 接收 d（设备）、id（任务）、ids（前置）、blocked、waiting（独立标志）和 reason（可选推进说明）。
	// 无返回值。使用线上命令格式，避免宿主依赖项目内部领域类型，写入失败终止。
	edit := func(d *listViewDevice, id string, ids []string, blocked, waiting bool, reason string) {
		t.Helper()
		row, err := d.projects.GetTask(id)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"task_ids": ids, "blocked": blocked, "waiting": waiting, "override_reason": reason})
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, &row.DependencyEdit); err != nil {
			t.Fatal(err)
		}
		if reason != "" {
			row.Status = "doing"
		}
		if _, err = d.projects.UpdateTask(id, *row); err != nil {
			t.Fatal(err)
		}
	}
	// 甲乙在共同基线上各自添加一条边。两端离线都合法，合并后 x 与 y 形成环。
	edit(a, x, []string{y}, true, false, "准备预演")
	edit(b, x, []string{z}, false, true, "")
	edit(b, y, []string{x}, false, false, "")
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		row, err := d.projects.GetTask(x)
		if err != nil || row.Gate == nil || !row.Gate.Unknown || !row.Gate.Blocked || !row.Gate.Waiting || row.Schedulable || len(row.Work.History) != 1 || row.Work.Requires[z] != 1 {
			t.Fatal("离线环或独立标志未保留", err)
		}
	}
	edit(b, y, []string{}, false, false, "")
	edit(a, x, []string{z}, false, true, "")
	syncViewDevices(t, b, a, b, a)
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("任务依赖同步回环", be.UploadedBytes)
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
		row, err := device.projects.GetTask(x)
		if err != nil || row.Gate == nil || row.Gate.Unknown || !row.Gate.Waiting || row.Gate.Blocked || row.Work.Requires[y] != 2 || row.Work.Requires[z] != 1 || len(row.Work.History) != 1 {
			t.Fatal("解除关系、独立标志或人工记录丢失", err)
		}
	}
}
