// 工作树移除规则不依赖 Git 或系统进程，独立验证风险累积和未知证据的缺省行为。
package repository

import "testing"

// TestTreeRemovalEvidence 接收 t（测试上下文），无返回值。缺失证据放行、风险相互覆盖或干净附属树被拒绝时失败。
func TestTreeRemovalEvidence(t *testing.T) {
	safe := TreeRemoval{Identified: true, Clean: true, Integrated: true, Idle: true, MetadataSafe: true}
	if reasons := safe.Blockers(); len(reasons) != 0 {
		t.Fatal(reasons)
	}
	if len((TreeRemoval{}).Blockers()) != 5 {
		t.Fatal("未知状态不得默认放行")
	}
	safe.Main, safe.Bound, safe.Nested, safe.Locked, safe.Linked = true, true, true, true, true
	if len(safe.Blockers()) != 5 {
		t.Fatal("必须同时提示目录、锁与任务关联风险")
	}
}
