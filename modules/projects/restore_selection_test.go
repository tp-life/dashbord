// 局部恢复只使用项目自有迁移和端口。外部记录仅模拟不透明信封，不依赖部署模块的私有数据结构。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// TestSelectiveRestoreHistory 接收 t（*testing.T）创建项目与回收任务。无返回值。
// 缺少部署所有者却允许整模块提交、局部选择扩大范围、覆盖回收批次或泄露正文时失败。
func TestSelectiveRestoreHistory(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "应用"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "旧标题", Description: "隐藏正文"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	ctx := a.WithRestorePolicyV1(t.Context(), false)
	source, err := a.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	external, err := encodeProjectRecord("deployment", "external", map[string]string{"opaque": "外部记录"})
	if err != nil {
		t.Fatal(err)
	}
	source = append(source, external)
	// 模拟本机已经回收同一任务。使用所有者的正常版本校验路径，避免自行构造生命周期字段。
	if err := st.changeRecycle(ctx, "task", task.ID, removalVersion{project: p.ID, updated: task.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	current, err := a.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := a.PreviewRestoreV1(ctx, source, current, false)
	var full recovery.Report
	if err != nil || json.Unmarshal(data, &full) != nil || len(full.Blockers) == 0 {
		t.Fatal("部署所有者缺席时不能恢复整模块", err)
	}
	page, err := a.RestoreOptionsV1(ctx, source, "旧标题", 0, 1)
	var options struct{ Items []restoreOption }
	if err != nil || json.Unmarshal(page, &options) != nil || len(options.Items) != 1 || strings.Contains(string(page), "隐藏正文") || strings.Contains(string(page), "外部记录") {
		t.Fatal("候选范围或脱敏有误", err)
	}
	selected, _, err := a.SelectRestoreV1(ctx, source, current, options.Items[0].Ref)
	if err != nil || len(selected) != 1 || selected[0].EntityID != task.ID {
		t.Fatal("局部选择未限定到任务", err)
	}
	var payload projectTaskPayload
	if json.Unmarshal(selected[0].Payload, &payload) != nil || payload.Lifecycle == nil || payload.Lifecycle.RecycledAt == nil {
		t.Fatal("局部恢复撤销了新的回收操作")
	}
	data, err = a.PreviewRestoreV1(ctx, selected, current, false)
	var partial recovery.Report
	if err != nil || json.Unmarshal(data, &partial) != nil || len(partial.Blockers) != 0 {
		t.Fatal("缺席的外部所有者不应阻塞独立任务", err)
	}
	// 同一恢复会话不能重选，也不能用备份中未经合成的同一任务撤销本机回收。
	if _, _, err := a.SelectRestoreV1(ctx, source, current, options.Items[0].Ref); !errors.Is(err, errRestorePending) {
		t.Fatal("已绑定的恢复范围被替换", err)
	}
	if err := a.BindRestoreGuardV1(ctx, current); err != nil {
		t.Fatal(err)
	}
	// 接收 context.Context，返回本次本机保护副本，无读取错误。验证拒绝发生在写事务之前。
	read := func(context.Context) ([]syncer.ChangeRecord, error) { return current, nil }
	if err := a.ArmRestoreV1(ctx, "guard", true, read, nil); err != nil {
		t.Fatal(err)
	}
	payload.Title = "未经确认的内容"
	other, err := encodeProjectRecord("task", task.ID, payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{other.Hash, selected[0].Hash} {
		other.Hash = hash
		if _, err := a.RestoreSnapshot(ctx, []syncer.ChangeRecord{other}, syncer.ApplyOpts{}); !errors.Is(err, errRestorePending) {
			t.Fatal("同一身份的其他正文通过局部恢复", err)
		}
	}
	if id, checkpoint, err := a.PendingRestoreV1(ctx); err != nil || id != "" || checkpoint != "" {
		t.Fatal("拒绝恢复后不应暂停同步", err)
	}
}

// TestSelectiveRestoreMixedCaseHistory 接收 t（*testing.T，纯载荷测试），无返回值。
// 历史设备可能使用不同大小写的字段名。正文可以回退，来源中的回收批次和创建时间不能取代本机历史。
func TestSelectiveRestoreMixedCaseHistory(t *testing.T) {
	source := syncer.ChangeRecord{EntityType: "milestone", EntityID: "m", Payload: json.RawMessage(
		`{"project_id":"p","title":"原文","Lifecycle":{"version":1,"revision":2,"batch":"old"},"Created_At":"2020-01-01T00:00:00Z"}`)}
	local := syncer.ChangeRecord{EntityType: "milestone", EntityID: "m", Payload: json.RawMessage(
		`{"project_id":"p","title":"本机","CREATED_AT":"2026-01-01T00:00:00Z"}`)}
	selected, err := keepLocalHistory(source, local)
	if err != nil {
		t.Fatal(err)
	}
	m, err := snapshotMilestone(selected)
	if err != nil || m.Title != "原文" || m.Lifecycle != nil || m.CreatedAt.Year() != 2026 {
		t.Fatal("局部恢复接受了来源的回收批次或创建时间", err)
	}
}
