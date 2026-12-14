package schedule

import (
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestSanitizeSourceRef(t *testing.T) {
	pctx := &PlannerContext{
		WeeklyNoteID:        "note-w",
		ValidTodoIDs:        map[string]store.ScheduleTodo{"td1": {ID: "td1"}},
		ValidProjectTaskIDs: map[string]plannerProjectTask{"tk1": {ID: "tk1"}},
		ValidPracticeSlugs:  map[string]bool{"two-sum": true},
		ValidCodelabRepoIDs: map[string]bool{"repo1": true},
		ValidCollectIDs:     map[string]bool{"c1": true},
		ValidRSSIDs:         map[string]bool{"a1": true},
	}
	cases := []struct{ kind, id, wantKind, wantID string }{
		{"todo", "td1", "todo", "td1"},
		{"todo", "ghost", "goal_new", ""},
		{"project_task", " tk1 ", "project_task", "tk1"},
		{"project_task", "ghost", "goal_new", ""},
		{"practice", "two-sum", "practice", "two-sum"},
		{"practice", "", "practice", ""},
		{"practice", "made-up", "practice", ""},
		{"codelab", "repo1", "codelab", "repo1"},
		{"codelab", "repo2", "codelab", ""},
		{"collect", "c1", "collect", "c1"},
		{"collect", "c9", "collect", ""},
		{"rss", "a1", "rss", "a1"},
		{"rss", "a9", "rss", ""},
		{"weekly", "", "weekly", "note-w"},
		{"weekly", "whatever", "weekly", "note-w"},
		{"goal_new", "x", "goal_new", ""},
		{"bogus", "x", "goal_new", ""},
	}
	for _, c := range cases {
		k, id := sanitizeSourceRef(pctx, c.kind, c.id)
		if k != c.wantKind || id != c.wantID {
			t.Errorf("sanitizeSourceRef(%q,%q) = (%q,%q), want (%q,%q)", c.kind, c.id, k, id, c.wantKind, c.wantID)
		}
	}
}

func TestRuleFallbackPlanCarriesSourceIDs(t *testing.T) {
	m := &Module{}
	pctx := &PlannerContext{
		MaxDailyFocus:    10,
		FreeMinutes:      600,
		Now:              time.Now(),
		WeeklyNoteID:     "note-w",
		WeeklyNextSteps:  []string{"写周报跟进"},
		PracticeCardsDue: 3,
		CodelabItems:     []codelabSummary{{RepoID: "repo1", RepoName: "r", NextStep: "main.go"}},
		RSSItems:         []rssSummary{{ID: "a1", Title: "文章"}},
		ValidGoalIDs:     map[string]store.Goal{},
	}
	plan := m.generateRuleFallbackPlan(pctx)
	got := map[string]string{}
	for _, it := range plan.Items {
		got[it.SourceKind] = it.SourceID
	}
	want := map[string]string{"weekly": "note-w", "practice": "", "codelab": "repo1", "rss": "a1"}
	for k, v := range want {
		if id, ok := got[k]; !ok || id != v {
			t.Errorf("fallback %s item source_id = %q (present=%v), want %q", k, id, ok, v)
		}
	}
}

func TestUniqueSourceKind(t *testing.T) {
	for _, k := range []string{"weekly", "codelab", "goal_new"} {
		if uniqueSourceKind(k) {
			t.Errorf("%s refs are shared and must not dedupe", k)
		}
	}
	for _, k := range []string{"todo", "project_task", "collect", "rss", "practice"} {
		if !uniqueSourceKind(k) {
			t.Errorf("%s refs should dedupe", k)
		}
	}
}
