// 任务明细用例仅依赖项目自己的迁移与领域规则，不访问其他模块。
package projects

import (
	"errors"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/google/uuid"
)

// TestTaskParentAndCompletion 接收 t（*testing.T，隔离迁移库），无返回值。
// 覆盖外项目、自引用、第三层、过期例外、拖动和旧编辑。父级完成后子任务和检查项必须仍可独立处理。
func TestTaskParentAndCompletion(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "计划"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(Project{Name: "另一个项目"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.CreateTask(Task{ProjectID: p.ID, Title: "报告", Work: &board.Work{Checks: board.Checklist{"a": {Text: "核对", Revision: 99}}}})
	if err != nil || parent.details().Checks["a"].Revision != 1 {
		t.Fatal("不应接受用户提供的版本", err)
	}
	child, err := s.CreateTask(Task{ProjectID: p.ID, Title: "转换文件", Work: &board.Work{ParentID: parent.ID, Estimate: 3, Acceptance: "已生成样例"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []Task{
		{ProjectID: p.ID, Title: "第三层", Work: &board.Work{ParentID: child.ID}},
		{ProjectID: other.ID, Title: "跨项目", Work: &board.Work{ParentID: parent.ID}},
	} {
		if _, err = s.CreateTask(input); err == nil {
			t.Fatal("允许非法父级")
		}
	}
	for _, id := range []string{parent.ID, child.ID} {
		if _, err = s.UpdateTask(parent.ID, Task{Title: "移动父级", Work: &board.Work{ParentID: id}}); err == nil {
			t.Fatal("允许自引用或循环")
		}
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{parent.ID}); !errors.Is(err, board.ErrUnfinished) {
		t.Fatal("拖动绕过了未完成事项", err)
	}
	// 旧端只改标题，没有提供工作明细。保留父级、估算和验收，同时使之前的子项确认失效。
	updated, err := s.UpdateTask(child.ID, Task{Title: "转换文档"})
	if err != nil || updated.details().ParentID != parent.ID || updated.details().Estimate != 3 || updated.details().Acceptance != "已生成样例" {
		t.Fatal("旧表单丢失明细", err)
	}
	parent.Status = TaskDone
	parent.ConfirmUnfinished = []board.Pending{{Kind: "check", ID: "a", Text: "核对"}, {Kind: "task", ID: child.ID, Text: child.Title, Version: child.UpdatedAt.UTC().Format(time.RFC3339Nano)}}
	if _, err = s.UpdateTask(parent.ID, *parent); !errors.Is(err, board.ErrUnfinished) {
		t.Fatal("错误接受陈旧清单", err)
	}
	parent.ConfirmUnfinished[1] = board.Pending{Kind: "task", ID: updated.ID, Text: updated.Title, Version: updated.UpdatedAt.UTC().Format(time.RFC3339Nano)}
	finished, err := s.UpdateTask(parent.ID, *parent)
	if err != nil || finished.DoneAt == nil || finished.details().Checks["a"].Done || len(finished.ConfirmUnfinished) != 0 {
		t.Fatal("错误处理例外", err)
	}
	if got, err := s.GetTask(child.ID); err != nil || got.Status == TaskDone || got.DoneAt != nil {
		t.Fatal("父项完成改变了子任务", err)
	}
}

// TestTaskWorkDraftReplay 接收 t（*testing.T，独立任务草稿），无返回值。重放不能递增版本，恢复与合并不能复活删除项。
func TestTaskWorkDraftReplay(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "检查项变更"})
	if err != nil {
		t.Fatal(err)
	}
	req := taskDraftRequest{Project: p.ID, Operation: uuid.NewString(), Input: draftTaskInput{Title: "发布", Work: &board.Work{Checks: board.Checklist{"a": {Text: "构建"}, "b": {Text: "签收", Position: 1}}}}}
	old, created, err := s.saveTaskDraft(req)
	if err != nil || !created {
		t.Fatal(err)
	}
	req.Operation, req.Target, req.Expected = uuid.NewString(), old.ID, &old.UpdatedAt
	req.Input.Work = &board.Work{Checks: board.Checklist{"b": {Text: "签收", Done: true}}}
	current, changed, err := s.saveTaskDraft(req)
	if err != nil || !changed {
		t.Fatal(err)
	}
	again, changed, err := s.saveTaskDraft(req)
	if err != nil || changed || !again.UpdatedAt.Equal(current.UpdatedAt) {
		t.Fatal("补领回执时重复写入", err)
	}
	checks := again.details().Checks
	if !checks["a"].Deleted || checks["a"].Text != "" || checks["a"].Revision != 2 || !checks["b"].Done || checks["b"].Revision != 2 {
		t.Fatal("检查项版本或删除历史错误")
	}
	before, err := encodeProjectRecord("task", old.ID, toTaskPayload(*old))
	if err != nil {
		t.Fatal(err)
	}
	after, err := encodeProjectRecord("task", current.ID, toTaskPayload(*current))
	if err != nil {
		t.Fatal(err)
	}
	restored, err := keepLocalHistory(before, after)
	if err != nil {
		t.Fatal(err)
	}
	body, err := snapshotTask(restored)
	if err != nil || body.Checks["a"].Deleted || body.Checks["a"].Revision != 3 || body.Checks["b"].Done {
		t.Fatal("局部恢复没有形成明细的新版本", err)
	}
}

// TestCheckConflicts 接收 t（*testing.T，纯规则断言），无返回值。竞争项必须保留两版，独立新增项出现在两个选择中。
func TestCheckConflicts(t *testing.T) {
	a := board.Checklist{"a": {Text: "本机增加", Revision: 1}, "x": {Deleted: true, Revision: 2}}
	b := board.Checklist{"b": {Text: "远端增加", Revision: 1}, "x": {Text: "远端修改", Revision: 2}}
	left, right, conflict := a.Merge(b)
	if !conflict || len(left) != 3 || len(right) != 3 || !left["x"].Deleted || right["x"].Text != "远端修改" {
		t.Fatal("检查项竞争丢失候选")
	}
	resolved, err := left.Decide(left, right)
	if err != nil || resolved["x"].Revision != 3 || resolved["a"].Revision != 1 {
		t.Fatal("保留当前项必须只推进争议版本", err)
	}
	if _, _, again := resolved.Merge(right); again {
		t.Fatal("远端重放重新触发已处理的争议")
	}
	if _, _, conflict = left.Merge(board.Checklist{"x": {Text: "旧版", Revision: 1}}); conflict {
		t.Fatal("迟到的旧版造成重复冲突")
	}
}
