// 交付核验使用临时 Git 仓库和项目数据库。手工采纳前只读，分支切换与合并后重扫都没有独立的推进权限。
package projects

import (
	"fmt"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// TestDeliveryRequiresTargetBranch 接收 t（隔离的项目和仓库），无返回值。未进入目标、未验收、分支漂移或重开后复用都应拒绝。
func TestDeliveryRequiresTargetBranch(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := newFixtureRepo(t)
	project, err := st.CreateProject(Project{Name: "交付核验"})
	if err != nil {
		t.Fatal(err)
	}
	branch := "main"
	project, err = st.UpdateProjectMeta(project.ID, ProjectMeta{DefaultBranch: &branch, LocalDir: &dir})
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.CreateTask(Task{ProjectID: project.ID, Title: "核验目标分支"})
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "checkout", "-b", "topic")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", fmt.Sprintf("closes task:%d", row.Number))
	sha := fixtureGit(t, dir, "rev-parse", "HEAD")
	row.DevelopmentEdit = []string{"commit:" + sha}
	row, err = st.UpdateTask(row.ID, *row)
	if err != nil {
		t.Fatal(err)
	}
	// 先填写验收再核对，确保拒绝原因来自可达性，避免其他保护条件让测试误通过。
	row.Work.Acceptance = "已人工确认"
	row, err = st.UpdateTask(row.ID, *row)
	if err != nil {
		t.Fatal(err)
	}
	// 与正式预览使用同一份项目列定义。传入空布局会回退到旧三列，确认时的列名与新项目不符。
	// 读取无须写锁，提交时仍在事务内复查列和版本，避免覆盖预览后的看板修改。
	layout, err := readBoard(st.db, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = inspectDelivery(t.Context(), project, row, layout, sha); err == nil {
		t.Fatal("仅检出来源分支就允许关闭")
	}
	fixtureGit(t, dir, "checkout", "main")
	fixtureGit(t, dir, "merge", "--ff-only", "topic")
	proof, err := inspectDelivery(t.Context(), project, row, layout, sha)
	if err != nil || proof.Column.Semantic != "done" {
		t.Fatal("目标分支上的明确请求未识别", proof, err)
	}
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "new head")
	fresh, err := inspectDelivery(t.Context(), project, row, layout, sha)
	if err != nil || proof.same(fresh) {
		t.Fatal("目标分支前进后仍接受旧预览", err)
	}
	row.Status = TaskDone
	saved, err := st.updateTaskWithDelivery(row.ID, *row, &row.UpdatedAt, &fresh)
	if err != nil || saved.Status != TaskDone || saved.ClosedByCommit != sha || saved.details().Deliveries[sha] != fresh.Choice {
		t.Fatal("未保存交付依据", saved, err)
	}
	saved.Status = TaskTodo
	saved, err = st.UpdateTask(saved.ID, *saved)
	if err != nil || saved.details().CanReviewCommit(sha) || saved.ClosedByCommit != "" {
		t.Fatal("重开后复用历史请求", err)
	}
}

// TestDeliveryWorkflow 接收 t（领域断言环境），无返回值。未保存的引用、缺少目标列或验收结果不得被其他信号替代。
func TestDeliveryWorkflow(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	var work board.Work
	choice := board.Delivery{Intent: "fixes", Branch: "main"}
	if work.CanReviewCommit(sha) {
		t.Fatal("未保存关联")
	}
	refs, err := work.Development.Select([]string{"commit:" + sha})
	if err != nil {
		t.Fatal(err)
	}
	work.Development = refs
	if _, err = work.DeliveryTarget(nil, board.Location{}, TaskTodo, sha, choice); err == nil {
		t.Fatal("缺少待验证列却允许推进")
	}
	layout := board.Layout{{ID: "todo", Name: "待办", Semantic: "backlog"}, {ID: "verify", Name: "待验证", Semantic: "verify"}, {ID: "done", Name: "完成", Semantic: "done"}}
	if target, err := work.DeliveryTarget(layout, board.Location{}, TaskTodo, sha, choice); err != nil || target.ID != "verify" {
		t.Fatal("未定位待验证列", target, err)
	}
	choice.Intent = "closes"
	if _, err = work.DeliveryTarget(layout, board.Location{}, TaskTodo, sha, choice); err == nil {
		t.Fatal("未验收就允许关闭")
	}
}
