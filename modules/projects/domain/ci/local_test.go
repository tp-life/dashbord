// 本地 CI 的领域回归只使用内存中的输入值，不依赖仓库、进程或系统时钟。
package ci

import "testing"

// TestLocalCheckScope 接收 t（测试上下文），无返回值。错误用途、过期回执或失败进程被放行时报告失败。
func TestLocalCheckScope(t *testing.T) {
	base := LocalCheck{Project: "p", Purpose: "commit", Operation: "preview", Script: "s", Command: "v1", Tree: "one"}
	if err := base.Accept(base, "success", 0, false); err != nil {
		t.Fatal(err)
	}
	for _, other := range []LocalCheck{
		{Project: "p", Purpose: "manual", Script: "s", Command: "v1", Tree: "one"},
		{Project: "p", Purpose: "push", Operation: "preview", Script: "s", Command: "v1", Tree: "one"},
		{Project: "q", Purpose: "commit", Operation: "preview", Script: "s", Command: "v1", Tree: "one"},
		{Project: "p", Purpose: "commit", Operation: "preview", Script: "s", Command: "v2", Tree: "one"},
		{Project: "p", Purpose: "commit", Operation: "preview", Script: "s", Command: "v1", Tree: "two"},
		{Project: "p", Purpose: "commit", Operation: "other", Script: "s", Command: "v1", Tree: "one"},
	} {
		if base.Accept(other, "success", 0, false) == nil {
			t.Fatal("检查被用于不同输入", other)
		}
	}
	if base.Accept(base, "cancelled", 0, false) == nil || base.Accept(base, "running", 0, false) == nil || base.Accept(base, "success", 1, false) == nil || base.Accept(base, "success", 0, true) == nil {
		t.Fatal("未通过或已使用的检查被接受")
	}
}
