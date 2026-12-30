// 任务研发关联仅在用户确认后写入。测试使用独立项目库，不读取真实平台凭据，也不触发平台写操作。
package projects

import (
	"strings"
	"testing"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/repository"
)

// TestTaskDevelopmentSelection 接收 t（临时数据库测试环境），无返回值。旧端丢失选择、自动验收或错误恢复时终止。
// 连续编辑均经公开任务写入事务，读取最新版本，避免用过期表单模拟用户主动清除。
func TestTaskDevelopmentSelection(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "研发任务"})
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{"branch:feat/x", "commit:" + strings.Repeat("a", 40), "review:https://git.example/o/r/pull/1", "ci:https://git.example/o/r/actions/runs/123"}
	row, err := st.CreateTask(Task{Title: "核对交付", ProjectID: p.ID, DevelopmentEdit: targets})
	if err != nil {
		t.Fatal(err)
	}
	before := row.details().Development
	if len(before) != 4 || row.Status != TaskTodo || row.details().Acceptance != "" {
		t.Fatal("关联不能替代验收", row)
	}
	row.Work = nil
	row.DevelopmentEdit = nil
	row.Description = "旧表单仅修改说明"
	row, err = st.UpdateTask(row.ID, *row)
	if err != nil || !before.SameSelection(row.details().Development) {
		t.Fatal("旧表单丢失已确认引用", err)
	}
	row.DevelopmentEdit = []string{}
	row, err = st.UpdateTask(row.ID, *row)
	if err != nil {
		t.Fatal(err)
	}
	cleared := row.details().Development
	for key := range before {
		if cleared[key].Version != 2 || cleared[key].Value != "" {
			t.Fatal("解除时应保留版本并清空原值", cleared)
		}
	}
	restored, err := cleared.Restore(before)
	if err != nil || !restored.Merge(cleared).SameSelection(before) {
		t.Fatal("快照重放不能恢复全部目标", err)
	}
}

// TestTaskPlatformIdentity 接收 t（领域测试环境），无返回值。来源串用、平台改名后重复关联或合并结果取决于顺序时失败。
func TestTaskPlatformIdentity(t *testing.T) {
	id := repository.DevelopmentID("review", "p", "gitlab", "https://EXAMPLE.com:443/", 11, 12)
	if id == "" || id != repository.DevelopmentID("review", "p", "gitlab", "https://example.com", 11, 12) ||
		id == repository.DevelopmentID("ci", "p", "gitlab", "https://example.com", 11, 12) ||
		id == repository.DevelopmentID("review", "p", "gitlab", "https://example.com", 13, 12) ||
		id == repository.DevelopmentID("review", "p", "gitlab", "https://other.example", 11, 12) {
		t.Fatal("来源身份没有正确隔离")
	}
	key := "review:" + id
	first, last := key+":https://example.com/old/r/merge_requests/7", key+":https://example.com/new/r/merge_requests/7"
	var empty board.Development
	a, err := empty.Select([]string{first})
	if err != nil {
		t.Fatal(err)
	}
	b, err := empty.Select([]string{last})
	if err != nil || !a.Merge(b).SameSelection(b.Merge(a)) {
		t.Fatal("并发确认未收敛", err)
	}
	updated, err := a.Select([]string{last})
	if err != nil || len(updated) != 1 || updated[key].Version != 3 || updated[key].Value != last {
		t.Fatal("仓库改名应更新同一对象", err, updated)
	}
	for _, invalid := range [][]string{{first, last}, {"branch:../path"}, {"commit:abc123"}, {"ci:file:///tmp/build"}, {"review:https://a:b@example.org/p/1"}, {"ci:https://example.org/r?token=secret"}, {"branch:https://example.org/r#secret"}} {
		if _, err := empty.Select(invalid); err == nil {
			t.Fatal("错误接受无效目标", invalid)
		}
	}
}
