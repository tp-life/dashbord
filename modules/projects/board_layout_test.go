// 本文件覆盖旧布局、同状态跨列移动、预览失效及重开，使用项目模块自己的迁移数据库。
package projects

import (
	"errors"
	"slices"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// TestBoardPositionAndReopen 接收 t（*testing.T，隔离库），无返回值。
// 若跨列定位误用邻列锚点、忘记最后的工作列或移动时改动无关卡片，则立即终止。
func TestBoardPositionAndReopen(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "发布"})
	if err != nil {
		t.Fatal(err)
	}
	layout, err := readBoard(s.db, p.ID)
	if err != nil || len(layout) != 5 {
		t.Fatal("新项目没有五列", err)
	}
	a, err := s.CreateTask(Task{ProjectID: p.ID, Title: "待核验", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateTask(Task{ProjectID: p.ID, Title: "实现", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	in := taskPositionRequest{ID: a.ID, UpdatedAt: a.UpdatedAt, From: TaskDoing, To: TaskDoing, FromColumn: "doing", ToColumn: "verify", AnchorID: b.ID, AnchorVersion: b.UpdatedAt}
	if _, err = s.positionTask(t.Context(), p.ID, in); !errors.Is(err, errTaskConflict) {
		t.Fatal("使用了同状态其他列的锚点", err)
	}
	in = taskPositionRequest{ID: a.ID, UpdatedAt: a.UpdatedAt, From: TaskDoing, To: TaskDoing, FromColumn: "doing", ToColumn: "verify"}
	if n, err := s.positionTask(t.Context(), p.ID, in); err != nil || n != 1 {
		t.Fatal("同序号跨列被当成原地放下", err)
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	done, err := s.GetTask(a.ID)
	if err != nil || done.ReturnID != "verify" || done.DoneAt == nil {
		t.Fatal("没有记住待验证列", err)
	}
	done.Status = TaskDoing
	reopened, err := s.UpdateTask(a.ID, *done)
	if err != nil || reopened.ColumnID != "verify" || reopened.DoneAt != nil || reopened.ReturnID != "" {
		t.Fatal("重开错误", err)
	}
	if other, err := s.GetTask(b.ID); err != nil || !other.UpdatedAt.Equal(b.UpdatedAt) {
		t.Fatal("修改了邻列", err)
	}
}

// TestBoardRemovalPreview 接收 t（*testing.T，独立项目），无返回值。移除前必须确认当前任务集合及版本，旧预览不得部分提交。
func TestBoardRemovalPreview(t *testing.T) {
	_, s := openTestProjectsStore(t)
	project, err := s.CreateProject(Project{Name: "列管理"})
	if err != nil {
		t.Fatal(err)
	}
	layout, err := readBoard(s.db, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: project.ID, Title: "整理"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := boardCommand{Expected: layout, Columns: slices.Clone(layout[1:]), Mapping: map[string]string{"todo": "ready"}}
	preview, err := s.changeBoard(project.ID, cmd)
	if err != nil || preview.Saved || preview.Counts["todo"] != 1 || preview.Token == "" {
		t.Fatal("没有包含待规划任务", err)
	}
	cmd.Confirm = preview.Token
	task.Title = "预览后编辑"
	if _, err = s.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	if _, err = s.changeBoard(project.ID, cmd); !errors.Is(err, errTaskConflict) {
		t.Fatal("未拒绝旧确认", err)
	}
	cmd.Confirm = ""
	preview, err = s.changeBoard(project.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Confirm = preview.Token
	if result, err := s.changeBoard(project.ID, cmd); err != nil || !result.Saved {
		t.Fatal("确认失败", err)
	}
	if moved, err := s.GetTask(task.ID); err != nil || moved.ColumnID != "ready" || moved.Status != TaskTodo || moved.Title != task.Title {
		t.Fatal("映射时改动了正文或工作状态", err)
	}
}

// TestLegacyBoardAndFallback 接收 t（*testing.T，领域规则断言），无返回值。旧项目不能隐式增列，原列失效应回到同语义。
func TestLegacyBoardAndFallback(t *testing.T) {
	legacy, err := decodeBoard("null")
	if err != nil || len(legacy.Columns()) != 3 || legacy.Resolve("", TaskTodo).ID != "todo" {
		t.Fatal("历史项目列被改变", err)
	}
	next := append(legacy.Columns(), board.Column{ID: "qa", Name: "复核", Semantic: "verify"})
	if next.Reopen(board.Location{ReturnID: "removed", ReturnSemantic: "verify"}).ID != "qa" {
		t.Fatal("没有按原语义重开")
	}
	next[0].Semantic = "done"
	if err = legacy.Replacement(next, nil); err == nil {
		t.Fatal("更名不能改变原列语义")
	}
}

// TestBoardMigrationFromRequirements 接收 t（*testing.T，v23 隔离库），无返回值。
// 旧任务与旧项目一起跨过两次迁移，完成时间、位置、便携摘要对应的缺省值均应保留。
func TestBoardMigrationFromRequirements(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, s := openProjectsAt(t, migrations[:23])
	project, err := s.CreateProject(Project{Name: "历史三列"})
	if err != nil {
		t.Fatal(err)
	}
	// 仅构造升级前的真实列，避免用新版仓储写入旧表。此时没有其他连接操作测试库。
	_, err = s.db.Exec(`INSERT INTO projects_tasks(id,project_id,number,title,status,sort_order,created_at,updated_at,done_at)
 VALUES('legacy',?,1,'已发布','done',11,'2026-01-01','2026-02-01','2026-02-01')`, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule("projects", migrations); err != nil {
		t.Fatal(err)
	}
	layout, err := readBoard(s.db, project.ID)
	if err != nil || layout != nil || len(layout.Columns()) != 3 {
		t.Fatal("旧项目被静默增列", err)
	}
	task, err := s.GetTask("legacy")
	if err != nil || task.Work != nil || task.ColumnID != "" || task.SortOrder != 11 || task.DoneAt == nil || !task.UpdatedAt.Equal(*task.DoneAt) {
		t.Fatal("升级改写了历史任务", err)
	}
}

// TestSharedWorkColumn 接收 t（*testing.T，隔离项目），无返回值。合并工作列后允许跨原状态定位，不能改变邻居的状态。
func TestSharedWorkColumn(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "两列"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := readBoard(s.db, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	inProgress, err := s.CreateTask(Task{ProjectID: p.ID, Title: "处理中", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	cmd := boardCommand{Expected: old, Columns: board.Layout{old.Find("todo"), old.Find("done")}, Mapping: map[string]string{"doing": "todo", "ready": "todo", "verify": "todo"}}
	preview, err := s.changeBoard(p.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Confirm = preview.Token
	if _, err = s.changeBoard(p.ID, cmd); err != nil {
		t.Fatal(err)
	}
	anchor, err := s.GetTask(inProgress.ID)
	if err != nil || anchor.Status != TaskDoing || anchor.ColumnID != "todo" {
		t.Fatal("合并工作列时改动了实际状态", err)
	}
	newTask, err := s.CreateTask(Task{ProjectID: p.ID, Title: "待办"})
	if err != nil || newTask.SortOrder <= anchor.SortOrder {
		t.Fatal("追加位置未考虑混合列", err)
	}
	in := taskPositionRequest{ID: newTask.ID, UpdatedAt: newTask.UpdatedAt, From: TaskTodo, To: TaskTodo, FromColumn: "todo", ToColumn: "todo", AnchorID: anchor.ID, AnchorVersion: anchor.UpdatedAt}
	if _, err = s.positionTask(t.Context(), p.ID, in); err != nil {
		t.Fatal(err)
	}
	if row, err := s.GetTask(anchor.ID); err != nil || row.Status != TaskDoing || row.DoneAt != nil {
		t.Fatal("重排改变了其他任务状态", err)
	}
}
