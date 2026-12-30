// 宿主以计划公开请求和同步引擎模拟两台离线设备。只通过项目所有者读写数据，不依赖实际日程服务。
package adapters_test

import (
	"net/url"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// iterationView 只解析测试所需的公开字段，日期和决定由服务端计算。
type iterationView struct {
	ID      string `json:"id"`
	Updated string `json:"updated_at"`
	Title   string `json:"title"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Ending  *struct {
		Next      string            `json:"next_id"`
		Decisions map[string]string `json:"decisions"`
	} `json:"ending"`
}

// TestProjectIterationsSync 接收 t（独立设备环境），无返回值。并发修改、双端关闭、回收、零上传或两种恢复往返失败时终止。
func TestProjectIterationsSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	project, err := a.projects.CreateProject(projects.Project{Name: "迭代协同"})
	if err != nil {
		t.Fatal(err)
	}
	path := project.ID + "/iterations"
	// rows 接收 device（读取端），返回该项目当前可见迭代，协议错误由请求助手终止。
	rows := func(device *listViewDevice) []iterationView {
		t.Helper()
		var items []iterationView
		requestProjectPlan(t, device, path, nil, &items)
		return items
	}
	var first iterationView
	requestProjectPlan(t, a, path, map[string]any{"title": "首轮", "operation_id": uuid.NewString(), "cadence": "week", "start": "2027-01-01"}, &first)
	task, err := a.projects.CreateTask(projects.Task{ProjectID: project.ID, Title: "准备资料", IterationChoice: &first.ID})
	if err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	// 一端仅改标题，另一端仅改周期，字段基线应同时保留这两个编辑。
	for _, device := range []*listViewDevice{a, b} {
		list := rows(device)
		if len(list) != 1 {
			t.Fatal("初始迭代未到达")
		}
		title, cadence := "首轮", "fortnight"
		if device == a {
			title, cadence = "对账", "week"
		}
		requestProjectPlan(t, device, path, map[string]any{"id": first.ID, "expected_updated_at": list[0].Updated,
			"operation_id": uuid.NewString(), "title": title, "cadence": cadence, "start": list[0].Start}, nil)
	}
	syncViewDevices(t, a, b, a, b)
	var next string
	for _, device := range []*listViewDevice{a, b} {
		list := rows(device)
		if len(list) != 1 || list[0].Title != "对账" || list[0].End != "2027-01-14" {
			t.Fatal("并发字段未合并", list)
		}
		var preview struct {
			Token     string        `json:"token"`
			Generated iterationView `json:"generated"`
		}
		closePath := path + "/" + first.ID + "/close"
		requestProjectPlan(t, device, closePath, map[string]any{"expected_updated_at": list[0].Updated}, &preview)
		if preview.Token == "" || preview.Generated.ID == "" || next != "" && next != preview.Generated.ID {
			t.Fatal("双端生成下一期身份不一致")
		}
		next = preview.Generated.ID
		requestProjectPlan(t, device, closePath, map[string]any{"expected_updated_at": list[0].Updated, "confirm": preview.Token,
			"result": map[string]any{"next_id": next, "decisions": map[string]string{task.ID: "next"}}}, nil)
	}
	syncViewDevices(t, b, a, b, a)
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("结转收敛后仍有上传", be.UploadedBytes)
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
		list := rows(device)
		if len(list) != 2 || list[0].Ending == nil || list[0].Ending.Next != next || list[0].Ending.Decisions[task.ID] != "next" || list[1].ID != next {
			t.Fatal("迭代或决定未还原", list)
		}
		saved, err := device.projects.GetTask(task.ID)
		if err != nil || saved.Work == nil || saved.Work.IterationID != next {
			t.Fatal("归属丢失", err)
		}
	}
	list := rows(b)
	requestProjectPlan(t, b, "iterations/"+first.ID+"/recycle?project_id="+project.ID+"&expected_updated_at="+url.QueryEscape(list[0].Updated), map[string]any{}, nil)
	syncViewDevices(t, b, a, b)
	if active := rows(a); len(active) != 1 || active[0].ID != next {
		t.Fatal("回收原迭代误伤后继")
	}
}
