// 项目设备活动的隔离回归。只用本模块仓储及同步接口，禁止把事件表本身当作便携数据导出。
package projects

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/report"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestLocalPlanActivity 接收 t（独立测试环境），无返回值。重放、错误归属、可见性、当前标题或跨端边界失效时终止。
func TestLocalPlanActivity(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "计划活动"})
	if err != nil {
		t.Fatal(err)
	}
	req := activityRequest{Scope: "project", Source: "plan"}
	// 每次重新读取最新快照。传入仓储及期望行数，返回已授权投影，避免使用上一步的旧结果。
	read := func(st *Store, want int) []activityItem {
		t.Helper()
		rows, err := st.localActivity(ctx, p.ID, req)
		if err != nil || len(rows) != want {
			t.Fatalf("计划活动期望 %d 条，得到 %d 条，错误 %v", want, len(rows), err)
		}
		return rows
	}
	input := Task{Title: "即将更名", ProjectID: p.ID, Description: "禁止展示的旧正文"}
	op := uuid.NewString()
	task, created, err := s.createTaskOnce(input, op)
	if err != nil || !created {
		t.Fatal(err)
	}
	if _, again, err := s.createTaskOnce(input, op); err != nil || again {
		t.Fatal("重复创建", err)
	}
	read(s, 1)
	if hits, err := s.localActivity(ctx, p.ID, activityRequest{Scope: "project", Source: "task", Merged: true}); err != nil || len(hits) != 0 {
		t.Fatal("统一视图重复展示同次操作", err)
	}
	if err = s.MoveTasks(p.ID, TaskDoing, []string{task.ID}); err != nil {
		t.Fatal(err)
	}
	read(s, 2)
	changed, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed.Title = "最新标题"
	saved, err := s.UpdateTask(changed.ID, *changed)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range read(s, 2) {
		if row.Task != task.ID || row.ID == task.ID || !strings.Contains(row.Title, "最新标题") || strings.Contains(row.Title, "即将更名") || strings.Contains(row.Title, "旧正文") {
			t.Fatal(row)
		}
	}
	// 回收期间不能通过事件或关键词看到标题。恢复才重新可见，生命周期操作本身各记一次。
	if err = s.changeRecycle(ctx, "task", task.ID, removalVersion{p.ID, saved.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	read(s, 0)
	recycled, err := s.recycledPlan(ctx, p.ID, recycleCursor{})
	if err != nil || len(recycled) != 1 {
		t.Fatal(err)
	}
	if err = s.changeRecycle(ctx, "task", task.ID, removalVersion{p.ID, recycled[0].UpdatedAt}, recycled[0].State.Batch); err != nil {
		t.Fatal(err)
	}
	read(s, 4)
	m, err := s.CreateMilestone(Milestone{ProjectID: p.ID, Title: "阶段验收"})
	if err != nil {
		t.Fatal(err)
	}
	m.Done = true
	if _, err = s.UpdateMilestone(m.ID, *m); err != nil {
		t.Fatal(err)
	}
	read(s, 6)
	req.Query = "阶段验收"
	for _, item := range read(s, 2) {
		if item.Milestone != m.ID || item.Task != "" {
			t.Fatal("里程碑跳转位置不正确")
		}
	}
	req.Query = ""
	records, err := NewProjectsAdapter(s).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wb, remote := openTestProjectsStore(t)
	if _, err = NewProjectsAdapter(remote).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	read(remote, 0)
	if _, err = remote.GetTask(task.ID); err != nil {
		t.Fatal("恢复任务缺失", err)
	}
	if pending, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(pending) != 0 {
		t.Fatal("恢复产生回环", err)
	}
	// 恢复过的任务仍有回收保护，旧接口不得连带清空历史。物理清理的级联断言放在正式清理事务测试中。
	if err = s.DeleteTask(task.ID); err == nil {
		t.Fatal("旧接口绕过恢复保护")
	}
	read(s, 6)
	current, err := s.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeRecycle(ctx, "task", task.ID, removalVersion{p.ID, current.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	read(s, 2)
}

// TestPlanRiskEvidence 接收 t（测试环境），无返回值。风险重复计数、区间越界或把关闭当成原因解除时失败。
func TestPlanRiskEvidence(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "风险核对"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "阻塞任务"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []board.DependencyEdit{{Blocked: true}, {Blocked: true, Waiting: true}, {Waiting: true}, {}} {
		// 空数组显式保留无前置任务的选择，缺省字段不能代表删除全部依赖。
		cmd.IDs = []string{}
		task.DependencyEdit = &cmd
		task, err = s.UpdateTask(task.ID, *task)
		if err != nil {
			t.Fatal(err)
		}
	}
	window := report.Window{From: task.CreatedAt.Add(-time.Second), To: task.UpdatedAt.Add(time.Second)}
	rows := s.reportPlanActivity(ctx, p.ID, "", window)
	if len(rows) != 6 || !strings.Contains(rows[0].Title, "等待 1 次，退出 1 次") {
		t.Fatal(rows)
	}
	window.To = task.CreatedAt
	if rows = s.reportPlanActivity(ctx, p.ID, "", window); len(rows) != 1 || rows[0].ID != "" || !strings.Contains(rows[0].Title, "无法据此判断") {
		t.Fatal(rows)
	}
	before := board.TaskState{Status: TaskDoing, Waiting: true}
	after := before
	after.Status = TaskDone
	change := board.TaskChange(&before, after, false, true)
	if change.Risk != -1 || strings.Contains(change.Summary, "结束等待") {
		t.Fatal(change)
	}
}

// TestPlanActivityUpgradeAndRollback 接收 t（*testing.T，独占临时库），无返回值。
// 升级伪造旧事件、流水写入失败后任务仍变更、原请求重试重复记账时终止。
func TestPlanActivityUpgradeAndRollback(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, s := openProjectsAt(t, migrations[:35])
	p, err := s.CreateProject(Project{Name: "升级计划"})
	if err != nil {
		t.Fatal(err)
	}
	// 只使用 v35 真实列构造存量任务。单条语句在独立库内提交，迁移之前不调用新版任务写入路径。
	id := uuid.NewString()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err = s.db.Exec(`INSERT INTO projects_tasks(id,project_id,number,title,status,sort_order,created_at,updated_at)
      VALUES(?,?,1,'旧任务','todo',11,?,?)`, id, p.ID, at, at); err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	req := activityRequest{Source: "plan", Scope: "project"}
	if rows, err := s.localActivity(t.Context(), p.ID, req); err != nil || len(rows) != 0 {
		t.Fatal("旧任务不应产生本机事件", err)
	}
	// 用库级触发器模拟活动插入失败。不同连接均受同一约束，避免仅当前连接生效的临时触发器漏过写入。
	if _, err = s.db.Exec(`CREATE TRIGGER reject_plan_activity BEFORE INSERT ON projects_plan_activity
      BEGIN SELECT RAISE(ABORT,'activity unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err = s.MoveTasks(p.ID, TaskDoing, []string{id}); err == nil || !strings.Contains(err.Error(), "activity unavailable") {
		t.Fatal("写入故障未生效", err)
	}
	task, err := s.GetTask(id)
	if err != nil || task.Status != TaskTodo || !task.UpdatedAt.Equal(at) {
		t.Fatal("活动失败后任务没有回滚", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER reject_plan_activity"); err != nil {
		t.Fatal(err)
	}
	// 第一次成功提交，重复请求未改变状态，不能再生成事件。
	for range 2 {
		if err = s.MoveTasks(p.ID, TaskDoing, []string{id}); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := s.localActivity(t.Context(), p.ID, req); err != nil || len(rows) != 1 || rows[0].Task != id {
		t.Fatal("重试后的事件数量或归属异常", err)
	}
}
