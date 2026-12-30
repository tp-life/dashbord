// 以相同输入覆盖预览与执行共用的批次规划，避免首批范围和实际范围不一致。
package delivery

import (
	"reflect"
	"testing"
)

// TestPlanWaves 接收 t（*testing.T），无返回值。首发目标必须独立，其余批次顺序和容量必须稳定。
func TestPlanWaves(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	plan, err := PlanWaves(ids, "canary", Rollout{MaxUnavailable: 2, ObserveSeconds: 5, CanaryID: "c"})
	ids[0] = "x"
	if err != nil || plan.FailureThreshold != 1 || !reflect.DeepEqual(plan.Batches, [][]string{{"c"}, {"a", "b"}, {"d"}}) {
		t.Fatalf("金丝雀顺序异常 %v %v", plan, err)
	}
	for _, tc := range []struct {
		strategy string
		policy   Rollout
	}{
		{"serial", Rollout{MaxUnavailable: 2}}, {"parallel", Rollout{MaxUnavailable: 5}}, {"rolling", Rollout{ObserveSeconds: 601}},
		{"canary", Rollout{CanaryID: "b", ObserveSeconds: 4}}, {"canary", Rollout{CanaryID: "a", ObserveSeconds: 5}}, {"rolling", Rollout{CanaryID: "b"}},
	} {
		if _, err := PlanWaves(ids, tc.strategy, tc.policy); err == nil {
			t.Fatalf("错误放行 %v", tc)
		}
	}
	if _, err := PlanWaves([]string{"a"}, "canary", Rollout{CanaryID: "a", ObserveSeconds: 5}); err == nil {
		t.Fatal("金丝雀没有后续实例")
	}
}
