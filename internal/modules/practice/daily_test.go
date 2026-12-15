package practice

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func dailyOf(t *testing.T, p TodayPlan) string {
	t.Helper()
	if len(p.Items) == 0 || p.Items[0].Reason != "daily" {
		t.Fatalf("no daily item: %+v", p.Items)
	}
	return p.Items[0].Slug
}

func (e *testEnv) serveDaily(slug string, paid bool) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		fmt.Fprintf(w, `{"data":{"todayRecord":[{"date":"2026-12-07","question":{"questionFrontendId":"9001","title":"Official","translatedTitle":"官方","titleSlug":%q,"difficulty":"Hard","isPaidOnly":%v,"topicTags":[]}}]}}`, slug, paid)
	}))
	e.t.Cleanup(srv.Close)
	e.m.LC.endpoint = srv.URL
}

func TestBuiltinListsAreComplete(t *testing.T) {
	e := newEnv(t, false)
	known := map[string]bool{}
	problems, _ := e.st.ListPracticeProblems()
	for _, p := range problems {
		known[p.Slug] = true
	}
	for id, want := range map[string]int{"lc:hot100": 100, "lc:top150": 150, "lc:lcr": 75} {
		l, err := e.st.GetPracticeList(id)
		if err != nil || len(l.Slugs) != want {
			t.Fatalf("%s: %+v %v", id, l, err)
		}
		for _, slug := range l.Slugs {
			if !known[slug] {
				t.Fatalf("%s: no metadata for %s", id, slug)
			}
		}
	}
	// An install seeded with the old, shorter list is brought up to date.
	_ = e.st.SyncUpsertPracticeList(store.PracticeList{ID: "lc:hot100", Name: "LeetCode Hot 100", Kind: "builtin", Slugs: []string{"two-sum"}})
	e.m.seedBuiltins()
	if l, _ := e.st.GetPracticeList("lc:hot100"); len(l.Slugs) != 100 {
		t.Fatalf("not updated: %d", len(l.Slugs))
	}
	if code := e.call("PUT", "/lists/lc:hot100", map[string]any{"name": "x"}, nil); code != http.StatusBadRequest {
		t.Fatalf("built-in list was editable: %d", code)
	}
}

func TestDailyUsesOfficialProblemAndFallsBack(t *testing.T) {
	e := newEnv(t, false)
	hot, _ := e.st.GetPracticeList("lc:hot100")
	e.attemptAt(hot.Slugs[0], "good", e.now.AddDate(0, 0, -1))
	if got := dailyOf(t, e.m.buildTodayPlan(e.now)); got != hot.Slugs[1] {
		t.Fatalf("fallback should be the next unsolved problem %s, got %s", hot.Slugs[1], got)
	}

	// A members-only problem cannot be opened, so the fallback stays.
	e.serveDaily("locked", true)
	if err := e.m.fetchDaily(); err != nil {
		t.Fatal(err)
	}
	if got := dailyOf(t, e.m.buildTodayPlan(e.now)); got != hot.Slugs[1] {
		t.Fatalf("got %s", got)
	}

	e.serveDaily("official", false)
	if err := e.m.fetchDaily(); err != nil {
		t.Fatal(err)
	}
	p := e.m.buildTodayPlan(e.now)
	if got := dailyOf(t, p); got != "official" || p.Items[0].Difficulty != "Hard" || p.Items[0].TitleCN != "官方" {
		t.Fatalf("got %+v", p.Items[0])
	}
	// Solving the list problem after the official one was shown does not replace it.
	e.attemptAt(hot.Slugs[1], "good", e.now.Add(time.Hour))
	if got := dailyOf(t, e.m.buildTodayPlan(e.now.Add(2*time.Hour))); got != "official" {
		t.Fatalf("got %s", got)
	}
}

func TestSolvedFallbackIsNotReplacedByLateOfficialProblem(t *testing.T) {
	e := newEnv(t, false)
	fallback := dailyOf(t, e.m.buildTodayPlan(e.now))
	e.attemptAt(fallback, "good", e.now)
	e.now = e.now.Add(time.Hour)
	e.serveDaily("official", false)
	if err := e.m.fetchDaily(); err != nil {
		t.Fatal(err)
	}
	p := e.m.buildTodayPlan(e.now)
	if got := dailyOf(t, p); got != fallback || p.DailyDone != 1 {
		t.Fatalf("got %s, done %d", got, p.DailyDone)
	}
}

func TestRecommendSourceWorksThroughAList(t *testing.T) {
	e := newEnv(t, false)
	l, err := e.st.SavePracticeList(store.PracticeList{Name: "mine", Slugs: []string{"3sum", "two-sum", "coin-change", "lru-cache"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := e.st.GetPracticeSettings()
	cfg.DailyCount, cfg.IncludeReview, cfg.RecommendSource = 3, false, l.ID
	_ = e.st.SavePracticeSettings(cfg)
	e.attemptAt("two-sum", "good", e.now.AddDate(0, 0, -1))
	if got := slugsOf(e.m.buildTodayPlan(e.now)); got != "3sum,coin-change,lru-cache" {
		t.Fatalf("got %s", got)
	}
	// A list this device does not have counts as no list.
	cfg.RecommendSource = "gone"
	_ = e.st.SavePracticeSettings(cfg)
	if p := e.m.buildTodayPlan(e.now); len(p.Items) != 3 || p.Items[2].Reason != "weak_tag" {
		t.Fatalf("got %+v", p.Items)
	}
}

func TestProblemStatusFilters(t *testing.T) {
	e := newEnv(t, false)
	e.attemptAt("two-sum", "again", e.now.AddDate(0, 0, -9))
	e.attemptAt("two-sum", "good", e.now.AddDate(0, 0, -8)) // due again since
	e.attemptAt("3sum", "again", e.now.AddDate(0, 0, -3))
	e.attemptAt("coin-change", "easy", e.now) // not due yet
	_ = e.st.SavePracticeProblemFlags(store.PracticeProblemFlags{Slug: "3sum", Mastered: true})
	list := func(q string) (slugs []string) {
		var out struct {
			Items []struct {
				Slug string `json:"slug"`
			} `json:"items"`
			Tags []string `json:"tags"`
		}
		e.call("GET", "/problems?"+q, nil, &out)
		if len(out.Tags) == 0 {
			t.Fatal("no tags")
		}
		for _, it := range out.Items {
			slugs = append(slugs, it.Slug)
		}
		return slugs
	}
	for q, want := range map[string]string{"status=wrong": "two-sum", "status=due": "two-sum", "status=mastered": "3sum"} {
		if got := strings.Join(list(q), ","); got != want {
			t.Errorf("%s: got %s, want %s", q, got, want)
		}
	}
	fresh := list("status=new")
	for _, slug := range []string{"two-sum", "3sum", "coin-change"} {
		if slices.Contains(fresh, slug) {
			t.Errorf("%s listed as new", slug)
		}
	}
}

func TestUndoCardReview(t *testing.T) {
	e := newEnv(t, false)
	e.addCards(1)
	var q queueResp
	e.call("GET", "/review", nil, &q)
	id := q.Cards[0].Card.ID
	var out struct {
		Review store.PracticeCardReview `json:"review"`
	}
	if code := e.call("POST", "/cards/"+id+"/review", map[string]any{"grade": "good"}, &out); code != 200 {
		t.Fatalf("grade: %d", code)
	}
	rid := out.Review.ID
	if code := e.call("DELETE", "/card-reviews/"+rid, nil, nil); code != 200 {
		t.Fatalf("undo: %d", code)
	}
	if code := e.call("DELETE", "/card-reviews/"+rid, nil, nil); code != http.StatusNotFound {
		t.Fatalf("second undo: %d", code)
	}
	e.call("GET", "/review", nil, &q)
	if len(q.Cards) != 1 || !q.Cards[0].IsNew {
		t.Fatalf("card is not new again: %+v", q.Cards)
	}
}

func TestBatchCards(t *testing.T) {
	e := newEnv(t, false)
	e.addCards(3)
	cards, _ := e.st.ListPracticeCards("", "")
	ids := []string{cards[0].ID, cards[1].ID, "gone"}
	deck, _ := e.st.SavePracticeDeck(store.PracticeDeck{Name: "d"})
	var out struct {
		Done int `json:"done"`
	}
	do := func(body map[string]any) int {
		body["ids"] = ids
		return e.call("POST", "/cards/batch", body, &out)
	}
	if code := do(map[string]any{"action": "move", "deck_id": deck.ID}); code != 200 || out.Done != 2 {
		t.Fatalf("move: %d %+v", code, out)
	}
	if code := do(map[string]any{"action": "status", "status": "suspended"}); code != 200 {
		t.Fatalf("status: %d", code)
	}
	if got, _ := e.st.ListPracticeCards(deck.ID, "suspended"); len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	for _, bad := range []map[string]any{{"action": "move", "deck_id": "nope"}, {"action": "status", "status": "x"}, {"action": "x"}} {
		if code := do(bad); code != http.StatusBadRequest {
			t.Fatalf("%v: %d", bad, code)
		}
	}
	do(map[string]any{"action": "delete"})
	if got, _ := e.st.ListPracticeCards("", ""); len(got) != 1 {
		t.Fatalf("got %d", len(got))
	}
}

func TestAnkiTSVRoundTrip(t *testing.T) {
	in := store.PracticeCard{Front: "# a <b>\nline 2", Back: "x && y\tz", Tags: []string{"two words", "go"}}
	tsv := ExportCardsAnkiTSV([]store.PracticeCard{in})
	if !strings.Contains(tsv, "#html:true") || !strings.Contains(tsv, "# a &lt;b&gt;<br>line 2\tx &amp;&amp; y    z\ttwo_words go") {
		t.Fatalf("got %q", tsv)
	}
	got := ParseCardsAnkiTSV(tsv)
	if len(got) != 1 || got[0].Front != in.Front || len(got[0].Tags) != 2 {
		t.Fatalf("got %+v", got)
	}
}
