package schedule

import (
	"strings"
	"testing"
	"time"
)

func TestSanitizeSourceRef(t *testing.T) {
	pctx := &PlannerContext{
		WeeklyNoteID:        "note-w",
		ValidTodoIDs:        map[string]ScheduleTodo{"td1": {ID: "td1"}},
		ValidProjectTaskIDs: map[string]plannerProjectTask{"tk1": {ID: "tk1"}},
		ValidPracticeSlugs:  map[string]bool{"two-sum": true},
		ValidCodelabRepoIDs: map[string]bool{"repo1": true},
		ValidCollectIDs:     map[string]bool{"c1": true},
		ValidRSSIDs:         map[string]bool{"a1": true},
		ValidNotes:          map[string]string{"n1": "架构设计"},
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
		{"note", "n1", "note", "n1"},
		{"note", "n9", "goal_new", ""},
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

func TestSanitizeSourceTargetsMultiProblem(t *testing.T) {
	pctx := &PlannerContext{
		PracticeProblems: []practiceSummary{
			{Slug: "two-sum", Title: "两数之和", Difficulty: "Easy"},
			{Slug: "lru-cache", Title: "LRU 缓存", Difficulty: "Medium"},
		},
		ValidPracticeSlugs: map[string]bool{"two-sum": true, "lru-cache": true},
		ValidPractice: map[string]practiceSummary{
			"two-sum":   {Slug: "two-sum", Title: "两数之和", Difficulty: "Easy"},
			"lru-cache": {Slug: "lru-cache", Title: "LRU 缓存", Difficulty: "Medium"},
		},
		ValidRSSIDs: map[string]bool{"a1": true, "a2": true},
		ValidRSS: map[string]rssSummary{
			"a1": {ID: "a1", Title: "Go 调度器"},
			"a2": {ID: "a2", Title: "SQLite WAL"},
		},
	}

	// Explicit source_ids array
	k, id, targets := sanitizeSourceTargets(pctx, "practice", "two-sum", []string{"two-sum", "lru-cache", "bogus"}, "刷两道题", "")
	if k != "practice" || id != "two-sum" || len(targets) != 2 {
		t.Fatalf("explicit source_ids = (%q,%q,%+v), want 2 targets", k, id, targets)
	}
	if targets[0].ID != "two-sum" || targets[1].ID != "lru-cache" || targets[1].Label != "LRU 缓存" {
		t.Fatalf("unexpected targets: %+v", targets)
	}

	// Comma-separated source_id
	k, id, targets = sanitizeSourceTargets(pctx, "practice", "two-sum, lru-cache", nil, "刷题", "")
	if k != "practice" || id != "two-sum" || len(targets) != 2 {
		t.Fatalf("comma source_id = (%q,%q,%+v), want 2 targets", k, id, targets)
	}

	// Empty source_id but titles mentioned in title/description
	k, id, targets = sanitizeSourceTargets(pctx, "practice", "", nil, "完成两数之和和LRU缓存", "")
	if k != "practice" || id != "two-sum" || len(targets) != 2 {
		t.Fatalf("title-detected = (%q,%q,%+v), want 2 targets", k, id, targets)
	}

	// Multi-article RSS
	k, id, targets = sanitizeSourceTargets(pctx, "rss", "", []string{"a1", "a2"}, "阅读两篇文章", "")
	if k != "rss" || id != "a1" || len(targets) != 2 {
		t.Fatalf("multi-rss = (%q,%q,%+v), want 2 targets", k, id, targets)
	}
}

func TestRenderPromptContextIncludesAllSources(t *testing.T) {
	pctx := &PlannerContext{
		PlanDate:       "2026-12-25",
		Now:            time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC),
		AvailableHours: 4,
		FreeMinutes:    240,
		MaxDailyFocus:  4,
		ActiveSources:  DefaultPlannerSources(),
		RecentDigests:  []noteDigestSummary{{NoteID: "n1", Title: "系统设计", Summary: "梳理缓存", UpdatedAt: time.Now()}},
		WeeklyNoteID:   "nw1",
		WeeklyNextSteps: []string{"推进发布"},
		PracticeCardsDue: 5,
		PracticeProblems: []practiceSummary{{Slug: "two-sum", Title: "两数之和", Difficulty: "Easy"}},
		CodelabItems:     []codelabSummary{{RepoID: "repo1", RepoName: "etcd", Route: "进度 1/4"}},
		CollectItems:     []collectSummary{{ID: "c1", Title: "分布式共识", Kind: "link", Site: "blog"}},
		RSSItems:         []rssSummary{{ID: "a1", Title: "SQLite 内部原理", Later: true}},
	}
	prompt := pctx.RenderPromptContext()
	for _, want := range []string{
		"[note_id=n1]",
		`source_id="nw1"`,
		"[slug=two-sum]",
		"source_ids",
		"[repo_id=repo1]",
		"[collect_id=c1]",
		"[article_id=a1]",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("RenderPromptContext() missing %q\n%s", want, prompt)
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
		PracticeProblems: []practiceSummary{
			{Slug: "two-sum", Title: "两数之和", Difficulty: "Easy"},
			{Slug: "lru-cache", Title: "LRU 缓存", Difficulty: "Medium"},
		},
		CodelabItems: []codelabSummary{{RepoID: "repo1", RepoName: "r", NextStep: "main.go"}},
		CollectItems: []collectSummary{{ID: "c1", Title: "收藏条目"}},
		RSSItems:     []rssSummary{{ID: "a1", Title: "文章"}},
		ValidGoalIDs: map[string]Goal{},
	}
	plan := m.generateRuleFallbackPlan(pctx)
	var practiceProblemsItem *DailyPlanItem
	got := map[string]string{}
	for i := range plan.Items {
		it := &plan.Items[i]
		if it.SourceKind == "practice" && len(it.Targets) > 0 {
			practiceProblemsItem = it
		} else {
			got[it.SourceKind] = it.SourceID
		}
	}
	if practiceProblemsItem == nil || len(practiceProblemsItem.Targets) != 2 {
		t.Fatalf("expected multi-problem practice item with 2 targets, got %+v", practiceProblemsItem)
	}
	want := map[string]string{"weekly": "note-w", "practice": "", "codelab": "repo1", "collect": "c1", "rss": "a1"}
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
	for _, k := range []string{"todo", "project_task", "collect", "rss", "practice", "note"} {
		if !uniqueSourceKind(k) {
			t.Errorf("%s refs should dedupe", k)
		}
	}
}
