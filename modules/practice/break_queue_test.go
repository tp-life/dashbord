// 休假派发验证使用独立临时库，比较调整前后的原始到期日、日历和队列，避免把暂缓当成完成。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestPracticeBreakBatches 接收测试上下文 t，无返回值。暂停漏派、提前恢复、积压重复派发或评分被修改时失败。
func TestPracticeBreakBatches(t *testing.T) {
	_, st := openTestPracticeStore(t)
	cfg := DefaultPracticeSettings()
	cfg.ShowInCalendar = true
	if err := st.SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)
	// 固定假期起点在纽约切换夏令时当天零点，通过测试时钟推进，无外部错误。
	m := Module{Store: st, Now: func() time.Time { return now }}
	for i, slug := range []string{"oldest", "later", "last"} {
		at := now.AddDate(0, 0, -30+i)
		if _, err := st.CreatePracticeAttempt(PracticeAttempt{Slug: slug, Grade: "good", StartedAt: at, FinishedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	card, err := st.SavePracticeCard(PracticeCard{Front: "{{c1::甲}}和{{c2::乙}}", Kind: "cloze"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err = st.AddPracticeCardReview(PracticeCardReview{CardID: card.ID, Cloze: i, ReviewedAt: now.AddDate(0, 0, -30+i), Grade: "good"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = st.SavePracticeCard(PracticeCard{Front: "暂缓新卡"}); err != nil {
		t.Fatal(err)
	}
	before := m.problemSchedules()
	if p, c := m.countDue(now); p != 3 || c != 3 {
		t.Fatal("休假前的队列错误", p, c)
	}
	req := domain.BreakRequest{ID: uuid.NewString(), Mode: "pause", Zone: "America/New_York", Return: "2026-03-09", Cards: 1, Problems: 1}
	// post 接收用户请求和期望状态，调用真实写入入口，无返回值。响应不符时报告服务端错误。
	post := func(cmd domain.BreakRequest, status int) {
		t.Helper()
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		m.handleReviewBreak(rec, httptest.NewRequest("POST", "/practice/review/break", bytes.NewReader(data)))
		if rec.Code != status {
			t.Fatalf("休假操作返回 %d %s", rec.Code, rec.Body.String())
		}
	}
	post(req, 200)
	if !m.reviewWindow(now).Paused || !m.buildTodayPlan(now).ReviewPaused {
		t.Fatal("休假未生效")
	}
	if p, c := m.countDue(now); p != 0 || c != 0 {
		t.Fatal("暂停后仍有提醒", p, c)
	}
	if tasks, err := m.studyCandidates(now); err != nil || len(tasks) > 0 {
		t.Fatal("休假期间产生新建议", tasks, err)
	}
	if items, err := m.CalendarItems(now.Add(-24*time.Hour), now.Add(24*time.Hour)); err != nil || len(items) > 0 {
		t.Fatal("休假期间存在日历提醒", items, err)
	}
	if plan := m.PlannerSummary(now); len(plan.Problems) != 0 || plan.CardsDue != 0 {
		t.Fatal("今日规划绕过暂停", plan)
	}
	now = now.Add(23*time.Hour - time.Second)
	if !m.reviewWindow(now).Paused || reviewRefreshAfter(now, m.reviewWindow(now)) != 1 {
		t.Fatal("夏令时切换前提前派题")
	}
	now = now.Add(time.Second)
	post(req, 200)
	w := m.reviewWindow(now)
	if w.Paused || !reflect.DeepEqual(before, m.problemSchedules()) {
		t.Fatal("自动恢复时间错误或原排期被改写")
	}
	cards, backlog, held := m.cardsForWindow(now, w)
	if len(cards) != 1 || cards[0].Cloze != 1 || backlog != 2 || held != 1 {
		t.Fatal("挖空补习错误", cards, backlog, held)
	}
	if p, c := m.countDue(now); p != 1 || c != 1 {
		t.Fatal("返学当日限额错误", p, c)
	}
	first, err := st.AddPracticeCardReview(PracticeCardReview{CardID: card.ID, Cloze: 1, ReviewedAt: now, Grade: "good"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = st.CreatePracticeAttempt(PracticeAttempt{Slug: "oldest", Grade: "good", StartedAt: now, FinishedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if p, c := m.countDue(now); p != 0 || c != 0 {
		t.Fatal("同日刷新补发了额外积压", p, c)
	}
	if err = st.DeletePracticeCardReview(first.ID); err != nil {
		t.Fatal(err)
	}
	if cards = m.dailyCardQueue(now); len(cards) != 1 || cards[0].Cloze != 1 {
		t.Fatal("撤销后未释放卡片名额", cards)
	}
	now = now.AddDate(0, 0, 1)
	if p, c := m.countDue(now); p != 1 || c != 1 {
		t.Fatal("第二天未释放新批次", p, c)
	}
	// 试图把返学日移动到今天应当失败。合法调额后仅释放另一个旧单元，新卡仍须等待。
	adjust := domain.BreakRequest{ID: uuid.NewString(), Mode: "adjust", Zone: req.Zone, Parents: w.Heads, Return: "2026-03-10", Cards: 2, Problems: 2}
	post(adjust, 409)
	adjust.Return = w.Return
	post(adjust, 200)
	w = m.reviewWindow(now)
	if p, c := m.countDue(now); p != 2 || c != 2 || w.Return != "2026-03-09" {
		t.Fatal("调额改变返学日或重置积压", p, c, w)
	}
	post(domain.BreakRequest{ID: uuid.NewString(), Zone: req.Zone, Mode: "normal", Parents: w.Heads}, 200)
	if p, c := m.countDue(now); p != 2 || c != 3 {
		t.Fatal("常规队列未恢复", p, c)
	}
}
