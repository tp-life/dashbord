// 用独立临时库检验策略重放、旧档案边界与预览保护，不修改真实学习记录。
package practice

import (
	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
	"reflect"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// TestPracticeReviewReplay 接收测试上下文 t，无返回值。旧间隔漂移、乱序重复计数或预测污染历史时失败。
func TestPracticeReviewReplay(t *testing.T) {
	now := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	a := ReviewEvent{ID: "a", At: now.AddDate(0, 0, -2), Grade: "good"}
	b := ReviewEvent{ID: "b", At: now.AddDate(0, 0, -1), Grade: "good"}
	events := []ReviewEvent{b, a, b, {ID: "z", At: now.AddDate(0, 0, 2), Grade: "easy"}}
	legacy := domain.DefaultPolicy(false)
	got := replayUnit(legacy, events, now)
	if got.TotalCount != 2 || got.Pending != 1 || got.Ease != 2.5 || got.Interval != 6 || !got.DueAt.Equal(now.AddDate(0, 0, 5)) {
		t.Fatalf("旧间隔错误 %+v", got)
	}
	fresh := domain.DefaultPolicy(true)
	if st := replayUnit(fresh, []ReviewEvent{a}, now); st.Interval != 3 {
		t.Fatalf("默认参数发生变化 %+v", st)
	}
	fixed := domain.ReviewPolicy{Algorithm: "fixed", Version: "1", Days: []int{1, 3, 7}, Failure: "step"}
	evs := []ReviewEvent{a, b, {ID: "c", At: now, Grade: "good"}, {ID: "d", At: now, Grade: "again"}}
	if st := replayUnit(fixed, evs, now); st.Interval != 3 {
		t.Fatal(st)
	}
	fixed.Failure = "reset"
	if st := replayUnit(fixed, evs, now); st.Interval != 1 {
		t.Fatal(st)
	}
	daily := make([]int, 90)
	st := domain.Forecast(fixed, []ReviewEvent{a}, now, infrastructure.NewMemoryModel(fixed), daily)
	if daily[0] != 1 || daily[3] != 1 || daily[10] != 1 || daily[87] != 1 || st.TotalCount != 1 {
		t.Fatal("逐日模拟未按固定序列推进", daily, st)
	}
	for _, ds := range [][]int{nil, {1, 1}, {0}, {4, 2}, {4000}} {
		fixed.Days = ds
		if fixed.Validate() == nil {
			t.Fatal("接受了非法周期", ds)
		}
	}
}

// TestPracticeReviewOrigin 接收测试上下文 t，无返回值。只读查询不得写入，任何已存在的学习数据均应维持旧排期。
func TestPracticeReviewOrigin(t *testing.T) {
	wb, st := openTestPracticeStore(t)
	m := Module{Store: st}
	if !st.firstVisit() {
		t.Fatal("新库未显示首访入口")
	}
	if p := m.reviewPolicy(); p.Algorithm != "fsrs" {
		t.Fatal(p)
	}
	if records, err := st.policyRecords(""); err != nil || len(records) != 0 {
		t.Fatal("读取产生业务变更", records, err)
	}
	if err := st.saveSettingJSON(practiceSettingsKey, DefaultPracticeSettings()); err != nil {
		t.Fatal(err)
	}
	if st.firstVisit() {
		t.Fatal("旧设置误判为新用户")
	}
	if p := m.reviewPolicy(); p.Algorithm != "sm2" {
		t.Fatal("旧设置误切换", p)
	}
	if err := st.SavePracticeDraft("old", "code"); err != nil {
		t.Fatal(err)
	}
	// 在旧库测试中移除本用例创建的初始修订，模拟升级前只有草稿的库。独占临时连接，无其他写入者。
	if _, err := wb.DB().Exec("DELETE FROM practice_review_policies"); err != nil {
		t.Fatal(err)
	}
	if r, _, err := st.reviewHead(reviewEnvironment{}); err != nil || r.Policy.Algorithm != "sm2" {
		t.Fatal("草稿未被识别", r, err)
	}
	_, fresh := openTestPracticeStore(t)
	if err := fresh.SavePracticeDraft("new", "code"); err != nil {
		t.Fatal(err)
	}
	if fresh.firstVisit() {
		t.Fatal("已有草稿却推荐首次引导")
	}
	if p := (&Module{Store: fresh}).reviewPolicy(); p.Algorithm != "fsrs" {
		t.Fatal("新用户首写丢失默认策略", p)
	}
}

// TestPracticeReviewPrivacyAndRestore 接收测试上下文 t，无返回值。模拟允许本机练习但不允许同步面试的情况，误传或恢复丢失时失败。
func TestPracticeReviewPrivacyAndRestore(t *testing.T) {
	_, st := openTestPracticeStore(t)
	now := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	for _, kind := range []string{"interview", "manual"} {
		c, err := st.SavePracticeCard(PracticeCard{Kind: "cloze", Front: "{{c1::A}} {{c2::B}}", SourceKind: kind})
		if err != nil {
			t.Fatal(err)
		}
		for cl := 1; cl <= 2; cl++ {
			if _, err = st.AddPracticeCardReview(PracticeCardReview{CardID: c.ID, Cloze: cl, Grade: "good", ReviewedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
	}
	v, err := st.simulatePolicy(reviewEnvironment{}, domain.DefaultPolicy(false), now)
	if err != nil || v.Units != 4 || v.guard.Count != 2 || len(v.Changes) != 4 {
		t.Fatalf("预览或保护范围错误 %+v %v", v, err)
	}
	ad := NewPracticeAdapter(st)
	ctx, err := ad.PrepareDeviceArchive(t.Context(), syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_, dst := openTestPracticeStore(t)
	if _, err = NewPracticeAdapter(dst).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	after, err := dst.simulatePolicy(reviewEnvironment{}, domain.DefaultPolicy(false), now)
	if err != nil || after.Units != 2 || !reflect.DeepEqual(v.guard, after.guard) {
		t.Fatal("恢复后范围不一致", after, err)
	}
}

// TestPracticeReviewPeerGuard 接收测试上下文 t，无返回值。已知旧端不得收到不兼容策略及重练步骤，升级后应能补传。
func TestPracticeReviewPeerGuard(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	ad := NewPracticeAdapter(st)
	if err := st.SavePracticeDraft("first", "sample"); err != nil {
		t.Fatal(err)
	}
	// 先写普通卡再提交新端评分，确认旧协议隔离只作用于实时交换，独立备份仍然完整。
	card, err := st.SavePracticeCard(PracticeCard{Front: "兼容测试"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(card.CreatedAt, 0).UTC()
	rating, err := st.commitCardReview(PracticeCardReview{CardID: card.ID, Grade: "again", ReviewedAt: now}, "", now, true)
	if err != nil {
		t.Fatal(err)
	}
	// observe 接收偏好载荷和单调时钟，模拟同一台设备上报版本。合入失败立即终止。
	observe := func(payload any, clock string) {
		t.Helper()
		r := makeRec("settings", "practice", payload)
		r.DeviceID = "peer"
		r.HLC = clock
		if _, err := ad.ApplyRemote(ctx, r, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	// check 接收期望策略和重练各自的记录数，返回值为空。普通导出与单条导出均需服从保护规则，失败时终止。
	check := func(want int) {
		t.Helper()
		recs, err := ad.ExportAll(ctx, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for kind, id := range map[string]string{"review_policy": "initial-fsrs", "relearn": rating.ID} {
			count := 0
			for _, r := range recs {
				if r.EntityType == kind {
					count++
				}
			}
			if count != want {
				t.Fatalf("%s 导出数 %d，预期 %d", kind, count, want)
			}
			r, err := ad.ExportEntity(ctx, kind, id, syncer.ExportOpts{})
			if want == 0 && (r != nil || err == nil) || want > 0 && (r == nil || err != nil) {
				t.Fatal("单条保护不一致", kind, r, err)
			}
		}
	}
	observe(DefaultPracticeSettings(), "0000000000001-00000-peer")
	check(0)
	if _, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup"); err != nil {
		t.Fatal(err)
	}
	observe(settingsWire{DefaultPracticeSettings(), 1}, "0000000000002-00000-peer")
	check(1)
	observe(DefaultPracticeSettings(), "0000000000001-00000-peer")
	check(1)
}
