// 周报调用方的回归场景仅依赖公开消息和内核。
package weekly_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	wbbroker "github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/weekly"
	"dashbord/internal/weekly/preferences"
)

// TestISOWeekBounds 接收 t（*testing.T），无返回值，周界归属错误时失败。
func TestISOWeekBounds(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	sun := time.Date(2026, 12, 6, 21, 30, 0, 0, loc)
	week, from, to, prevFrom, prevTo := weekly.ISOWeekBounds(sun)
	if week != "2026-W49" {
		t.Fatalf("expected 2026-W49, got %s", week)
	}
	if from.Weekday() != time.Monday || from.Format("2006-01-02 15:04") != "2026-11-30 00:00" {
		t.Fatalf("unexpected from: %v", from)
	}
	if to.Format("2006-01-02 15:04") != "2026-12-07 00:00" {
		t.Fatalf("unexpected to: %v", to)
	}
	if prevFrom.Format("2006-01-02") != "2026-11-23" || !prevTo.Equal(from) {
		t.Fatalf("unexpected prev bounds: %v .. %v", prevFrom, prevTo)
	}

	mon := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	w2, f2, _, _, _ := weekly.ISOWeekBounds(mon)
	if w2 != "2026-W50" || f2.Format("2006-01-02") != "2026-12-07" {
		t.Fatalf("expected 2026-W50 starting 2026-12-07, got %s %v", w2, f2)
	}
}

// TestWeeklyReview_DisabledSkippedAndErrorIsolated 接收 t（*testing.T），无返回值，越界查询、重复统计或错误泄漏时失败。
func TestWeeklyReview_DisabledSkippedAndErrorIsolated(t *testing.T) {
	st, _, _ := newWeeklyTestEnv(t)
	st.cfg.Modules = []string{"hot", "notes", "broken"}
	w := weekly.New(st, reporter{id: "notes"}, reporter{id: "hot"}, reporter{id: "practice"}, reporter{id: "notes"}, reporter{id: "broken", err: errors.New("db timeout")})
	// id（string）为功能标识，禁用已勾选的热点，未选择的练习保持启用。
	w.FeatureEnabled = func(id string) bool { return id != "hot" }
	_, from, to, _, _ := weekly.ISOWeekBounds(time.Now())
	sections := w.CollectWeeklySections(t.Context(), from, to)
	if len(sections) != 2 || sections[0].Module != "notes" || sections[1].Module != "broken" || sections[1].Error == "" || strings.Contains(sections[1].Error, "timeout") {
		t.Fatalf("来源筛选或脱敏错误 %+v", sections)
	}
}

// TestWeeklyReview_DeterministicIDAndPreserveReflection 接收 t（*testing.T），无返回值，标识、反思、缓存和降级不符合预期时失败。
func TestWeeklyReview_DeterministicIDAndPreserveReflection(t *testing.T) {
	st, f, wm := newWeeklyTestEnv(t)
	now := time.Date(2026, 12, 6, 21, 10, 0, 0, time.Local)
	first, err := wm.GenerateWeeklyReview(t.Context(), now, false)
	expectedID := preferences.WeeklyReviewNoteID("2026-W49")
	if err != nil || first.NoteID != expectedID || f.ID != expectedID || st.loc.LastReport == nil || st.loc.LastReport.Markdown != "" || len(st.loc.Reports) != 0 {
		t.Fatal("首写标识或本地缓存不符合预期", err)
	}
	f.Content = strings.Replace(f.Content, "（在这里补充你本周的想法与总结；重新生成周报时会保留本节内容）", "这周系统设计练得不错，下周继续坚持！", 1)
	f.Version = f.Version.Add(time.Hour)
	rep2, err := wm.GenerateWeeklyReview(context.Background(), now, false)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview 2: %v", err)
	}
	if !strings.Contains(rep2.Markdown, "这周系统设计练得不错") {
		t.Fatalf("force=false should return existing content with user reflection")
	}

	rep3, err := wm.GenerateWeeklyReview(context.Background(), now, true)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview force: %v", err)
	}
	if rep3.NoteID != expectedID {
		t.Fatalf("force regenerate changed note id: %s", rep3.NoteID)
	}
	if !strings.Contains(f.Content, "这周系统设计练得不错，下周继续坚持！") {
		t.Fatal("重新生成丢失反思")
	}
	// 功能关闭后即使登记过原笔记也不得读取其正文，允许另一期独立生成本机报告。
	wm.FeatureEnabled = func(id string) bool { return id != "notes" }
	prevWeekTime := now.AddDate(0, 0, -7) // 2026-W48
	repNoNotes, err := wm.GenerateWeeklyReview(context.Background(), prevWeekTime, true)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview with notes disabled failed: %v", err)
	}
	if repNoNotes.NoteID != "" || !strings.Contains(repNoNotes.Markdown, "2026-W48") {
		t.Fatalf("expected local markdown fallback without note_id, got %+v", repNoNotes)
	}
}

// TestShouldAutoGenerate_Catchup 接收 t（*testing.T），无返回值，补生成时间或设备开关失效时失败。
func TestShouldAutoGenerate_Catchup(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := preferences.DefaultWeeklyReviewSettings()
	cfg.AutoEnabled = true
	cfg.Weekday = 0 // 周日
	cfg.Hour = 21
	cfg.Minute = 0

	localOff := preferences.WeeklyReviewLocal{AutoGenOnThisDevice: false}
	sun2105 := time.Date(2026, 12, 6, 21, 5, 0, 0, loc)
	if _, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localOff); ok {
		t.Fatalf("should not auto-generate when AutoGenOnThisDevice=false")
	}

	localOn := preferences.WeeklyReviewLocal{AutoGenOnThisDevice: true}
	sun2059 := time.Date(2026, 12, 6, 20, 59, 0, 0, loc)
	if _, _, ok := weekly.ShouldAutoGenerate(sun2059, cfg, localOn); ok {
		t.Fatalf("should not trigger before scheduled time 21:00")
	}

	if wk, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localOn); !ok || wk != "2026-W49" {
		t.Fatalf("expected trigger for 2026-W49 at Sunday 21:05, got ok=%v wk=%s", ok, wk)
	}

	localDone := preferences.WeeklyReviewLocal{AutoGenOnThisDevice: true, LastAutoWeek: "2026-W49"}
	if _, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localDone); ok {
		t.Fatalf("should not re-trigger for already generated week")
	}

	mon0900 := time.Date(2026, 12, 7, 9, 0, 0, 0, loc)
	if wk, _, ok := weekly.ShouldAutoGenerate(mon0900, cfg, localOn); !ok || wk != "2026-W49" {
		t.Fatalf("expected startup catchup for previous week 2026-W49 on Monday, got ok=%v wk=%s", ok, wk)
	}
}

// TestWeeklyLatestCapabilityAndNextStepsExtraction 接受测试上下文，验证周报协议和建议提取，无返回值，结果不符时失败。
func TestWeeklyLatestCapabilityAndNextStepsExtraction(t *testing.T) {
	st, _, wm := newWeeklyTestEnv(t)
	b := wbbroker.New(func(string) bool { return true }, nil)
	wm.RegisterCapabilities(b)

	steps := weekly.ExtractNextStepsFromMarkdown("# 每周回顾\n\n## 本周概览\nok\n\n## 下周建议\n\n1. 完成排程测试\n- 复盘目标偏差\n- [ ] 整理周报\n\n## 我的反思\n无\n")
	if len(steps) != 3 || steps[0] != "完成排程测试" || steps[1] != "复盘目标偏差" || steps[2] != "整理周报" {
		t.Fatalf("unexpected extracted steps: %#v", steps)
	}

	loc, _ := st.GetWeeklyReviewLocal()
	loc.LastReport = &preferences.CachedWeeklyReport{
		Week:      "2026-W49",
		Overview:  "进展顺利",
		NextSteps: []string{"推进发布", "清理历史待办"},
	}
	if err := st.SaveWeeklyReviewLocal(loc); err != nil {
		t.Fatal(err)
	}
	capLatest := wbbroker.Cap[weekly.WeeklyLatestReq, weekly.WeeklyLatestRes]("weekly.latest.v1")
	res, err := capLatest.Invoke(context.Background(), b, "schedule", weekly.WeeklyLatestReq{})
	if err != nil {
		t.Fatalf("invoke weekly.latest.v1: %v", err)
	}
	if res.Week != "2026-W49" || res.NoteID != "" || len(res.NextSteps) != 2 || res.NextSteps[0] != "推进发布" {
		t.Fatalf("unexpected capability response: %+v", res)
	}

	// 旧设备可能仍保存绑定正文。失效引用不能把旧内容继续交给调用者。
	loc.LastReport.NoteID = preferences.WeeklyReviewNoteID(loc.LastReport.Week)
	wm.Broker = nil
	res, err = capLatest.Invoke(t.Context(), b, "schedule", weekly.WeeklyLatestReq{})
	if err != nil || res.Week != "" || len(res.NextSteps) != 0 {
		t.Fatal("失权后返回旧版缓存", err)
	}
}

type countingReporter struct {
	module.Module
	id    string
	calls atomic.Int32
	delay time.Duration
}

func (r *countingReporter) ID() string { return r.id }
func (r *countingReporter) WeeklyStats(context.Context, time.Time, time.Time) (module.WeeklySection, error) {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	r.calls.Add(1)
	return module.WeeklySection{Module: r.id, Title: r.id, Metrics: []module.WeeklyMetric{{Label: "项", Current: 1}}}, nil
}

func TestWeeklyCurrent_ParallelAndCachedWithPermissionIsolation(t *testing.T) {
	st := &memoryRepo{cfg: preferences.DefaultWeeklyReviewSettings()}
	r1 := &countingReporter{id: "notes", delay: 40 * time.Millisecond}
	r2 := &countingReporter{id: "rss", delay: 40 * time.Millisecond}
	r3 := &countingReporter{id: "hot", delay: 40 * time.Millisecond}
	hotEnabled := true
	w := weekly.New(st, r1, r2, r3)
	w.FeatureEnabled = func(id string) bool {
		if id == "hot" {
			return hotEnabled
		}
		return true
	}

	router := chi.NewRouter()
	w.Mount(router)

	fetch := func() []string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/workspace/weekly/current", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Sections []module.WeeklySection `json:"sections"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(body.Sections))
		for _, s := range body.Sections {
			ids = append(ids, s.Module)
		}
		return ids
	}

	// First request runs reporters in parallel and preserves declaration order.
	start := time.Now()
	got1 := fetch()
	elapsed := time.Since(start)
	if strings.Join(got1, ",") != "notes,rss,hot,activity" {
		t.Fatalf("first sections = %v", got1)
	}
	if elapsed >= 110*time.Millisecond {
		t.Fatalf("expected parallel execution (<110ms), took %v", elapsed)
	}
	if r1.calls.Load() != 1 || r2.calls.Load() != 1 || r3.calls.Load() != 1 {
		t.Fatalf("unexpected call counts after first request: %d,%d,%d", r1.calls.Load(), r2.calls.Load(), r3.calls.Load())
	}

	// Second request within TTL hits cache without re-invoking reporters.
	got2 := fetch()
	if strings.Join(got2, ",") != "notes,rss,hot,activity" {
		t.Fatalf("cached sections = %v", got2)
	}
	if r1.calls.Load() != 1 || r2.calls.Load() != 1 || r3.calls.Load() != 1 {
		t.Fatalf("expected cache hit, got calls: %d,%d,%d", r1.calls.Load(), r2.calls.Load(), r3.calls.Load())
	}

	// Disabling a feature immediately changes cache key and omits disabled source.
	hotEnabled = false
	got3 := fetch()
	if strings.Join(got3, ",") != "notes,rss,activity" {
		t.Fatalf("after disabling hot = %v", got3)
	}
	if r1.calls.Load() != 2 || r2.calls.Load() != 2 || r3.calls.Load() != 1 {
		t.Fatalf("unexpected call counts after disable: %d,%d,%d", r1.calls.Load(), r2.calls.Load(), r3.calls.Load())
	}

	// Explicit invalidation forces recomputation.
	w.InvalidateSectionsCache()
	_ = fetch()
	if r1.calls.Load() != 3 {
		t.Fatalf("expected recompute after invalidation, got %d calls", r1.calls.Load())
	}
}
