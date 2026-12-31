// 通过顺序安排副本生成与本机编辑来复现确认后修改，不依赖定时等待或调度顺序。
package projects

import (
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// TestProjectRestoreBaseline 接收 t（*testing.T）管理独立数据库，无返回值。缺失保护、替换保护或同数量的内容变化仍能覆盖时失败。
func TestProjectRestoreBaseline(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "保护版本"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "待修改"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	ctx := a.WithRestorePolicyV1(t.Context(), false)
	opts := syncer.ExportOpts{IncludeCredentials: true}
	original, err := a.ExportAll(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RestoreSnapshot(ctx, original, syncer.ApplyOpts{}); err == nil {
		t.Fatal("没有保护版本仍然写入")
	}
	// 模拟保护文件序列化前最后一条正文已变化而摘要仍旧。浅拷贝记录并替换切片，保留原样本继续核对。
	if len(original) != 2 {
		t.Fatal("本机保护范围缺少项目或任务", len(original))
	}
	changed := append([]syncer.ChangeRecord(nil), original...)
	changed[len(changed)-1].Payload = []byte(`{"name":"另一版本"}`)
	if err := a.BindRestoreGuardV1(ctx, changed); err == nil {
		t.Fatal("正文与摘要不一致的保护副本被接受")
	}
	if err := a.BindRestoreGuardV1(ctx, original); err != nil {
		t.Fatal(err)
	}
	task.Title = "副本生成后的本机修改"
	if _, err := st.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	current, err := a.ExportAll(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.BindRestoreGuardV1(ctx, current); err == nil {
		t.Fatal("同一请求重新绑定了本机版本")
	}
	if res, err := a.RestoreSnapshot(ctx, original, syncer.ApplyOpts{}); err == nil || res.Restored != 0 {
		t.Fatal("未能阻止过期覆盖", res)
	}
	if got, err := st.GetTask(task.ID); err != nil || got.Title != task.Title {
		t.Fatal("本机修改丢失", err)
	}
	// 新请求明确保护当前版本后，可以按原标识恢复。原请求不得通过重新读取自行更新授权。
	next := a.WithRestorePolicyV1(t.Context(), false)
	if err := a.BindRestoreGuardV1(next, current); err != nil {
		t.Fatal(err)
	}
	if res, err := a.RestoreSnapshot(next, original, syncer.ApplyOpts{}); err != nil || res.Restored != len(original) {
		t.Fatal("重新确认后恢复失败", res, err)
	}
	if got, err := st.GetTask(task.ID); err != nil || got.Title != "待修改" {
		t.Fatal("没有恢复指定版本", err)
	}
}
