package schedule_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/crypto"
	"dashbord/internal/modules/notes"
	"dashbord/internal/modules/schedule"
	"dashbord/internal/store"
)

type mockPlannerLLM struct {
	calls   int
	prompts []string
	replyFn func(prompt string) string
}

func (m *mockPlannerLLM) Configured() bool { return true }
func (m *mockPlannerLLM) Stream(_ context.Context, req ai.Request, _ func(string)) (ai.Result, error) {
	m.calls++
	var p string
	if len(req.Messages) > 0 {
		p = req.Messages[0].Content
	}
	m.prompts = append(m.prompts, p)
	text := "{}"
	if m.replyFn != nil {
		text = m.replyFn(p)
	}
	return ai.Result{Text: text, Model: "mock-llm"}, nil
}

func openPlannerTestEnv(t *testing.T) (*store.Store, *schedule.Module) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mod := schedule.New(st)
	mod.NoteDecryptor = notes.DecryptNoteLock
	mod.SetClock(func() time.Time { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local) })
	return st, mod
}

func TestPlannerMemory_HashDedupExclusionAndEncryptedNotes(t *testing.T) {
	st, mod := openPlannerTestEnv(t)
	llm := &mockPlannerLLM{
		replyFn: func(prompt string) string {
			if strings.Contains(prompt, "个人日常与状态画像") {
				return "## 长期方向与背景\n专注系统编程与健康作息。\n## 近期重心与项目\n推进 Rust 学习。"
			}
			// Extract note_id values from prompt to return matching digests.
			var items []string
			for _, line := range strings.Split(prompt, "\n") {
				if strings.HasPrefix(line, "=== NOTE note_id=") {
					rest := strings.TrimPrefix(line, "=== NOTE note_id=")
					id := strings.SplitN(rest, " ", 2)[0]
					items = append(items, `{"note_id":"`+id+`","summary":"摘要-`+id+`","themes":["Rust"],"goal_hints":["学好 Rust"],"daily_signals":["上午效率高"]}`)
				}
			}
			return "[" + strings.Join(items, ",") + "]"
		},
	}
	mod.AI = llm

	// Create normal note, excluded parent + child note, and password-locked note.
	n1, err := st.CreateNote(store.Note{Title: "本周学习日志", Content: "今天学习了 Rust 异步编程和 tokio 调度器原理，计划本周完成小项目。"})
	if err != nil {
		t.Fatal(err)
	}
	parentEx, err := st.CreateNote(store.Note{Title: "私密目录", Content: "这一整棵目录树都不应被 AI 读取。", AIExclude: true})
	if err != nil {
		t.Fatal(err)
	}
	childEx, err := st.CreateNote(store.Note{ParentID: parentEx.ID, Title: "私密子笔记", Content: "子笔记即使本身 ai_exclude=0 也应继承父级排除。"})
	if err != nil {
		t.Fatal(err)
	}

	// Create a locked note via notes module handler helper logic using real lock encryption.
	notesMod := notes.New(st, filepath.Join(t.TempDir(), "assets"))
	lockedNote, err := st.CreateNote(store.Note{Title: "加密日记", Content: "秘密计划：每天晚上跑 5 公里，保持精力充沛，今年跑完半马。"})
	if err != nil {
		t.Fatal(err)
	}
	if err := notesMod.LockNoteForTest(lockedNote.ID, "vault-pass-123"); err != nil {
		t.Fatal(err)
	}

	// Save common unlock password in planner_settings.
	cfg := store.DefaultPlannerSettings()
	cfg.NoteUnlockPassword = "vault-pass-123"
	if _, err := st.SavePlannerSettings(cfg, false); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	res1, err := mod.DigestNotes(ctx, schedule.DigestModeRecent)
	if err != nil {
		t.Fatal(err)
	}
	if res1.Digested != 2 || res1.LockedDecrypted != 1 || res1.SkippedExcluded != 2 {
		t.Fatalf("unexpected first digest result: %+v", res1)
	}
	// Ensure excluded child was never digested.
	if _, err := st.GetNoteDigest(childEx.ID); err != store.ErrNotFound {
		t.Fatalf("excluded child note should not have digest, got err=%v", err)
	}
	// Ensure locked note WAS digested!
	if d, err := st.GetNoteDigest(lockedNote.ID); err != nil || !d.SourceLocked {
		t.Fatalf("expected locked note digest with SourceLocked=true, got %+v err=%v", d, err)
	}

	// Second run with ZERO edits must make ZERO AI calls (0 tokens)!
	callsBefore := llm.calls
	res2, err := mod.DigestNotes(ctx, schedule.DigestModeRecent)
	if err != nil {
		t.Fatal(err)
	}
	if llm.calls != callsBefore || res2.Digested != 0 || res2.SkippedUnchange < 2 {
		t.Fatalf("expected 0 AI calls on unchanged notes: callsBefore=%d after=%d res=%+v", callsBefore, llm.calls, res2)
	}

	// Marking n1 excluded purges its digest and marks profile NeedsRebuild.
	_, purged, err := st.SetNoteAIExclude(n1.ID, true)
	if err != nil || purged != 1 {
		t.Fatalf("SetNoteAIExclude failed: purged=%d err=%v", purged, err)
	}
	prof, _ := st.GetAIUserProfile()
	if !prof.NeedsRebuild {
		t.Fatalf("expected profile NeedsRebuild=true after excluding digested note")
	}
}

func TestPlanner_ConfigurableSourcesAdoptScheduleAndFallback(t *testing.T) {
	st, mod := openPlannerTestEnv(t)
	ctx := context.Background()

	goal, err := st.CreateGoal(store.Goal{Title: "三个月精通 Go 并发", Horizon: store.GoalHorizonQuarterly, Priority: 3})
	if err != nil {
		t.Fatal(err)
	}
	todo, err := st.CreateScheduleTodo(store.ScheduleTodo{Title: "整理 context 取消链路笔记", GoalID: goal.ID, Priority: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAIUserProfile(store.AIUserProfile{Content: "用户喜欢上午深度编程"}); err != nil {
		t.Fatal(err)
	}

	// 1. Test configurable source filtering: disable Notes & Todos, keep only Goals.
	cfg := store.DefaultPlannerSettings()
	cfg.Sources = store.PlannerSources{Goals: true, Todos: false, Notes: false}
	if _, err := st.SavePlannerSettings(cfg, false); err != nil {
		t.Fatal(err)
	}
	pctx := mod.CollectPlannerContext(time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local), "2026-12-14", cfg, nil)
	promptText := pctx.RenderPromptContext()
	if !strings.Contains(promptText, "三个月精通 Go 并发") {
		t.Fatalf("expected goal in prompt when goals=true")
	}
	if strings.Contains(promptText, "整理 context 取消链路笔记") || strings.Contains(promptText, "用户喜欢上午深度编程") {
		t.Fatalf("disabled sources leaked into prompt!\n%s", promptText)
	}

	// 2. Test zero-AI deterministic fallback + Adopt materialization + Schedule to calendar.
	plan, err := mod.GenerateDailyPlan(ctx, schedule.GeneratePlanRequest{
		Date:           "2026-12-14",
		SkipNoteDigest: true,
		SourcesOverride: &store.PlannerSources{
			Goals: true,
			Todos: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Model != "rule-fallback" || len(plan.Items) == 0 {
		t.Fatalf("expected rule-fallback plan with items, got %+v", plan)
	}

	// Also test AI plan with hallucinated IDs gets sanitized cleanly.
	mod.AI = &mockPlannerLLM{
		replyFn: func(prompt string) string {
			return `{
				"summary": "今天聚焦 Go 并发",
				"focus_note": "上午做最难的",
				"items": [
					{"title": "整理 context 取消链路笔记", "is_top": true, "est_minutes": 30, "reason": "推进目标", "goal_id": "` + goal.ID + `", "source_kind": "todo", "source_id": "` + todo.ID + `"},
					{"title": "手写一个 worker pool 练习", "is_top": false, "est_minutes": 45, "reason": "实战巩固", "goal_id": "fake-goal-id", "source_kind": "todo", "source_id": "fake-todo-id"}
				],
				"goal_suggestions": [
					{"kind": "new_milestone", "title": "本月写完并发实战 Demo", "description": "3个小项目", "horizon": "monthly", "parent_id": "` + goal.ID + `", "reason": "细化里程碑"}
				]
			}`
		},
	}
	aiPlan, err := mod.GenerateDailyPlan(ctx, schedule.GeneratePlanRequest{
		Date:            "2026-12-14",
		ReplaceAdopted:  true,
		SkipNoteDigest:  true,
		SourcesOverride: &store.PlannerSources{Goals: true, Todos: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(aiPlan.Items) != 2 {
		t.Fatalf("expected 2 AI items, got %d", len(aiPlan.Items))
	}
	// Item 2's hallucinated goal_id & todo_id must be sanitized!
	if aiPlan.Items[1].GoalID != "" || aiPlan.Items[1].SourceKind != "goal_new" || aiPlan.Items[1].SourceID != "" {
		t.Fatalf("hallucinated IDs not sanitized: %+v", aiPlan.Items[1])
	}

	// Adopt all -> item 1 binds existing todo, item 2 materializes a brand-new real ScheduleTodo!
	adopted, err := mod.AdoptPlanItems("2026-12-14", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.Items[0].TodoID != todo.ID || adopted.Items[1].TodoID == "" || adopted.Items[1].TodoID == todo.ID {
		t.Fatalf("adopt materialization mismatch: %+v", adopted.Items)
	}
	if _, err := st.GetScheduleTodo(adopted.Items[1].TodoID); err != nil {
		t.Fatalf("materialized todo not persisted in store: %v", err)
	}

	// Schedule item 1 into today's calendar -> creates ScheduleEvent!
	ev, scheduledPlan, err := mod.SchedulePlanItemToCalendar("2026-12-14", adopted.Items[0].ID, nil, nil)
	if err != nil || ev.ID == "" || scheduledPlan.Items[0].EventID != ev.ID {
		t.Fatalf("schedule item to calendar failed: ev=%+v err=%v", ev, err)
	}

	// Accept goal suggestion -> creates child milestone under goal.ID!
	createdGoal, _, err := mod.AcceptGoalSuggestion("2026-12-14", adopted.GoalSuggestions[0].ID)
	if err != nil || createdGoal.ParentID != goal.ID {
		t.Fatalf("accept goal suggestion failed: g=%+v err=%v", createdGoal, err)
	}

	// WhatNow fallback check (with nil AI)
	mod.AI = nil
	wn, err := mod.WhatNow(ctx, schedule.WhatNowRequest{AvailableMinutes: 30, Energy: "medium"})
	if err != nil || wn.Primary.Title == "" {
		t.Fatalf("what-now fallback failed: %+v err=%v", wn, err)
	}
}
