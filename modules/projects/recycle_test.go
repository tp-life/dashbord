// 回收站回归只使用所有者的独立迁移库，覆盖前端实际路由、同步出站恢复和原关联保护。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// TestRecyclePlanMembership 以 t（*testing.T）管理隔离库，无返回值。
// 验证里程碑回收、迟到请求、换绑、部分登记失败及恢复。出现真实墓碑、重复登记或覆盖新关联时失败。
func TestRecyclePlanMembership(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "计划"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "一期"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "二期"})
	if err != nil {
		t.Fatal(err)
	}
	var tasks []*Task
	for _, title := range []string{"保留原归属", "改到二期"} {
		task, err := st.CreateTask(Task{ProjectID: p.ID, MilestoneID: m.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 临时回调接收通道、类型、标识与删除标记，固定返回账本故障以验证提交后的恢复。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("内部故障") })
	path := "milestones/" + m.ID + "/recycle?" + url.Values{"project_id": {p.ID}, "expected_updated_at": {m.UpdatedAt.Format(time.RFC3339Nano)}}.Encode()
	if w := taskRequest(t, st, http.MethodPost, path, nil); w.Code != 202 || strings.Contains(w.Body.String(), "内部故障") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := taskRequest(t, st, http.MethodPost, path, nil); w.Code != 409 {
		t.Fatal("回收请求重放", w.Code)
	}
	if err = st.requireRemovalReceipts(); err == nil {
		t.Fatal("未完成登记时仍允许导出")
	}
	wb.SetSyncHook(nil)
	for range 2 {
		if err = NewStore(wb).recoverRecycles(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].Deleted || rows[0].EntityID != m.ID {
		t.Fatal("回收应只登记原里程碑更新", err)
	}
	for i, task := range tasks {
		got, err := st.GetTask(task.ID)
		if err != nil || got.MilestoneID != "" || got.UpdatedAt.Equal(task.UpdatedAt) {
			t.Fatal("未隐藏归属或更新版本", err)
		}
		got.Title += "已编辑"
		if i == 1 {
			got.MilestoneID = other.ID
		}
		if _, err = st.UpdateTask(got.ID, *got); err != nil {
			t.Fatal(err)
		}
	}
	items, err := st.recycledPlan(t.Context(), p.ID, recycleCursor{})
	if err != nil || len(items) != 1 {
		t.Fatal(err, len(items))
	}
	item := items[0]
	if item.State.ExpiresAt.Sub(*item.State.RecycledAt) != 30*24*time.Hour {
		t.Fatal("保留期限不符")
	}
	rec, err := NewProjectsAdapter(st).ExportEntity(t.Context(), "milestone", m.ID, syncer.ExportOpts{})
	if err != nil || rec == nil || rec.Deleted || !strings.Contains(string(rec.Payload), item.State.Batch) {
		t.Fatal("单条导出缺失回收数据", err)
	}
	// 用另一台空设备还原快照。活动视图看不到回收的里程碑，但同步导出应保留任务的真实归属。
	records, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wb2, target := openTestProjectsStore(t)
	adapter := NewProjectsAdapter(target)
	if res, err := adapter.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil || res.Restored != len(records) {
		t.Fatal("回收快照还原不完整", res, err)
	}
	if restored, err := adapter.ExportEntity(t.Context(), "milestone", m.ID, syncer.ExportOpts{}); err != nil || restored == nil || restored.Hash != rec.Hash {
		t.Fatal("快照回收版本变化", err)
	}
	if view, err := target.GetTask(tasks[0].ID); err != nil || view.MilestoneID != "" {
		t.Fatal("快照还原暴露隐藏归属", err)
	}
	if rows, err := wb2.ListSyncOutbox(SyncModProjects); err != nil || len(rows) != 0 {
		t.Fatal("快照回写出站", err)
	}
	// 旧端墓碑没有批次证明，不能移除已保护对象。未知版本快照也不能覆盖当前可恢复状态。
	tombstone := syncer.ChangeRecord{EntityType: "milestone", EntityID: m.ID, Deleted: true}
	if res, err := adapter.ApplyRemote(t.Context(), tombstone, nil, syncer.ApplyOpts{}); err != nil || res.Conflict == nil || !res.NeedsPush {
		t.Fatal("旧墓碑未被拦截", err)
	}
	var incompatible projectMilestonePayload
	if err := json.Unmarshal(rec.Payload, &incompatible); err != nil || incompatible.Lifecycle == nil {
		t.Fatal("缺少生命周期", err)
	}
	incompatible.Lifecycle.Version++
	future, err := encodeProjectRecord("milestone", m.ID, incompatible)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{future}, syncer.ApplyOpts{}); err == nil {
		t.Fatal("未知版本未中止恢复")
	}
	if restored, err := target.recycledPlan(t.Context(), p.ID, recycleCursor{}); err != nil || len(restored) != 1 || restored[0].State.Batch != item.State.Batch {
		t.Fatal("原批次丢失", err)
	}
	body := map[string]any{"kind": item.Kind, "id": item.ID, "batch": "早期批次", "expected_updated_at": item.UpdatedAt}
	if w := taskRequest(t, st, http.MethodPost, p.ID+"/recycle/restore", body); w.Code != 409 {
		t.Fatal("旧批次误恢复", w.Code)
	}
	body["batch"] = item.State.Batch
	if w := taskRequest(t, st, http.MethodPost, p.ID+"/recycle/restore", body); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	// 旧窗口和冲突中心都不能凭恢复前的信息覆盖刚恢复的里程碑。
	stale := map[string]any{"project_id": p.ID, "title": "过期内容", "expected_updated_at": m.UpdatedAt}
	if w := taskRequest(t, st, http.MethodPut, "milestones/"+m.ID, stale); w.Code != http.StatusConflict {
		t.Fatal("旧草稿覆盖恢复结果", w.Code)
	}
	if err := st.recycleConflict(t.Context(), "milestone", m.ID); !errors.Is(err, errRemovalConflict) {
		t.Fatal("旧冲突再次回收已恢复项", err)
	}
	for i, want := range []string{m.ID, other.ID} {
		if got, err := st.GetTask(tasks[i].ID); err != nil || got.MilestoneID != want {
			t.Fatal("恢复改写后续归属", err)
		}
	}
}
