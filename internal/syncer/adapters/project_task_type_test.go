// 宿主只装配项目模块和通用同步内核，独立设备之间只经模拟后端传递任务，不读取业务私表。
package adapters_test

import (
	"errors"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectTaskTypeSync 接收 t（*testing.T，管理三台隔离设备），无返回值。
// 离线分类与正文互相覆盖、结束时刻精度丢失、回退通用失效、重复上传、整机恢复或回收传播错误均终止用例。
func TestProjectTaskTypeSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "类型同步"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.projects.CreateTask(projects.Task{ProjectID: p.ID, Title: "原标题"})
	if err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	other, err := b.projects.GetTask(task.ID)
	if err != nil || other.TaskType != "general" {
		t.Fatal("缺省类型未恢复", err)
	}
	// 两端从同一基线独立编辑。类型不决定标题、状态或完成时间。
	task.TaskType = "bug"
	other.Title, other.Status = "核对反馈", projects.TaskDone
	if _, err = a.projects.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	// 使用实际提交返回的版本作为比较依据，确保接收端和备份都没有将同秒内的结束时刻提前。
	completed, err := b.projects.UpdateTask(task.ID, *other)
	if err != nil || completed.DoneAt == nil {
		t.Fatal("本地完成记录缺失", err)
	}
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		current, err := d.projects.GetTask(task.ID)
		if err != nil || current.TaskType != "bug" || current.Title != other.Title || current.Status != projects.TaskDone ||
			current.DoneAt == nil || !current.DoneAt.Equal(*completed.DoneAt) {
			t.Fatal("独立字段没有收敛", err)
		}
	}
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("重复上传 %d 字节", be.UploadedBytes)
	}
	backup, err := b.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", true)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	if restored, err := c.projects.GetTask(task.ID); err != nil || restored.TaskType != "bug" || restored.Title != other.Title ||
		restored.DoneAt == nil || !restored.DoneAt.Equal(*completed.DoneAt) {
		t.Fatal("整机恢复丢失任务分类或结束时刻", err)
	}
	// 显式改回通用时便携正文不再带类型，接收端仍须依据字段版本承认这次用户操作。
	current, err := b.projects.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.TaskType = "general"
	if _, err = b.projects.UpdateTask(task.ID, *current); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, b, a, b)
	if got, err := a.projects.GetTask(task.ID); err != nil || got.TaskType != "general" {
		t.Fatal("主动改回通用没有生效", err)
	}
	if err = a.projects.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a)
	if _, err = b.projects.GetTask(task.ID); !errors.Is(err, projects.ErrNotFound) {
		t.Fatal("回收后仍能查询任务", err)
	}
}
