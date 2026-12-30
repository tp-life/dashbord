// 需求回归使用项目模块自己的数据库和用例，覆盖请求重放、并发编辑、回收及拆解的原子性。
package projects

import (
	"errors"
	"maps"
	"testing"

	"dashbord/modules/projects/domain/requirement"
	"github.com/google/uuid"
)

// TestRequirementVersions 接收 t（*testing.T，隔离库生命周期），无返回值。错误关联、陈旧覆盖和重复建任务都会使测试失败。
func TestRequirementVersions(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "交付"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(Project{Name: "外部项目"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.CreateTask(Task{ProjectID: other.ID, Title: "外部任务"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := requirementCommand{Content: requirement.Content{Title: "导出报告", Criteria: "核对字段"}, Operation: uuid.NewString(), Tasks: []string{foreign.ID}}
	if _, _, err = s.saveRequirement(t.Context(), p.ID, cmd); !errors.Is(err, errRequirementConflict) {
		t.Fatal("允许跨项目关联", err)
	}
	cmd.Tasks = []string{}
	row, created, err := s.saveRequirement(t.Context(), p.ID, cmd)
	if err != nil || !created {
		t.Fatal(err)
	}
	retry, changed, err := s.saveRequirement(t.Context(), p.ID, cmd)
	if err != nil || changed || retry.ID != row.ID || !row.UpdatedAt.Equal(retry.UpdatedAt) {
		t.Fatal("重复提交改变需求版本", err)
	}
	candidate := Task{ProjectID: p.ID, Title: "转换文件", TaskType: "feature"}
	operation := uuid.NewString()
	first, created, err := s.createPlanTask(candidate, operation, row.ID)
	if err != nil || !created {
		t.Fatal(err)
	}
	again, created, err := s.createPlanTask(candidate, operation, row.ID)
	if err != nil || created || again.ID != first.ID {
		t.Fatal("候选重放失败", err)
	}
	// 拆解已推进需求版本，旧窗口仍带空集合。不能让陈旧表单覆盖新关系。
	cmd.ID, cmd.Expected, cmd.Conclusion = row.ID, &row.UpdatedAt, "已验收"
	if _, _, err = s.saveRequirement(t.Context(), p.ID, cmd); !errors.Is(err, errRequirementConflict) {
		t.Fatal("未阻止陈旧编辑", err)
	}
	rows, err := readRequirements(s.db, p.ID, false)
	if err != nil || len(rows) != 1 || rows[0].Links[first.ID] != 1 {
		t.Fatal("任务与关联未一起提交", err)
	}
	if err = s.changeRecycle(t.Context(), "requirement", row.ID, removalVersion{project: p.ID, updated: rows[0].UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.createPlanTask(candidate, uuid.NewString(), row.ID); !errors.Is(err, errRequirementConflict) {
		t.Fatal("回收后仍能拆解", err)
	}
	tasks, err := s.ListTasks(TaskFilter{ProjectID: p.ID})
	if err != nil || len(tasks) != 1 || tasks[0].ID != first.ID {
		t.Fatal("回收误删任务或拆解产生孤立任务", err)
	}
}

// TestRequirementLinkHistory 接收 t（*testing.T，关系历史断言），无返回值。合并方向、重放或局部还原导致解绑丢失时失败。
func TestRequirementLinkHistory(t *testing.T) {
	a, b := requirement.Links{"old": 2, "a": 1}, requirement.Links{"old": 1, "b": 1}
	both := a.Merge(b)
	if !maps.Equal(both, b.Merge(a)) || !maps.Equal(both, requirement.Links{"old": 2, "a": 1, "b": 1}) {
		t.Fatal("离线关联未收敛")
	}
	restored, err := both.Restore(b)
	if err != nil || !maps.Equal(restored, requirement.Links{"old": 3, "a": 2, "b": 1}) || !maps.Equal(both.Merge(restored), restored) {
		t.Fatal("局部恢复被历史版本覆盖", err)
	}
}
