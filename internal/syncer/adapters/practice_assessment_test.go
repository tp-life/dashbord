// 验证归因、点评与原始评估通过相同作答键独立合并，恢复时不依赖本机题面缓存。
package adapters_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeAssessmentSync 接收测试上下文，无返回值。归因丢失、验证失真、恢复或防回环异常时失败。
func TestPracticeAssessmentSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "cause-a", be), newPracticeDevice(t, "cause-b", be)
	// exchange 接收设备序列，按序交换本地修订，不返回值。任一同步错误立即停止。
	exchange := func(devs ...*testDevice) {
		t.Helper()
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	now := time.Now().UTC()
	att, err := a.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{
		Slug: "missing-catalog", Mode: "retest", Grade: "hard", HintsUsed: 1, FinishedAt: now, Code: "sample",
		Assessment: &domain.Assessment{Raw: "good", Run: &domain.Verification{Result: "failed", At: now.Unix(), Version: strings.Repeat("a", 64), Total: 3, Samples: 2, Passed: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	exchange(a, b)
	for i, d := range []*testDevice{a, b} {
		op := uuid.NewString()
		for range 2 {
			if err = d.st.PracticeStore().SetAttemptCause(att.ID, op, []string{"边界", "思路"}[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = a.st.PracticeStore().SetPracticeAttemptReview(att.ID, "已复核"); err != nil {
		t.Fatal(err)
	}
	exchange(a, b, a, b, a)
	// 两端都必须看到全部原始分支。旧页面只知道一份，拒绝用它的选择覆盖另一端的结果。
	original, err := a.st.PracticeStore().GetPracticeAttempt(att.ID)
	if err != nil {
		t.Fatal(err)
	}
	current := original.Assessment.CurrentCauses()
	if len(current.Heads) != 2 || len(current.Kinds) != 2 || !slices.Contains(current.Kinds, "边界") || !slices.Contains(current.Kinds, "思路") {
		t.Fatal("并发选择丢失", current)
	}
	if err = a.st.PracticeStore().ReviseAttemptCauses(att.ID, uuid.NewString(), "粗心", nil, current.Heads[:1]); err == nil {
		t.Fatal("允许过期合并")
	}
	mergeID := uuid.NewString()
	for range 2 {
		if err = a.st.PracticeStore().ReviseAttemptCauses(att.ID, mergeID, "边界", []string{"实现"}, current.Heads); err != nil {
			t.Fatal(err)
		}
	}
	exchange(a, b, a, b)
	rows, err := newPracticeAdapter(t, a.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "cause-c", be)
	if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{a, b, c} {
		got, err := d.st.PracticeStore().GetPracticeAttempt(att.ID)
		if err != nil || got.Assessment == nil || len(got.Assessment.Causes) != 3 || got.AIReview != "已复核" || got.Assessment.Run == nil || got.Assessment.Run.Passed != 1 || got.Assessment.Raw != "good" {
			t.Fatalf("合并或恢复错误 %+v %v", got, err)
		}
		resolved := got.Assessment.CurrentCauses()
		if !slices.Equal(resolved.Kinds, []string{"边界", "实现"}) || !slices.Equal(resolved.Heads, []string{mergeID}) {
			t.Fatal("确认后的分类未收敛", resolved)
		}
	}
	for _, d := range []*testDevice{a, b} {
		report, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r := report.Modules[store.SyncModPractice]; r.Pushed != 0 || r.Pulled != 0 {
			t.Fatal("归因合并没有收敛", r)
		}
	}
}
