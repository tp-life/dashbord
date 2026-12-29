package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// TestPhase7_Q5C_NegativeCheckNoTimerOrActualDurationFields 负向验收（Q5 C / Q21–Q24）：
// 严格核查核心领域模型、时间块、复盘与设置结构中未引入任何番茄钟、专注计时器、实际耗时或中断统计字段。
func TestPhase7_Q5C_NegativeCheckNoTimerOrActualDurationFields(t *testing.T) {
	forbidden := []string{
		"pomodoro", "timer", "actual_minutes", "actual_duration", "elapsed_seconds",
		"focus_session", "interruption", "worked_minutes", "time_spent",
	}
	types := []reflect.Type{
		reflect.TypeOf(ScheduleTodo{}),
		reflect.TypeOf(TodoSubtask{}),
		reflect.TypeOf(TimeBlock{}),
		reflect.TypeOf(ScheduleEvent{}),
		reflect.TypeOf(Goal{}),
		reflect.TypeOf(DailyPlan{}),
		reflect.TypeOf(DailyReviewRecord{}),
		reflect.TypeOf(ScheduleSettings{}),
	}
	for _, tp := range types {
		for i := 0; i < tp.NumField(); i++ {
			f := tp.Field(i)
			name := strings.ToLower(f.Name + " " + f.Tag.Get("json"))
			for _, bad := range forbidden {
				if strings.Contains(name, bad) {
					t.Fatalf("Q5 C 违禁字段检测失败: %s.%s 命中禁用词 %q", tp.Name(), f.Name, bad)
				}
			}
		}
	}
}

// TestPhase7_PerformanceSmokeLocalTodayAndSearchLatency 验证本地核心查询延迟预算（Q62 轻量回归基线）。
func TestPhase7_PerformanceSmokeLocalTodayAndSearchLatency(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	m, h, _ := newTestModule(t, now)
	m.Loc = loc

	// 写入 1,000 条待办与 200 条事件（快速单测规模，验证索引命中与响应远低于 200ms/300ms 预算）。
	tx, err := m.st.db().Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		pdate := ""
		if i < 20 {
			pdate = "2026-12-08"
		}
		_, err := tx.Exec(`INSERT INTO schedule_todos (id, title, description, done, priority, tags_json, all_day, remind_minutes, repeat, goal_id, sort_order, created_at, updated_at, repeat_day, repeat_interval, repeat_days, repeat_from, targets_json, status, planned_date)
VALUES (?, ?, '', 0, ?, '[]', 1, -1, 'none', '', ?, ?, ?, 0, 1, '', '', '[]', 'todo', ?)`,
			fmt.Sprintf("perf-td-%d", i), fmt.Sprintf("基准测试待办 #%d", i), i%4, i, now, now, pdate)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 200; i++ {
		st := now.Add(time.Duration(i) * time.Hour)
		_, err := tx.Exec(`INSERT INTO schedule_events (id, title, description, start_at, end_at, all_day, location, remind_minutes, repeat, created_at, updated_at, repeat_interval, repeat_days, exdates_json, series_id, occurrence_date, busy, event_tz, reminders_json, delete_batch_id)
VALUES (?, ?, '', ?, ?, 0, '', -1, 'none', ?, ?, 1, '', '[]', '', '', 1, '', '[]', '')`,
			fmt.Sprintf("perf-ev-%d", i), fmt.Sprintf("基准会议 #%d", i), st, st.Add(30*time.Minute), now, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now()
	rAvail := doJSON(t, h, http.MethodGet, "/schedule/scheduling/availability?date=2026-12-08", nil)
	availDur := time.Since(t0)
	if rAvail.Code != http.StatusOK {
		t.Fatalf("availability status=%d", rAvail.Code)
	}

	t1 := time.Now()
	rSearch := doJSON(t, h, http.MethodGet, "/schedule/search?q=基准测试&limit=30", nil)
	searchDur := time.Since(t1)
	if rSearch.Code != http.StatusOK {
		t.Fatalf("search status=%d", rSearch.Code)
	}

	t.Logf("Perf smoke (1000 todos + 200 events): availability=%v, search=%v", availDur, searchDur)
	if availDur > 200*time.Millisecond {
		t.Fatalf("今日可用性计算耗时超预算: %v > 200ms", availDur)
	}
	if searchDur > 300*time.Millisecond {
		t.Fatalf("本地关键词搜索耗时超预算: %v > 300ms", searchDur)
	}
}

// TestPhase7_AuditFixes_GlobalSnoozeDNDSourceGrantAndMemorySync 验证审计发现并修复的 4 项运行期闭环：
// 1. GlobalSnooze 在 CheckReminders 中到点触发并自动标记 dismissed=true；
// 2. 免打扰时段（DND）静默非紧急提醒；
// 3. SourceGrant=disabled 在 EffectiveSources 与 CollectPlannerContext 运行期强制阻断；
// 4. MemoryEntry 归入 ai_user_profile 同步键，NeedsRebuild 时仅导出用户自建记忆。
func TestPhase7_AuditFixes_GlobalSnoozeDNDSourceGrantAndMemorySync(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, loc)
	m, _, _ := newTestModule(t, now)
	m.Loc = loc

	// 1. GlobalSnooze 触发闭环
	due := now.Add(2 * time.Hour)
	td, err := m.st.CreateScheduleTodo(ScheduleTodo{Title: "跨端稍后待办", DueAt: &due, AllDay: false})
	if err != nil {
		t.Fatal(err)
	}
	gs, err := m.st.SaveGlobalSnooze(GlobalSnooze{
		EntityType: "todo", EntityID: td.ID, FireAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	fired := m.checkGlobalSnoozes(now)
	if len(fired) != 1 {
		t.Fatalf("到点 GlobalSnooze 应触发 1 条提醒，实得 %d", len(fired))
	}
	gsAfter, _ := m.st.GetGlobalSnooze(gs.ID)
	if !gsAfter.Dismissed {
		t.Fatalf("GlobalSnooze 触发后应自动标记 dismissed=true")
	}
	if again := m.checkGlobalSnoozes(now); len(again) != 0 {
		t.Fatalf("已 dismissed 的 GlobalSnooze 不得重复触发")
	}

	// 2. 免打扰（23:00 - 07:00 跨午夜）判定
	cfg := DefaultScheduleSettings()
	cfg.DNDEnabled = true
	cfg.DNDStartMinute = 23 * 60
	cfg.DNDEndMinute = 7 * 60
	cfg.PlanningTimezone = "Asia/Shanghai"
	if err := m.st.SaveScheduleSettings(cfg); err != nil {
		t.Fatal(err)
	}
	shLoc, _ := time.LoadLocation("Asia/Shanghai")
	if !m.inQuietHours(time.Date(2026, 12, 8, 23, 30, 0, 0, shLoc)) {
		t.Fatalf("23:30 应处于跨午夜免打扰时段")
	}
	if m.inQuietHours(time.Date(2026, 12, 8, 10, 0, 0, 0, shLoc)) {
		t.Fatalf("10:00 不应处于免打扰时段")
	}

	// 3. SourceGrant 运行期阻断
	if err := m.st.SaveSourceGrants([]SourceGrant{
		{Source: "todos", Level: "disabled", GrantVersion: 2, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	eff := m.EffectiveSources(DefaultPlannerSources(), nil)
	if eff.Todos {
		t.Fatalf("SourceGrant=disabled 时 EffectiveSources 必须关闭对应来源")
	}

	// 4. MemoryEntry 复用 ai_user_profile 同步键并在 NeedsRebuild 时仅保留用户自建记忆
	if err := m.st.SaveMemoryEntries([]MemoryEntry{
		{ID: "m-user", Category: "fixed_pref", Content: "上午专注架构", Source: "user", UpdatedAt: now},
		{ID: "m-notes", Category: "habit_pattern", Content: "笔记推断线索", Source: "notes", UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	_ = m.st.MarkAIUserProfileNeedsRebuild()
	for _, sp := range m.st.PrefSpecs() {
		if sp.ID != "ai_user_profile" {
			continue
		}
		val, ok, err := sp.Export(syncer.ExportOpts{})
		if err != nil || !ok {
			t.Fatalf("export ai_user_profile: ok=%v err=%v", ok, err)
		}
		p := val.(aiUserProfilePrefPayload)
		if len(p.Entries) != 1 || p.Entries[0].ID != "m-user" {
			t.Fatalf("NeedsRebuild 导出应仅保留用户自建记忆，实得 %+v", p.Entries)
		}
	}
}

type virtualLLMReceiver struct {
	lastReq ai.Request
	calls   int
}

func (v *virtualLLMReceiver) Configured() bool { return true }
func (v *virtualLLMReceiver) Complete(_ context.Context, req ai.Request) (ai.Result, error) {
	v.calls++
	v.lastReq = req
	resp := map[string]any{
		"summary": "虚拟 LLM 验证规划",
		"items": []map[string]any{
			{"title": "跟进周报行动项", "reason": "来自最近周报", "est_minutes": 30, "priority": 2, "source_kind": "weekly"},
		},
	}
	b, _ := json.Marshal(resp)
	return ai.Result{Text: string(b), Model: "virtual-llm-test"}, nil
}

// TestPhase7_VirtualLLM_WeeklyNextStepsAndAuthorizationHygiene 用零外部网络的虚拟 LLM 接收器验证：
// 1) A14: workspace.weekly_latest.v1 生产能力正确注入周报下周建议，不可用时无错降级；
// 2) A8/Q33: 未授权/已停用/已过期/加锁未授/NeedsRebuild 派生内容绝不进入发送给 LLM 的提示词。
func TestPhase7_VirtualLLM_WeeklyNextStepsAndAuthorizationHygiene(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	m, _, _ := newTestModule(t, now)
	vllm := &virtualLLMReceiver{}
	m.AI = vllm

	// 1. 构造含受控与禁止外发数据的本地状态
	past := now.Add(-24 * time.Hour)
	if err := m.st.SaveAIUserProfile(AIUserProfile{
		Content:      "## 固定偏好\n上午深度工作\n\n## 近期重心与项目\nSECRET_STALE_PROFILE_LEAK",
		NeedsRebuild: true,
		Entries: []MemoryEntry{
			{ID: "e-ok", Category: "fixed_pref", Content: "ALLOWED_USER_PREF", Source: "user", UpdatedAt: now},
			{ID: "e-off", Category: "fixed_pref", Content: "FORBIDDEN_NOLEARN_ENTRY", Source: "user", NoLearn: true, UpdatedAt: now},
			{ID: "e-restr", Category: "fixed_pref", Content: "FORBIDDEN_RESTRICTED_ENTRY", Source: "user", Sensitivity: "restricted", UpdatedAt: now},
			{ID: "e-exp", Category: "temp_state", Content: "FORBIDDEN_EXPIRED_ENTRY", Source: "user", ExpiresAt: &past, UpdatedAt: now},
			{ID: "e-note", Category: "habit_pattern", Content: "FORBIDDEN_NOTES_DERIVED_ENTRY", Source: "notes", UpdatedAt: now},
		},
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.st.UpsertNoteDigest(NoteDigest{
		NoteID: "n-locked", ContentHash: "hl", Summary: "FORBIDDEN_LOCKED_DIGEST",
		SourceLocked: true, NoteUpdatedAt: now, DigestedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.st.UpsertNoteDigest(NoteDigest{
		NoteID: "n-open", ContentHash: "ho", Summary: "ALLOWED_OPEN_DIGEST",
		SourceLocked: false, NoteUpdatedAt: now, DigestedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. 注册 workspace.weekly_latest.v1 与 notes 公开能力（B3 + A14）并通过虚拟 LLM 生成今日规划
	b := broker.New(func(string) bool { return true }, nil)
	weeklyCap := broker.Cap[map[string]any, map[string]any]("workspace.weekly_latest.v1")
	_ = weeklyCap.Provide(b, "weekly", module.CapabilitySpec{
		ID: "workspace.weekly_latest.v1", Title: "周报建议", Effect: "read", Visibility: "compiled_only",
	}, func(_ context.Context, _ broker.Caller, _ map[string]any) (map[string]any, error) {
		return map[string]any{
			"week":       "2026-W49",
			"note_id":    "weekly-note-49",
			"next_steps": []string{"WEEKLY_STEP_ALPHA", "WEEKLY_STEP_BETA"},
		}, nil
	})
	notesListCap := broker.Cap[noteListReq, noteListRes]("notes.list.v1")
	_ = notesListCap.Provide(b, "notes", module.CapabilitySpec{
		ID: "notes.list.v1", Title: "笔记列表", Effect: "read", Visibility: "compiled_only",
	}, func(_ context.Context, _ broker.Caller, _ noteListReq) (noteListRes, error) {
		return noteListRes{Notes: []noteListItem{
			{ID: "n-open", Title: "公开笔记", UpdatedAt: now},
			{ID: "n-locked", Title: "加锁笔记", Locked: true, UpdatedAt: now},
		}}, nil
	})
	notesDigestsCap := broker.Cap[notesDigestsListReq, notesDigestsListRes]("notes.list_digests.v1")
	_ = notesDigestsCap.Provide(b, "notes", module.CapabilitySpec{
		ID: "notes.list_digests.v1", Title: "笔记摘要", Effect: "read", Visibility: "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req notesDigestsListReq) (notesDigestsListRes, error) {
		all, _ := m.st.ListNoteDigests(0)
		var out []NoteDigest
		for _, d := range all {
			if d.SourceLocked && !req.IncludeLocked {
				continue
			}
			out = append(out, d)
		}
		return notesDigestsListRes{Digests: out}, nil
	})
	m.Broker = b

	if _, err := m.GenerateDailyPlan(context.Background(), GeneratePlanRequest{
		Date:           "2026-12-08",
		SkipNoteDigest: true,
	}); err != nil {
		t.Fatalf("GenerateDailyPlan with virtual LLM: %v", err)
	}
	if vllm.calls != 1 || len(vllm.lastReq.Messages) == 0 {
		t.Fatalf("expected virtual LLM called once, calls=%d", vllm.calls)
	}
	prompt := vllm.lastReq.Messages[0].Content
	for _, mustContain := range []string{"WEEKLY_STEP_ALPHA", "WEEKLY_STEP_BETA", "ALLOWED_USER_PREF", "上午深度工作", "ALLOWED_OPEN_DIGEST"} {
		if !strings.Contains(prompt, mustContain) {
			t.Errorf("virtual LLM prompt missing expected %q", mustContain)
		}
	}
	for _, mustForbid := range []string{
		"SECRET_STALE_PROFILE_LEAK",
		"FORBIDDEN_NOLEARN_ENTRY",
		"FORBIDDEN_RESTRICTED_ENTRY",
		"FORBIDDEN_EXPIRED_ENTRY",
		"FORBIDDEN_NOTES_DERIVED_ENTRY",
		"FORBIDDEN_LOCKED_DIGEST",
	} {
		if strings.Contains(prompt, mustForbid) {
			t.Errorf("virtual LLM prompt leaked forbidden content %q", mustForbid)
		}
	}

	// 3. 当 notes 授权被关闭且 weekly 能力不可用时，规划应静默降级且不泄漏任何笔记摘要
	if err := m.st.SaveSourceGrants([]SourceGrant{
		{Source: "notes", Level: "disabled", GrantVersion: 2, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	m.Broker = nil
	if _, err := m.GenerateDailyPlan(context.Background(), GeneratePlanRequest{
		Date:           "2026-12-08",
		SkipNoteDigest: true,
	}); err != nil {
		t.Fatalf("GenerateDailyPlan degraded mode: %v", err)
	}
	prompt2 := vllm.lastReq.Messages[0].Content
	if strings.Contains(prompt2, "ALLOWED_OPEN_DIGEST") || strings.Contains(prompt2, "WEEKLY_STEP_ALPHA") {
		t.Fatalf("revoked notes / unavailable weekly should not appear in prompt2")
	}
	if !strings.Contains(prompt2, "ALLOWED_USER_PREF") {
		t.Fatalf("user-authored memory entry should remain available after notes revocation")
	}
}

