// 局部恢复的范围与关联测试。只使用稳定身份，不依赖存储、网络或部署所有者。
package recovery

import "testing"

// TestSelectPlanItem 接收 t（*testing.T）验证已有父项复用、缺失父项补齐和归属限制。
// 无返回值。来源缺项被本机数据掩盖、父项被意外覆盖或整模块核对规则被放宽时失败。
func TestSelectPlanItem(t *testing.T) {
	p := Item{Key: Key{"project", "p"}}
	m := Item{Key: Key{"milestone", "m"}, Project: p.ID}
	task := Item{Key: Key{"task", "t"}, Project: p.ID, Milestone: m.ID, Number: 1}
	src := []Item{task, m, p}
	for _, local := range [][]Item{nil, {p}, {p, m}} {
		plan, err := Select(task.Key, src, local)
		if err != nil || !plan.Write[task.Key] || len(plan.Write) != 3-len(local) || len(plan.Reuse) != len(local) {
			t.Fatal("单任务的依赖范围有误", plan, err)
		}
		for _, item := range local {
			if !plan.Reuse[item.Key] || plan.Write[item.Key] {
				t.Fatal("不应覆盖本机父项", item.Key)
			}
		}
	}
	plan, err := Select(m.Key, src, []Item{p})
	if err != nil || len(plan.Write) != 1 || !plan.Write[m.Key] || !plan.Reuse[p.Key] {
		t.Fatal("单里程碑不应连带恢复任务", plan, err)
	}
	other := m
	other.Project = "q"
	for _, pair := range []struct{ source, local []Item }{
		{[]Item{task, p}, []Item{p, m}},
		{[]Item{task, other, p}, nil},
		{src, []Item{p, other}},
		{[]Item{task, m, p, task}, nil},
	} {
		if _, err := Select(task.Key, pair.source, pair.local); err == nil {
			t.Fatal("不完整、重复或跨项目的来源未被拒绝")
		}
	}
	parents := []Item{p, m}
	if r, err := CompareSelection(src[:1], parents, false); err != nil || len(r.Blockers) != 0 {
		t.Fatal("本机父项应可复用", r, err)
	}
	if r, err := Compare(src[:1], parents, false); err != nil || len(r.Blockers) == 0 {
		t.Fatal("整模块恢复仍须验证完整来源", r, err)
	}
	conflict := task
	conflict.ID = "unselected"
	if r, err := CompareSelection(src[:1], append(parents, conflict), false); err != nil || len(r.Blockers) == 0 {
		t.Fatal("未选任务的编号必须保留", r, err)
	}
}

// TestSelectProject 接收 t（*testing.T）检查项目自有内容、弱引用和墓碑。
// 无返回值。选择导致跨项目写入、包含部署或允许单独恢复不可变计划时失败。
func TestSelectProject(t *testing.T) {
	src := []Item{
		{Key: Key{"project", "p"}},
		{Key: Key{"milestone", "m"}, Project: "p"},
		{Key: Key{"task", "t"}, Project: "p", Milestone: "m", Number: 1},
		{Key: Key{"release_plan", "r"}, Project: "p"},
		{Key: Key{"deployment", "d"}, Project: "p"},
		{Key: Key{"task", "old"}, Project: "p", Skip: true},
		{Key: Key{"project", "q"}},
		{Key: Key{"task", "other"}, Project: "q", Number: 1},
	}
	plan, err := Select(src[0].Key, src, nil)
	if err != nil || len(plan.Write) != 4 || plan.External != 1 || len(plan.Reuse) != 0 {
		t.Fatal("单项目的记录集合有误", plan, err)
	}
	for _, item := range src[:4] {
		if !plan.Write[item.Key] {
			t.Fatal("遗漏项目自有记录", item.Key)
		}
	}
	for _, item := range src[3:6] {
		if _, err := Select(item.Key, src, nil); err == nil {
			t.Fatal("不应单独恢复该记录", item.Key)
		}
	}
}
