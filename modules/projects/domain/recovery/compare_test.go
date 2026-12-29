// 恢复差异的领域测试只使用身份和摘要，不构造真实凭据或存储。
package recovery

import "testing"

// TestCompareRestoreScope 接收 t（*testing.T）验证凭据范围、独有项、历史账号和缺失父项。无返回值，误计或遗漏阻塞时失败。
func TestCompareRestoreScope(t *testing.T) {
	p := Item{Key: Key{"project", "p"}, Slug: "app", Public: "a", Full: "b", Credentials: true}
	old := p
	old.Full = "c"
	task := Item{Key: Key{"task", "one"}, Project: "p", Number: 1}
	extra := Item{Key: Key{"task", "two"}, Project: "p", Number: 2}
	skipped := Item{Key: Key{"git_account", "acc"}, Skip: true}
	for _, allow := range []bool{false, true} {
		r, err := Compare([]Item{p, task, skipped}, []Item{old, extra}, allow)
		if err != nil || len(r.Blockers) > 0 || len(r.Rows) != 3 || r.Rows[1].Add != 1 || r.Rows[1].Keep != 1 || r.Rows[2].Skip != 1 {
			t.Fatal("恢复范围不符", r, err)
		}
		if (r.Rows[0].Replace == 1) != allow || (r.Rows[0].Same == 1) == allow || r.IncomingCredentials != 1 || (r.ApplyCredentials == 1) != allow {
			t.Fatal("凭据权限越界", r)
		}
	}
	if _, err := Compare([]Item{p, p}, nil, true); err == nil {
		t.Fatal("重复标识未拒绝")
	}
	swapped := []Item{p, task, extra}
	swapped[1].Number, swapped[2].Number = 2, 1
	if r, err := Compare(swapped, []Item{p, task, extra}, false); err != nil || len(r.Blockers) == 0 {
		t.Fatal("交换编号不应触发静默重排", r, err)
	}
	extra.Number = 1
	bad := task
	bad.Milestone = "unavailable"
	for _, ops := range []struct{ source, local []Item }{
		{[]Item{task}, []Item{p}},
		{[]Item{p, task}, []Item{extra}},
		{[]Item{p, bad}, nil},
		{[]Item{p, task}, []Item{{Key: task.Key, Project: "changed", Number: 1}}},
	} {
		r, err := Compare(ops.source, ops.local, false)
		if err != nil || len(r.Blockers) == 0 {
			t.Fatal("关联或编号冲突未阻止", r, err)
		}
	}
}
