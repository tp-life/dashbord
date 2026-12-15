package practice

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

var cst = time.FixedZone("CST", 8*3600)

// fakeLLM is an OpenAI-compatible endpoint whose reply (or failure) tests control.
type fakeLLM struct {
	mu      sync.Mutex
	reply   string
	fail    bool
	prompts []string
}

func (f *fakeLLM) set(reply string, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply, f.fail = reply, fail
}

func (f *fakeLLM) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return ""
	}
	return f.prompts[len(f.prompts)-1]
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	var sb strings.Builder
	for _, m := range body.Messages {
		sb.WriteString(m.Role + ": " + m.Content + "\n")
	}
	f.mu.Lock()
	f.prompts = append(f.prompts, sb.String())
	reply, fail := f.reply, f.fail
	f.mu.Unlock()
	if fail {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	chunk, _ := json.Marshal(map[string]any{"model": "fake", "choices": []any{map[string]any{"delta": map[string]string{"content": reply}}}})
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
}

type testEnv struct {
	t   *testing.T
	st  *store.Store
	m   *Module
	llm *fakeLLM
	h   http.Handler
	now time.Time
}

func newEnv(t *testing.T, withAI bool) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(dir + "/master.key")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir+"/t.db", cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &testEnv{t: t, st: st, llm: &fakeLLM{reply: "ok"}, now: time.Date(2026, 12, 7, 9, 0, 0, 0, cst)}
	if withAI {
		srv := httptest.NewServer(e.llm)
		t.Cleanup(srv.Close)
		if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: srv.URL, Model: "fake", APIKey: "k"}, false); err != nil {
			t.Fatal(err)
		}
	}
	e.m = New(st, nil, ai.New(st), nil, t.TempDir())
	e.m.Now = func() time.Time { return e.now }
	// Tests never reach the real leetcode.cn.
	dead := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(dead.Close)
	e.m.LC.endpoint = dead.URL
	r := chi.NewRouter()
	e.m.Mount(r)
	e.h = r
	return e
}

func (e *testEnv) call(method, path string, body, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest(method, "/practice"+path, rd))
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v (%s)", method, path, err, rec.Body.String())
		}
	}
	return rec.Code
}

func (e *testEnv) attemptAt(slug, grade string, at time.Time) {
	e.t.Helper()
	if _, err := e.st.CreatePracticeAttempt(store.PracticeAttempt{Slug: slug, Grade: grade, FinishedAt: at}); err != nil {
		e.t.Fatal(err)
	}
}

func slugsOf(p TodayPlan) string {
	var s []string
	for _, it := range p.Items {
		s = append(s, it.Slug)
	}
	return strings.Join(s, ",")
}

func TestTodayPlanStaysStableWhileWorkingThroughIt(t *testing.T) {
	e := newEnv(t, false)
	cfg, _ := e.st.GetPracticeSettings()
	cfg.DailyCount = 3
	_ = e.st.SavePracticeSettings(cfg)
	e.attemptAt("two-sum", "good", e.now.AddDate(0, 0, -5))
	e.attemptAt("3sum", "good", e.now.AddDate(0, 0, -4))

	before := e.m.buildTodayPlan(e.now)
	if len(before.Items) != 3 {
		t.Fatalf("want 3 items, got %s", slugsOf(before))
	}
	for i, it := range before.Items {
		e.now = e.now.Add(20 * time.Minute)
		if code := e.call("POST", "/problems/"+it.Slug+"/attempts", map[string]any{"grade": "good"}, nil); code != 200 {
			t.Fatalf("attempt: %d", code)
		}
		after := e.m.buildTodayPlan(e.now)
		if slugsOf(after) != slugsOf(before) {
			t.Fatalf("plan changed after %d done: %s -> %s", i+1, slugsOf(before), slugsOf(after))
		}
		if after.DailyDone != i+1 {
			t.Fatalf("want %d done, got %d", i+1, after.DailyDone)
		}
	}
}

type queueResp struct {
	Problems []struct {
		Slug string `json:"slug"`
	} `json:"problems"`
	Cards []CardUnit `json:"cards"`
}

func (e *testEnv) addCards(n int) {
	for i := 0; i < n; i++ {
		if _, err := e.st.SavePracticeCard(store.PracticeCard{Front: fmt.Sprintf("q%02d", i), Back: "a"}); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestDailyCardLimitsCountWhatWasReviewedToday(t *testing.T) {
	e := newEnv(t, false)
	e.addCards(15)
	var q queueResp
	e.call("GET", "/review", nil, &q)
	if len(q.Cards) != 10 {
		t.Fatalf("want 10 new cards, got %d", len(q.Cards))
	}
	for left := 10; left > 0; left-- {
		e.now = e.now.Add(time.Minute)
		e.call("POST", "/cards/"+q.Cards[0].Card.ID+"/review", map[string]any{"grade": "good"}, nil)
		q = queueResp{}
		e.call("GET", "/review", nil, &q)
		if len(q.Cards) != left-1 {
			t.Fatalf("want %d cards left, got %d", left-1, len(q.Cards))
		}
		if _, due := e.m.countDue(e.now); due != left-1 {
			t.Fatalf("countDue = %d, want %d", due, left-1)
		}
	}
	// The next day the limit starts over: 10 due reviews plus the 5 remaining new cards.
	e.now = e.now.AddDate(0, 0, 1)
	q = queueResp{}
	e.call("GET", "/review", nil, &q)
	if len(q.Cards) != 15 {
		t.Fatalf("next day: want 15, got %d", len(q.Cards))
	}
}

func TestDueByLocalCalendarDay(t *testing.T) {
	at := time.Date(2026, 12, 6, 21, 0, 0, 0, cst)
	st := ReplaySM2([]ReviewEvent{{ID: "a", At: at, Grade: "good"}})
	if st.IsDue(at.Add(2 * time.Hour)) {
		t.Fatal("must not be due again the same evening")
	}
	if !st.IsDue(time.Date(2026, 12, 7, 7, 0, 0, 0, cst)) {
		t.Fatal("card reviewed last night must be due this morning")
	}
	if d := st.OverdueDays(time.Date(2026, 12, 7, 23, 0, 0, 0, cst)); d != 0 {
		t.Fatalf("due today, got overdue %d", d)
	}
	if d := st.OverdueDays(time.Date(2026, 12, 9, 1, 0, 0, 0, cst)); d != 2 {
		t.Fatalf("want 2 days overdue, got %d", d)
	}
}

func TestInterviewSurvivesAIFailure(t *testing.T) {
	e := newEnv(t, true)
	var iv store.PracticeInterview
	e.call("POST", "/interviews", map[string]any{"kind": "algo", "topic": "two-sum"}, &iv)

	e.llm.set("", true)
	if code := e.call("POST", "/interviews/"+iv.ID+"/message", map[string]any{"content": "我的回答"}, nil); code != http.StatusBadGateway {
		t.Fatalf("message: want 502, got %d", code)
	}
	if msgs, _ := e.st.ListInterviewMessages(iv.ID); len(msgs) != 1 {
		t.Fatalf("failed turn must not be stored, got %d messages", len(msgs))
	}
	if code := e.call("POST", "/interviews/"+iv.ID+"/finish", nil, nil); code != http.StatusBadGateway {
		t.Fatalf("finish: want 502, got %d", code)
	}
	if cur, _ := e.st.GetPracticeInterview(iv.ID); cur.Status != "active" || cur.Report != "" {
		t.Fatalf("interview must stay active: %+v", cur)
	}

	e.llm.set("那么如何扩容？", false)
	if code := e.call("POST", "/interviews/"+iv.ID+"/message", map[string]any{"content": "我的回答"}, nil); code != 200 {
		t.Fatalf("retry: %d", code)
	}
	if msgs, _ := e.st.ListInterviewMessages(iv.ID); len(msgs) != 3 || msgs[1].Role != "user" || msgs[2].Role != "assistant" {
		t.Fatalf("unexpected transcript: %+v", msgs)
	}
	e.llm.set(`{"scores":{"架构权衡":4},"weak_tags":["哈希表","瞎编标签"],"report_md":"不错","cards":[]}`, false)
	if code := e.call("POST", "/interviews/"+iv.ID+"/finish", nil, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	cur, _ := e.st.GetPracticeInterview(iv.ID)
	if cur.Status != "finished" || cur.Report != "不错" {
		t.Fatalf("not finished: %+v", cur)
	}
	if len(cur.WeakTags) != 1 || cur.WeakTags[0] != "哈希表" {
		t.Fatalf("weak tags must be limited to catalog tags: %v", cur.WeakTags)
	}
	if !e.m.interviewWeakTagSet(e.now.AddDate(0, 0, 10))["哈希表"] || e.m.interviewWeakTagSet(e.now.AddDate(0, 0, 40))["哈希表"] {
		t.Fatal("weak tags must expire after 30 days")
	}
}

func TestInterviewWithoutAIStillRecordsAndFinishes(t *testing.T) {
	e := newEnv(t, false)
	var iv store.PracticeInterview
	e.call("POST", "/interviews", map[string]any{"kind": "algo", "topic": "two-sum"}, &iv)
	if code := e.call("POST", "/interviews/"+iv.ID+"/message", map[string]any{"content": "hi"}, nil); code != 200 {
		t.Fatalf("message: %d", code)
	}
	if code := e.call("POST", "/interviews/"+iv.ID+"/finish", nil, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	if cur, _ := e.st.GetPracticeInterview(iv.ID); cur.Status != "finished" {
		t.Fatal("must finish without AI")
	}
}

func TestAttemptIsSavedBeforeAIReview(t *testing.T) {
	e := newEnv(t, true)
	e.llm.set("", true)
	var att store.PracticeAttempt
	if code := e.call("POST", "/problems/two-sum/attempts", map[string]any{"grade": "good", "code": "func twoSum() {}"}, &att); code != 200 || att.ID == "" {
		t.Fatalf("attempt: %d %+v", code, att)
	}
	if code := e.call("POST", "/attempts/"+att.ID+"/review", nil, nil); code != http.StatusBadGateway {
		t.Fatalf("review: want 502, got %d", code)
	}
	e.llm.set("O(n) 最优", false)
	if code := e.call("POST", "/attempts/"+att.ID+"/review", nil, &att); code != 200 || att.AIReview != "O(n) 最优" {
		t.Fatalf("review: %d %+v", code, att)
	}
	if cur, _ := e.st.GetPracticeAttempt(att.ID); cur.AIReview != "O(n) 最优" || cur.Grade != "good" {
		t.Fatalf("review not stored: %+v", cur)
	}
}

func TestAskProblemSendsStatementAndHistory(t *testing.T) {
	e := newEnv(t, true)
	body := map[string]any{"question": "为什么？", "history": []map[string]string{{"q": "用什么结构", "a": "哈希表存下标"}}}
	if code := e.call("POST", "/problems/two-sum/ask", body, nil); code != 200 {
		t.Fatalf("ask: %d", code)
	}
	p := e.llm.last()
	for _, want := range []string{"整数数组", "用什么结构", "哈希表存下标", "为什么？"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt misses %q:\n%s", want, p)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("数组和目标", 3); got != "数组和" {
		t.Fatalf("got %q", got)
	}
}

// fakeLeetCode serves total problems page by page.
func fakeLeetCode(t *testing.T, total int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables struct {
				Limit int `json:"limit"`
				Skip  int `json:"skip"`
			} `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		qs := []map[string]any{}
		for i := body.Variables.Skip; i < total && len(qs) < body.Variables.Limit; i++ {
			qs = append(qs, map[string]any{"frontendQuestionId": fmt.Sprint(10000 + i), "title": "T", "titleCn": "题", "titleSlug": fmt.Sprintf("p-%d", i), "difficulty": "EASY"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"problemsetQuestionList": map[string]any{"total": total, "questions": qs}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCatalogSyncFetchesEveryPage(t *testing.T) {
	e := newEnv(t, false)
	e.m.LC.endpoint = fakeLeetCode(t, 230).URL
	e.m.LC.minGap = time.Millisecond
	base, _ := e.st.ListPracticeProblems()
	if code := e.call("POST", "/problems/sync-catalog", nil, nil); code != http.StatusAccepted {
		t.Fatalf("sync: %d", code)
	}
	var s CatalogSyncStatus
	for i := 0; i < 200; i++ {
		e.call("GET", "/problems/sync-catalog", nil, &s)
		if !s.Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Running || s.Error != "" || s.Done != 230 || s.Total != 230 {
		t.Fatalf("status: %+v", s)
	}
	if all, _ := e.st.ListPracticeProblems(); len(all) != len(base)+230 {
		t.Fatalf("want %d problems, got %d", len(base)+230, len(all))
	}
}

func TestPlannerSummaryReportsWhatIsDue(t *testing.T) {
	e := newEnv(t, false)
	e.addCards(3)
	e.attemptAt("two-sum", "good", e.now.AddDate(0, 0, -5))
	s := e.m.PlannerSummary(e.now)
	if s.CardsDue != 3 {
		t.Fatalf("cards due = %d", s.CardsDue)
	}
	found := false
	for _, p := range s.Problems {
		found = found || p.Slug == "two-sum"
	}
	if !found {
		t.Fatalf("due problem missing: %+v", s.Problems)
	}
}

func TestReadingStepsCountTowardsTheStreak(t *testing.T) {
	e := newEnv(t, false)
	e.attemptAt("two-sum", "again", e.now.AddDate(0, 0, -1))
	rt, err := e.st.SaveCodelabRoute(store.CodelabRoute{RepoID: "r", Goal: "g", Steps: []store.CodelabRouteStep{{File: "a.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SaveCodelabProgress(store.CodelabProgress{RouteID: rt.ID, StepIndex: 0, DoneAt: e.now.Unix()}); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Streak  int            `json:"streak"`
		Solved  int            `json:"solved_problems"`
		Heatmap map[string]int `json:"heatmap"`
	}
	e.call("GET", "/stats", nil, &st)
	if st.Streak != 2 || st.Heatmap["2026-12-07"] != 1 || st.Heatmap["2026-12-06"] != 1 {
		t.Fatalf("%+v", st)
	}
	if st.Solved != 0 {
		t.Fatalf("a failed attempt is not a solved problem: %+v", st)
	}
}
