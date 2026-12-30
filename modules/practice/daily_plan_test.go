// 今日计划联验只使用本模块路由和临时双库，不依赖模型、日程或外部题库。
package practice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestPracticeAcceptedDay 接收测试上下文 t（*testing.T），无返回值。任一读写失败、已采纳题目漂移或虚构成绩时终止。
// 同一固定时刻分别模拟先采纳再收到每日题、远端时钟超前和改成无题计划，避免依赖真实日期或网络。
func TestPracticeAcceptedDay(t *testing.T) {
	wb := openUpgradeCopy(t, t.TempDir(), true)
	if err := wb.MigrateModule("practice", Migrations()); err != nil {
		t.Fatal(err)
	}
	st := NewStore(wb)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	// clock 无参数，固定规划时刻，返回 UTC 时间，不访问系统时钟。
	clock := func() time.Time { return now }
	m := &Module{Store: st, Now: clock}
	cfg := DefaultPracticeSettings()
	cfg.IncludeReview = true
	cfg.DailyCount = 1
	if err := st.SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	// cache 接收官方题号 slug（string），覆盖当日本机可再生缓存，无返回值。单线程写入失败即终止。
	cache := func(slug string) {
		t.Helper()
		if err := st.SavePracticeDailyCache(PracticeDailyCache{Date: beijingDate(now), Slug: slug, FetchedAt: now.Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	cache("new")
	for _, at := range []time.Time{now.AddDate(0, 0, -30), now.Add(time.Hour)} {
		if err := st.SyncUpsertPracticeAttempt(PracticeAttempt{ID: uuid.NewString(), Slug: "due", Mode: "daily", Grade: "good", StartedAt: at, FinishedAt: at, UsedAnswer: at.After(now)}); err != nil {
			t.Fatal(err)
		}
	}
	tasks, review, err := m.studyLoad(now)
	if err != nil || len(tasks) != 1 || len(review) != 1 || tasks[0].Ref != "due" || tasks[0].Reason != "已到复习时间 · 独立重做" {
		t.Fatalf("仅一题时优先复习且忽略未来作答 %v %v %v", tasks, review, err)
	}
	cfg.DailyCount = 2
	if err = st.SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	cache("due")
	tasks, review, err = m.studyLoad(now)
	if err != nil || len(review) != 1 || review[0].Ref != "due" || len(tasks) == 0 || tasks[0].Kind != "review" {
		t.Fatalf("每日题与复习重合 %v %v %v", tasks, review, err)
	}
	type response struct {
		Agenda   domain.Agenda
		Proposal domain.Proposal
		Calendar bool
	}
	// read 无参数，读取无日程提供者的学习日和建议。解析或服务端失败立即终止。
	read := func() response {
		t.Helper()
		w := httptest.NewRecorder()
		m.handleStudyDay(w, httptest.NewRequest("GET", "/practice/study-day?budget=25", nil))
		var result response
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Calendar {
			t.Fatal(w.Body.String())
		}
		return result
	}
	// confirm 接收待采纳版本 plan（domain.Plan），经真实写事务保存，失败即终止，无返回值。
	confirm := func(plan domain.Plan) {
		t.Helper()
		body, err := json.Marshal(domain.StudyEvent{ID: uuid.NewString(), Day: domain.Day{Date: now.Format(time.DateOnly), Zone: "UTC"}, Plan: &plan})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		m.handleStudyDay(w, httptest.NewRequest("POST", "/practice/study-day", bytes.NewReader(body)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// today 无参数，读取两个工作台组件共用的响应。失败或丢失采纳状态时终止，不额外写入进度。
	today := func() TodayPlan {
		t.Helper()
		w := httptest.NewRecorder()
		m.handleToday(w, httptest.NewRequest("GET", "/practice/today", nil))
		var result TodayPlan
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Accepted || result.DailyDone != 0 {
			t.Fatal(w.Body.String())
		}
		return result
	}
	plan := read().Proposal.Plan
	if len(plan.Items) != 1 || plan.Items[0].Ref != "due" {
		t.Fatal(plan)
	}
	confirm(plan)
	cfg.IncludeReview = false
	if err = st.SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	cache("late")
	after := read()
	if after.Agenda.Plan == nil || after.Agenda.Plan.Items[0].Ref != "due" || len(after.Proposal.Plan.Items) == 0 || after.Proposal.Plan.Items[0].Ref != "late" {
		t.Fatal(after)
	}
	if got := today(); len(got.Items) != 1 || got.Items[0].Slug != "due" || got.Items[0].Reason != "review" {
		t.Fatal(got)
	}
	confirm(domain.Plan{Parent: after.Agenda.Version, Budget: 25, Items: []domain.Task{{Kind: "manual", Ref: "read", Title: "私有阅读", Minutes: 10}}})
	if got := today(); len(got.Items) != 0 {
		t.Fatal("无题计划意外补题", got)
	}
	// 工作台的数字只统计已采纳的题目，手动阅读既不算作一道题也不会暴露标题。
	if summary, err := m.Summary(context.Background()); err != nil || len(summary.Metrics) == 0 || summary.Metrics[0].Value != "0/0" {
		t.Fatal(summary, err)
	}
}
