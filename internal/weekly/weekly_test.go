package weekly_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wbbroker "github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/store"
	"dashbord/internal/weekly"
	"dashbord/modules/notes"
)

type failingReporter struct {
	module.Module
	err error
}

func (f failingReporter) ID() string    { return "broken" }
func (f failingReporter) Title() string { return "故障模块" }

func (f failingReporter) WeeklyStats(_ context.Context, _, _ time.Time) (module.WeeklySection, error) {
	return module.WeeklySection{Module: "broken", Title: "故障模块"}, f.err
}

// notesSink reaches nm through notes.create.v1 on a capability broker, as the flagship does.
func notesSink(nm *notes.Module) *wbbroker.Broker {
	b := wbbroker.New(func(id string) bool { return id != "notes" || nm.IsEnabled == nil || nm.IsEnabled() }, func() bool { return true })
	nm.RegisterCapabilities(b)
	return b
}

func newWeeklyTestEnv(t *testing.T) (*store.Store, *notes.Module, *weekly.Module) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	nm := notes.NewWithStore(st.NotesStore(), filepath.Join(dir, "notes"))
	wm := weekly.New(st, nm)
	wm.Broker = notesSink(nm)
	return st, nm, wm
}

func TestISOWeekBounds(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Sunday 2026-12-06 21:30 belongs to ISO week 2026-W49 (Mon 2026-11-30 .. Mon 2026-12-07).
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

	// Monday 00:00 belongs to the new week.
	mon := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	w2, f2, _, _, _ := weekly.ISOWeekBounds(mon)
	if w2 != "2026-W50" || f2.Format("2006-01-02") != "2026-12-07" {
		t.Fatalf("expected 2026-W50 starting 2026-12-07, got %s %v", w2, f2)
	}
}

func TestWeeklyReview_DisabledSkippedAndErrorIsolated(t *testing.T) {
	st, nm, _ := newWeeklyTestEnv(t)
	wm := weekly.New(st, nm, failingReporter{Module: nm, err: errors.New("db timeout")})
	wm.Broker = notesSink(nm)
	wm.FeatureEnabled = func(id string) bool {
		// Disable hot and practice so they must be skipped.
		return id != "hot" && id != "practice"
	}

	now := time.Date(2026, 12, 6, 21, 5, 0, 0, time.Local)
	wm.Now = func() time.Time { return now }
	_, from, to, _, _ := weekly.ISOWeekBounds(now)

	sections := wm.CollectWeeklySections(context.Background(), from, to)
	var sawNotes, sawError, sawHot, sawPractice bool
	for _, s := range sections {
		switch s.Module {
		case "notes":
			sawNotes = true
		case "hot":
			sawHot = true
		case "practice":
			sawPractice = true
		}
		if s.Error != "" {
			sawError = true
		}
	}
	if !sawNotes {
		t.Fatalf("expected notes section to be collected")
	}
	if !sawError {
		t.Fatalf("expected failing reporter error to be captured without aborting")
	}
	if sawHot || sawPractice {
		t.Fatalf("disabled modules must be skipped (hot=%v practice=%v)", sawHot, sawPractice)
	}
}

func TestWeeklyReview_DeterministicIDAndPreserveReflection(t *testing.T) {
	st, nm, wm := newWeeklyTestEnv(t)
	now := time.Date(2026, 12, 6, 21, 10, 0, 0, time.Local)
	wm.Now = func() time.Time { return now }

	// Seed a note so metrics are non-empty.
	ns := st.NotesStore()
	if _, err := ns.CreateNote(notes.Note{Title: "本周学习", Content: "内容"}); err != nil {
		t.Fatal(err)
	}

	// First generation creates root "周报" + deterministic week note.
	rep1, err := wm.GenerateWeeklyReview(context.Background(), now, false)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview 1: %v", err)
	}
	expectedID := store.WeeklyReviewNoteID("2026-W49")
	if rep1.NoteID != expectedID {
		t.Fatalf("expected deterministic note id %s, got %s", expectedID, rep1.NoteID)
	}
	root, err := ns.GetNote(store.WeeklyReviewRootID())
	if err != nil || root == nil || root.Title != "周报" {
		t.Fatalf("expected deterministic root note 周报, got %+v err=%v", root, err)
	}

	// User adds personal reflection under "## 我的反思".
	n, err := ns.GetNote(expectedID)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(n.Content, "（在这里补充你本周的想法与总结；重新生成周报时会保留本节内容）", "这周系统设计练得不错，下周继续坚持！", 1)
	if _, err := ns.UpdateNote(expectedID, notes.NotePatch{Content: &updated}); err != nil {
		t.Fatal(err)
	}

	// Second call with force=false returns existing note without overwriting.
	rep2, err := wm.GenerateWeeklyReview(context.Background(), now, false)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview 2: %v", err)
	}
	if !strings.Contains(rep2.Markdown, "这周系统设计练得不错") {
		t.Fatalf("force=false should return existing content with user reflection")
	}

	// Regenerate with force=true must preserve user's "## 我的反思" section and keep deterministic ID (no duplicate note).
	rep3, err := wm.GenerateWeeklyReview(context.Background(), now, true)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview force: %v", err)
	}
	if rep3.NoteID != expectedID {
		t.Fatalf("force regenerate changed note id: %s", rep3.NoteID)
	}
	nAfter, err := ns.GetNote(expectedID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nAfter.Content, "这周系统设计练得不错，下周继续坚持！") {
		t.Fatalf("force regenerate lost user reflection! content=\n%s", nAfter.Content)
	}
	// Verify only one weekly note exists under root.
	allNotes, _ := ns.ListNotes("")
	weekCount := 0
	for _, item := range allNotes {
		if item.ParentID == store.WeeklyReviewRootID() {
			weekCount++
		}
	}
	if weekCount != 1 {
		t.Fatalf("expected 1 weekly note under root, got %d", weekCount)
	}

	// Fallback when Notes module is disabled: still generates report & returns Markdown without error.
	wm.FeatureEnabled = func(id string) bool { return id != "notes" }
	nm.IsEnabled = func() bool { return false }
	prevWeekTime := now.AddDate(0, 0, -7) // 2026-W48
	repNoNotes, err := wm.GenerateWeeklyReview(context.Background(), prevWeekTime, true)
	if err != nil {
		t.Fatalf("GenerateWeeklyReview with notes disabled failed: %v", err)
	}
	if repNoNotes.NoteID != "" || !strings.Contains(repNoNotes.Markdown, "2026-W48") {
		t.Fatalf("expected local markdown fallback without note_id, got %+v", repNoNotes)
	}
}

func TestShouldAutoGenerate_Catchup(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := store.DefaultWeeklyReviewSettings()
	cfg.AutoEnabled = true
	cfg.Weekday = 0 // Sunday
	cfg.Hour = 21
	cfg.Minute = 0

	localOff := store.WeeklyReviewLocal{AutoGenOnThisDevice: false}
	sun2105 := time.Date(2026, 12, 6, 21, 5, 0, 0, loc)
	if _, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localOff); ok {
		t.Fatalf("should not auto-generate when AutoGenOnThisDevice=false")
	}

	localOn := store.WeeklyReviewLocal{AutoGenOnThisDevice: true}
	// Sunday 20:59 -> too early.
	sun2059 := time.Date(2026, 12, 6, 20, 59, 0, 0, loc)
	if _, _, ok := weekly.ShouldAutoGenerate(sun2059, cfg, localOn); ok {
		t.Fatalf("should not trigger before scheduled time 21:00")
	}

	// Sunday 21:05 -> triggers for 2026-W49.
	if wk, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localOn); !ok || wk != "2026-W49" {
		t.Fatalf("expected trigger for 2026-W49 at Sunday 21:05, got ok=%v wk=%s", ok, wk)
	}

	// Already generated for 2026-W49 -> does not trigger again.
	localDone := store.WeeklyReviewLocal{AutoGenOnThisDevice: true, LastAutoWeek: "2026-W49"}
	if _, _, ok := weekly.ShouldAutoGenerate(sun2105, cfg, localDone); ok {
		t.Fatalf("should not re-trigger for already generated week")
	}

	// Monday 09:00 startup catchup when Sunday 21:00 was missed -> catches up previous week 2026-W49!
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

	// 1. Markdown extraction
	steps := weekly.ExtractNextStepsFromMarkdown("# 每周回顾\n\n## 本周概览\nok\n\n## 下周建议\n\n1. 完成排程测试\n- 复盘目标偏差\n- [ ] 整理周报\n\n## 我的反思\n无\n")
	if len(steps) != 3 || steps[0] != "完成排程测试" || steps[1] != "复盘目标偏差" || steps[2] != "整理周报" {
		t.Fatalf("unexpected extracted steps: %#v", steps)
	}

	// 2. Capability returns latest cached report next steps
	loc, _ := st.GetWeeklyReviewLocal()
	loc.LastReport = &store.CachedWeeklyReport{
		Week:      "2026-W49",
		NoteID:    "weekly-49",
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
	if res.Week != "2026-W49" || res.NoteID != "weekly-49" || len(res.NextSteps) != 2 || res.NextSteps[0] != "推进发布" {
		t.Fatalf("unexpected capability response: %+v", res)
	}
}
