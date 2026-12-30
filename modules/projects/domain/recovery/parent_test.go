// 任务父级恢复仅使用项目领域记录，不需要 SQLite 或外部同步引擎。
package recovery

import "testing"

// TestParentSelection 接收 t（*testing.T，恢复计划断言），无返回值。误覆盖已有父项或遗漏必要归属时失败。
func TestParentSelection(t *testing.T) {
	project := Item{Key: Key{"project", "p"}}
	milestone := Item{Key: Key{"milestone", "m"}, Project: "p"}
	parent := Item{Key: Key{"task", "parent"}, Project: "p", Milestone: "m", Number: 1}
	child := Item{Key: Key{"task", "child"}, Project: "p", ParentTask: "parent", Number: 2}
	source := []Item{project, milestone, parent, child}
	plan, err := Select(child.Key, source, nil)
	if err != nil || !plan.Write[parent.Key] || !plan.Write[milestone.Key] || !plan.Write[child.Key] {
		t.Fatal("没有补齐父任务及其里程碑", err)
	}
	plan, err = Select(child.Key, source, []Item{project, parent, milestone})
	if err != nil || !plan.Reuse[parent.Key] || plan.Write[parent.Key] || plan.Write[milestone.Key] {
		t.Fatal("单项恢复覆盖已有父任务", err)
	}
	// 仅改父级也要复核所有未选中的本机子级，否则一次合法单项恢复可能在合成图中制造第三层。
	parent.ParentTask = "root"
	root := Item{Key: Key{"task", "root"}, Project: "p", Number: 3}
	report, err := CompareSelection([]Item{parent}, []Item{project, milestone, child, root}, false)
	if err != nil || len(report.Blockers) == 0 {
		t.Fatal("未阻止恢复产生的第三层", err)
	}
	report, err = Compare([]Item{project, child}, nil, false)
	if err != nil || len(report.Blockers) != 0 || len(report.Notices) == 0 {
		t.Fatal("父任务未到达时应保留弱引用并提示", err)
	}
}
