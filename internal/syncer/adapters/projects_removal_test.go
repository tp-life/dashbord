// 项目删除恢复的双设备场景只使用模块公开仓储、同步接口和内核账本。
package adapters_test

import (
	"errors"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/hostkit/syncledger"
	modprojects "dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsPausedDeletionRetry 接收 t（测试上下文），无返回值。模拟一端暂停合入后重启，
// 若暂停期间推进远端游标、遗漏任务归属或收敛后再次上传，立即失败。
func TestProjectsPausedDeletionRetry(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "删除端", mods)
	b := newProjectsTestDevice(t, be, "恢复端", mods)
	src, dst := a.st.ProjectsStore(), b.st.ProjectsStore()
	a.eng.Register(modprojects.NewWithStore(src).SyncAdapter())
	b.eng.Register(modprojects.NewWithStore(dst).SyncAdapter())
	p, err := src.CreateProject(modprojects.Project{Name: "设备间恢复"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := src.CreateMilestone(modprojects.Milestone{ProjectID: p.ID, Title: "迭代"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := src.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "保留", MilestoneID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	// run 接收测试设备，执行单次项目同步，无返回值。模块错误与传输错误都必须检查。
	run := func(d *testDevice) {
		t.Helper()
		report, err := d.eng.RunSync(t.Context(), []string{store.SyncModProjects})
		if err != nil || report.Error != "" {
			t.Fatal("同步失败", report.Error, err)
		}
	}
	run(a)
	run(b)
	cfg, err := a.st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	before, err := b.st.GetSyncCursor(store.SyncModProjects, cfg.DeviceID)
	if err != nil || before.LastSeq == 0 {
		t.Fatal("无初始游标", err)
	}
	if err = src.DeleteMilestone(m.ID); err != nil {
		t.Fatal(err)
	}
	run(a)
	b.eng.Register(syncledger.Paused(store.SyncModProjects))
	report, err := b.eng.RunSync(t.Context(), []string{store.SyncModProjects})
	if err != nil || report.Error == "" {
		t.Fatal("未报告模块暂停", err)
	}
	after, err := b.st.GetSyncCursor(store.SyncModProjects, cfg.DeviceID)
	if err != nil || after.LastSeq != before.LastSeq {
		t.Fatal("暂停时推进游标", err)
	}
	if got, err := dst.GetTask(task.ID); err != nil || got.MilestoneID != m.ID {
		t.Fatal("暂停期间数据被改动", err)
	}
	b.eng.Register(modprojects.NewWithStore(dst).SyncAdapter())
	run(b)
	if _, err := dst.GetMilestone(m.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatal("恢复时遗漏墓碑", err)
	}
	if got, err := dst.GetTask(task.ID); err != nil || got.MilestoneID != "" {
		t.Fatal("恢复时遗漏任务解绑", err)
	}
	be.ResetStats()
	run(a)
	run(b)
	if be.UploadedBytes != 0 {
		t.Fatal("恢复后重复上传", be.UploadedBytes)
	}
}
