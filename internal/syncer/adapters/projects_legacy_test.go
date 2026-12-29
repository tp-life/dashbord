// 项目旧端互通使用内存对象后端和两份独立账本。仅在发送端模拟缺少字段版本的情况，不改变接收端规则。
package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// legacyProjectSender 复用公开适配器，模拟没有字段组版本能力的旧发送端。
// 内核可能自动补回上一版元数据，接收端必须同时识别缺失和过期两种情况。
type legacyProjectSender struct{ syncer.Adapter }

// ExportAll 接收 ctx（同步上下文）和 opts（导出范围），返回去除字段版本的记录或原始读取错误。
// 只处理本次返回的切片，不修改业务对象或两端持久化账本。
func (s legacyProjectSender) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	rows, err := s.Adapter.ExportAll(ctx, opts)
	for i := range rows {
		rows[i].FieldHLCs = nil
	}
	return rows, err
}

// ExportEntity 接收 ctx（上下文）、kind 和 id（实体身份）、opts（导出范围），返回同一旧协议的单条记录。
// 读取错误原样传递，保持不存在的对象和正常墓碑的区别。
func (s legacyProjectSender) ExportEntity(ctx context.Context, kind, id string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	row, err := s.Adapter.ExportEntity(ctx, kind, id, opts)
	if row != nil {
		row.FieldHLCs = nil
	}
	return row, err
}

// TestProjectsLegacySenderUpgrade 接收 t（*testing.T，管理两台设备及临时库），无返回值。
// 旧端在相同前序上同时改标题和状态，只有标题可自动接收。升级后应收敛，且不会在后续同步中重复上传。
func TestProjectsLegacySenderUpgrade(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "当前版本", mods)
	b := newProjectsTestDevice(t, be, "旧版本", mods)
	// 直接共用内存日志，专门覆盖历史目录的消费规则。每次切换协议均在上一轮同步返回后执行。
	current := modprojects.NewProjectsAdapter(b.st.ProjectsStore())
	b.eng.Register(legacyProjectSender{current})
	// run 接收 devices（按顺序同步的测试设备），无返回值。传输或合入错误均终止本用例。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			report, err := d.eng.RunSync(t.Context(), []string{store.SyncModProjects})
			if err != nil || report.Error != "" {
				t.Fatal("设备同步失败", err, report.Error)
			}
		}
	}
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "兼容项目"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: p.ID, Title: "原任务"})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b)
	edited, err := b.st.ProjectsStore().GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	edited.Title, edited.Status = "旧端新标题", modprojects.TaskDone
	if _, err = b.st.ProjectsStore().UpdateTask(task.ID, *edited); err != nil {
		t.Fatal(err)
	}
	run(b, a)
	conflicts, err := a.st.ListSyncConflictsFiltered(true, store.SyncModProjects)
	if err != nil || len(conflicts) != 1 || conflicts[0].EntityID != task.ID || conflicts[0].Kind != "field_conflict" {
		t.Fatal("旧端工作流变更没有留下唯一的字段冲突", err)
	}
	b.eng.Register(current)
	run(b, a, b)
	for _, d := range []*testDevice{a, b} {
		got, err := d.st.ProjectsStore().GetTask(task.ID)
		if err != nil || got.Title != edited.Title || got.Status != task.Status || got.DoneAt != nil {
			t.Fatal("升级后文本或工作流没有按预期收敛", err)
		}
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("收敛后重复上传", be.UploadedBytes)
	}
}
