// 永久清理要求核对完整生命周期和便携内容，测试不依赖存储或设备时间。
package lifecycle

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestPlanDeletionProof 以 t（测试上下文）核对批次、修订、归属与摘要。无返回值，接受错误身份或无效版本时失败。
func TestPlanDeletionProof(t *testing.T) {
	var initial *State
	now := time.Unix(1700000000, 0)
	first, err := initial.Recycle("第一批", now)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := first.Restore(first.Batch)
	if err != nil {
		t.Fatal(err)
	}
	next, err := restored.Recycle("第二批", now)
	if err != nil {
		t.Fatal(err)
	}
	d := PlanDeletion{Version: 1, Project: "p", Kind: "task", ID: "t", Batch: first.Batch, Revision: first.Revision, Hash: strings.Repeat("a", 64)}
	if err = d.Matches("p", "task", "t", first, d.Hash); err != nil {
		t.Fatal(err)
	}
	for _, state := range []*State{nil, restored, next} {
		if err = d.Matches("p", "task", "t", state, d.Hash); !errors.Is(err, ErrDeletionConflict) {
			t.Fatal("接受过期回收", err)
		}
	}
	if d.Matches("other", "task", "t", first, d.Hash) == nil || d.Matches("p", "task", "other", first, d.Hash) == nil || d.Matches("p", "task", "t", first, strings.Repeat("b", 64)) == nil {
		t.Fatal("接受其他任务或离线修改")
	}
	d.Revision = 2
	if d.Validate() == nil {
		t.Fatal("允许使用恢复状态清理")
	}
}
