// 清理决策的纯领域用例。固定时刻避免跨过保留期边界导致不稳定结果。
package lifecycle

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// TestCleanupEvidence 以 t（*testing.T）验证到期与手动清理受相同约束。无返回值，批次失效仍通过或遗漏阻塞时失败。
func TestCleanupEvidence(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	state, err := (*State)(nil).Recycle("当前", start)
	if err != nil {
		t.Fatal(err)
	}
	f := CleanupFacts{Kind: "project", State: state, Batch: state.Batch, DeploymentKnown: true, Peers: Peers{Verified: true, Known: 2}}
	before, err := f.Assess(start.Add(Retention - time.Nanosecond))
	if err != nil || before.Expired || len(before.Blockers) > 0 {
		t.Fatal(before, err)
	}
	f.Instances, f.Changed, f.Independent, f.Pending, f.Conflicts, f.Unconfirmed = 1, 1, 1, 1, 1, 1
	f.Recovering = true
	f.Peers = Peers{Verified: true, Known: 4, Missing: 1, Different: 1, Behind: 1}
	manual, err := f.Assess(start)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := f.Assess(start.Add(Retention))
	if err != nil || !expired.Expired || !slices.Equal(manual.Blockers, expired.Blockers) {
		t.Fatal("到期跳过预检", expired, err)
	}
	for _, reason := range []string{"restoring", "members_changed", "independent", "deployment_bound", "pending", "conflicts", "baseline", "upgrade", "diverged", "lag"} {
		if !slices.Contains(expired.Blockers, reason) {
			t.Fatal("缺少阻塞", reason)
		}
	}
	f.Kind = "milestone"
	plan, err := f.Assess(start)
	if err != nil || slices.Contains(plan.Blockers, "deployment_bound") || slices.Contains(plan.Blockers, "independent") {
		t.Fatal("单项清理范围越界", err)
	}
	f.Batch = "前一批"
	if _, err = f.Assess(start); !errors.Is(err, ErrChanged) {
		t.Fatal("旧批次仍可预检", err)
	}
}
