// 议题值对象回归。只验证双方差异、确认规则和离线合并，不依赖账号或网络。
package issue

import (
	"slices"
	"testing"
)

// TestConfirmFields 接收 t（测试上下文），无返回值。跳过字段进入基线、冲突误判或两个设备不能收敛时失败。
func TestConfirmFields(t *testing.T) {
	local := Fields{Title: "初始", Body: "原文", State: "open", Labels: []string{"a", "b"}}
	remote := local
	remote.Labels = []string{"b", "a"}
	origin := Binding{Key: "task", Number: 12, URL: "https://forge.invalid/o/r/issues/12"}
	var empty *Binding
	base, err := empty.Confirm(origin, local, remote, Choices{"title": "pull", "labels": "pull", "body": "pull"})
	if err != nil || len(base.Base) != 3 {
		t.Fatal(base, err)
	}
	local.Title = "甲"
	remote.Body = "乙"
	remote.State = "closed"
	changes := base.Compare(local, remote)
	if changes["title"] != "local" || changes["body"] != "remote" || changes["labels"] != "same" || changes["state"] != "unknown" {
		t.Fatal(changes)
	}
	remote.Title = "乙"
	if base.Compare(local, remote)["title"] != "both" {
		t.Fatal("未标记双边修改")
	}
	plan, err := Resolve(local, remote, Choices{"title": "push"}, false)
	if err != nil || !slices.Equal(plan.Push, []string{"title"}) || plan.Remote.Body != "乙" || plan.Local.Body != "原文" {
		t.Fatal(plan, err)
	}
	if _, err = base.Confirm(origin, local, remote, Choices{"title": "push"}); err == nil {
		t.Fatal("回读不符仍确认")
	}
	a, err := base.Confirm(origin, local, local, Choices{"title": "push"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := base.Confirm(origin, remote, remote, Choices{"title": "pull", "body": "pull"})
	if err != nil {
		t.Fatal(err)
	}
	merged := a.Merge(b)
	if merged.Base["title"].Digest != "" || merged.Base["title"] != b.Merge(a).Base["title"] || merged.Base["body"] != b.Base["body"] || base.Base["title"].Revision != 1 {
		t.Fatal(merged)
	}
	if _, err = Resolve(local, remote, Choices{"title": "push", "state": "pull"}, false); err == nil {
		t.Fatal("混合写入没有分开确认")
	}
	if _, err = Resolve(local, remote, Choices{"body": "pull"}, true); err == nil {
		t.Fatal("新建缺少标题仍可导入")
	}
}
