// 学习评分与宿主布局独立验证，工作台仅持有块标识，不依赖学习模块的卡片和评分结构。
package adapters_test

import (
	"maps"
	"slices"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeQuickReviewLayout 接收测试上下文 t，无返回值。偏好双向同步和再次同步必须保持八块独立的位置、宽度和隐藏选择。
func TestPracticeQuickReviewLayout(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	a, b := newPrefsTestDevice(t, be, "qa", mods), newPrefsTestDevice(t, be, "qb", mods)
	const quick = "practice-quick-review"
	const advice = "practice-advice"
	const today = "practice-today"
	// run 接收待交换设备，返回末次变更数。偏好层报错即终止，不能只检查同步引擎是否成功启动。
	run := func(ds ...*testDevice) int {
		t.Helper()
		n := 0
		for _, d := range ds {
			report, err := d.eng.RunSync(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			r := report.Modules[store.SyncModPreferences]
			if r.Error != "" {
				t.Fatal(r.Error)
			}
			n = int(r.Pushed + r.Pulled)
		}
		return n
	}
	// 同一组组件分别放进侧栏、主区和隐藏区。换设备调整后再读回，核对完整顺序，避免合并时吞掉新标识。
	l := store.WorkbenchLayout{
		Order: []string{quick, "practice-goals", "practice-daily", advice, "practice-heatmap", today, "practice-reports", "practice-knowledge"},
		Spans: map[string]int{}, Hidden: []string{today, advice, "practice-daily"}, Side: []string{quick, "practice-heatmap"},
	}
	// exchange 接收源设备、目标设备及预期布局，执行真实偏好写入与双向同步。任何字段丢失或再次回传都令测试失败。
	exchange := func(src, dst *testDevice, want store.WorkbenchLayout) {
		t.Helper()
		if err := src.st.SaveWorkbenchLayout(want); err != nil {
			t.Fatal(err)
		}
		run(src, dst, src)
		got, err := dst.st.GetWorkbenchLayout()
		if err != nil || !slices.Equal(got.Order, want.Order) || !slices.Equal(got.Hidden, want.Hidden) || !slices.Equal(got.Side, want.Side) || !maps.Equal(got.Spans, want.Spans) || run(dst) != 0 {
			t.Fatal(got, err)
		}
	}
	for i, block := range l.Order {
		l.Spans[block] = 4 + 2*(i%3)
	}
	exchange(a, b, l)
	slices.Reverse(l.Order)
	for _, block := range l.Order {
		l.Spans[block] = 12
	}
	l.Side = []string{advice, "practice-goals", "practice-reports"}
	l.Hidden = []string{quick, "practice-knowledge"}
	exchange(b, a, l)

}

// TestPracticeReviewVoidOrder 接收测试上下文 t，无返回值。验证先收到撤销、旧操作补交、跨端再次同步及逆序归档恢复。
func TestPracticeReviewVoidOrder(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "rev-a", be), newPracticeDevice(t, "rev-b", be)
	// run 接收指定设备，返回本次变更总数。每次执行都核对学习模块自身错误，避免把失败误认成无上传。
	run := func(d *testDevice) int {
		t.Helper()
		report, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		r := report.Modules[store.SyncModPractice]
		if r.Error != "" {
			t.Fatal(r.Error)
		}
		return int(r.Pushed + r.Pulled)
	}
	st := a.st.PracticeStore()
	card, err := st.SavePracticeCard(practice.PracticeCard{Front: "确认", Back: "答复", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	run(a)
	run(b)
	run(a)
	r, err := st.AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "good"})
	if err != nil {
		t.Fatal(err)
	}
	ad := newPracticeAdapter(t, a.st)
	old, err := ad.ExportEntity(ctx, "card_review", r.ID, syncer.ExportOpts{})
	if err != nil || old == nil {
		t.Fatal(err)
	}
	if err = st.DeletePracticeCardReview(r.ID); err != nil {
		t.Fatal(err)
	}
	if err = st.DeletePracticeCardReview(r.ID); err != nil {
		t.Fatal("重复撤销失败", err)
	}
	marker, err := ad.ExportEntity(ctx, "review_void", r.ID, syncer.ExportOpts{})
	if err != nil || marker == nil {
		t.Fatal(err)
	}
	run(a)
	run(b)
	run(a)
	if run(b) != 0 || run(a) != 0 {
		t.Fatal("已撤销的评分仍在同步")
	}
	c := newPracticeDevice(t, "rev-c", be)
	dst := newPracticeAdapter(t, c.st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(records)
	if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 离线设备迟到时即使自称具有更大的逻辑时钟，也不能覆盖按原操作号登记的撤销。
	old.HLC = "1999999999999-00001-late"
	for _, d := range []*testDevice{a, b, c} {
		adapter := newPracticeAdapter(t, d.st)
		one, e := adapter.ExportEntity(ctx, "review_void", r.ID, syncer.ExportOpts{})
		if e != nil || one == nil || one.Hash != marker.Hash {
			t.Fatal("缺少撤销", e)
		}
		res, e := adapter.ApplyRemote(ctx, *old, nil, syncer.ApplyOpts{})
		if e != nil || res.Applied {
			t.Fatal("迟到事件重新计分", e)
		}
		if _, e = d.st.PracticeStore().AddPracticeCardReview(*r); e == nil {
			t.Fatal("本机重试重新计分")
		}
		if _, e = d.st.PracticeStore().GetPracticeCardReview(r.ID); e == nil {
			t.Fatal("恢复后出现无效成绩")
		}
	}
}
