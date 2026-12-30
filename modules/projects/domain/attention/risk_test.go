// 连续失败判定只需要平台返回的公开状态，不使用真实账号、网络或时钟。
package attention

import (
	"testing"
	"time"
)

// TestFailureStreakAttempts 接收 t（领域测试上下文），无返回值。重复尝试、工作流串组、成功后未解除或页面锚点错位时失败。
func TestFailureStreakAttempts(t *testing.T) {
	now := time.Unix(1000, 0)
	first := Run{ID: 12, Workflow: 8, Branch: "main", Attempt: 1, Status: "completed", Conclusion: "failure", UpdatedAt: now}
	second := first
	second.ID = 11
	second.Conclusion = "success"
	retry := second
	retry.Attempt, retry.Conclusion, retry.UpdatedAt = 2, "startup_failure", now.Add(time.Hour)
	stop := second
	stop.ID = 10
	older := first
	older.ID = 9
	other := first
	other.ID, other.Workflow = 13, 14
	pending := first
	pending.ID, pending.Status = 14, "in_progress"
	runs := []Run{first, other, pending, second, stop, older, retry, second}
	groups := FailureStreaks("p", "main", runs, false)
	if len(groups) != 1 || groups[0].Summary.Target != "12" || groups[0].Summary.Count != 2 {
		t.Fatal(groups)
	}
	page, ok := groups[0].EvidencePage("12", 1)
	if !ok || len(page) != 1 || page[0].Target != "11" || page[0].Attempt != 2 || page[0].Conclusion != "startup_failure" {
		t.Fatal(page)
	}
	if _, ok := groups[0].EvidencePage("13", 1); ok {
		t.Fatal("接受其他工作流的运行")
	}
	retry.Conclusion = "success"
	retry.UpdatedAt = retry.UpdatedAt.Add(time.Minute)
	if got := FailureStreaks("p", "main", append(runs, retry), false); len(got) != 0 {
		t.Fatal(got)
	}
	second.Conclusion, second.UpdatedAt = "failure", time.Time{}
	unknown := FailureStreaks("p", "main", []Run{first, second}, false)
	if len(unknown) != 1 || !unknown[0].Summary.Unverified {
		t.Fatal(unknown)
	}
	if _, ok := unknown[0].EvidencePage("", 20); ok {
		t.Fatal("缺少时间的记录不能展开")
	}
}
