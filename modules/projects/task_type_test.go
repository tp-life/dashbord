// 任务分类兼容性覆盖工作区接口、旧表单及便携记录。只使用项目自己的隔离数据库。
package projects

import (
	"encoding/json"
	"net/http"
	"testing"

	"dashbord/modules/projects/domain/board"
	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestTaskTypeInputs 接收 t（*testing.T，隔离库和路由上下文），无返回值。
// 分类无法筛选、旧编辑抹去分类、同操作号改变类型被误认成重试，或未知分类可保存时失败。
func TestTaskTypeInputs(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "任务分类"})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []board.TaskType{"", "feature", "bug", "improvement", "refactor", "research", "docs", "ops"} {
		task, err := st.CreateTask(Task{ProjectID: p.ID, TaskType: kind, Title: "同名任务"})
		if kind == "" {
			kind = board.General
		}
		if err != nil || task.TaskType != kind {
			t.Fatalf("保存类型 %q 失败 %v", kind, err)
		}
		// 老页面只修改标题，缺字段不能等同于选择通用。
		updated, err := st.UpdateTask(task.ID, Task{Title: "修改标题"})
		if err != nil || updated.TaskType != kind {
			t.Fatalf("旧表单清除了类型 %q %v", kind, err)
		}
		w := taskRequest(t, st, http.MethodGet, "tasks?task_type="+string(kind), nil)
		var result struct{ Tasks []Task }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Tasks) != 1 || result.Tasks[0].ID != task.ID {
			t.Fatalf("按类型 %q 筛选错误", kind)
		}
	}
	if w := taskRequest(t, st, http.MethodGet, "tasks?task_type=future", nil); w.Code != http.StatusBadRequest {
		t.Fatal("未知分类不能退回全部任务")
	}
	req := taskDraftRequest{Project: p.ID, Operation: uuid.NewString(), Input: draftTaskInput{Title: "原操作", TaskType: "bug"}}
	if _, created, err := st.saveTaskDraft(req); err != nil || !created {
		t.Fatal("新建草稿失败", err)
	}
	req.Input.TaskType = "docs"
	if _, _, err = st.saveTaskDraft(req); err == nil {
		t.Fatal("修改分类后仍补发原操作回执")
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "未知类型", TaskType: "future"}); err == nil {
		t.Fatal("未知类型已落库")
	}
}

// TestLegacyTaskTypeAndRestore 接收 t（*testing.T，临时库），无返回值。
// 旧设备修改标题不应清除分类。单条导出、旧格式合并、快照还原或未知类型拦截不符合预期时失败。
func TestLegacyTaskTypeAndRestore(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "历史分类"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{Title: "原标题", ProjectID: p.ID, TaskType: "bug"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	row, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || row == nil || row.FieldHLCs["h:task_type"] == "" {
		t.Fatal("未导出任务类型版本", err)
	}
	base := &wbstore.SyncState{BaseHash: row.Hash, BaseHLC: "1800000000000-00001-first", FieldHLCs: row.FieldHLCs}
	old := toTaskPayload(*task)
	old.Title, old.TaskType = "旧端标题", ""
	rec := *row
	rec.HLC, rec.BaseHLC, rec.FieldHLCs = "1800000001000-00001-old", base.BaseHLC, nil
	rec.Payload, rec.Hash = syncer.MarshalAndHash(old)
	res, err := a.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{LocalDeviceID: "first"})
	if err != nil || !res.NeedsPush || res.Conflict != nil {
		t.Fatal("缺少分类的旧端编辑未安全合并", err)
	}
	got, err := st.GetTask(task.ID)
	if err != nil || got.TaskType != "bug" || got.Title != old.Title {
		t.Fatal("丢失原有类型或新标题", err)
	}
	got.TaskType = board.General
	if _, err = st.UpdateTask(got.ID, *got); err != nil {
		t.Fatal(err)
	}
	if _, err = a.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{*row}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, err = st.GetTask(task.ID); err != nil || got.TaskType != "bug" || got.Title != task.Title {
		t.Fatal("快照没有还原分类与标题", err)
	}
	old.TaskType = "future"
	rec.Payload, rec.Hash = syncer.MarshalAndHash(old)
	if _, err = snapshotTask(rec); err == nil {
		t.Fatal("未知类型不应允许恢复")
	}
}
