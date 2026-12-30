// 日程模块迁移和重复日程回归，使用独立数据库验证升级后的查询及编辑。
package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"
)

func newTestModule(t *testing.T, now time.Time) (*Module, http.Handler, *events.Bus) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "test.db"), cip)
	if err != nil {
		t.Fatalf("open wbstore: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })

	bus := events.New()
	t.Cleanup(func() { bus.Close() })
	brk := broker.New(nil, nil)

	m := New(wb, bus, brk)
	loc := time.FixedZone("CST", 8*3600)
	m.Loc = loc
	cur := now.In(loc)
	m.SetClock(func() time.Time { return cur })

	if err := wb.MigrateModule(m.ID(), m.Migrations()); err != nil {
		t.Fatalf("MigrateModule: %v", err)
	}

	r := chi.NewRouter()
	m.Mount(r)
	brk.Mount(r)
	return m, r, bus
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode json: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestScheduleMigrationAndEventSeriesSplit 接收 t（*testing.T），无返回值。迁移未完成或拆分后日期范围错误时失败。
func TestScheduleMigrationAndEventSeriesSplit(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	baseNow := time.Date(2026, 5, 4, 9, 0, 0, 0, loc)
	m, h, _ := newTestModule(t, baseNow)

	// 测试库已完成模块装配并且没有并发迁移，单次只读即可核对外部引用索引所在的第四版。
	ver, err := m.wb.ModuleSchemaVersion("schedule")
	if err != nil || ver != 4 {
		t.Fatalf("schema version = %d, err = %v", ver, err)
	}

	// 自五月四日开始每日重复，后续分别编辑单次与整个后续序列。
	start := time.Date(2026, 5, 4, 10, 0, 0, 0, loc)
	end := start.Add(time.Hour)
	rec := doJSON(t, h, http.MethodPost, "/schedule/events", map[string]any{
		"title":          "每日晨会",
		"start_at":       start.Format(time.RFC3339),
		"end_at":         end.Format(time.RFC3339),
		"repeat":         "daily",
		"remind_minutes": 10,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create event status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created ScheduleEvent
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// 修改单次时间不应改变之后的系列规则。
	occNewStart := time.Date(2026, 5, 6, 14, 0, 0, 0, loc)
	recOne := doJSON(t, h, http.MethodPut, "/schedule/events/"+created.ID+"?scope=one&date=2026-05-06", map[string]any{
		"title":    "周三特别评审",
		"start_at": occNewStart.Format(time.RFC3339),
		"end_at":   occNewStart.Add(time.Hour).Format(time.RFC3339),
	})
	if recOne.Code != http.StatusOK {
		t.Fatalf("scope=one status=%d body=%s", recOne.Code, recOne.Body.String())
	}

	// 八日起拆分，跨越分界查询时每个日期仍只出现一次。
	splitStart := time.Date(2026, 5, 8, 11, 0, 0, 0, loc)
	recSplit := doJSON(t, h, http.MethodPut, "/schedule/events/"+created.ID+"?scope=following&date=2026-05-08", map[string]any{
		"title":    "新时段晨会",
		"start_at": splitStart.Format(time.RFC3339),
		"end_at":   splitStart.Add(time.Hour).Format(time.RFC3339),
		"repeat":   "daily",
	})
	if recSplit.Code != http.StatusOK {
		t.Fatalf("scope=following status=%d body=%s", recSplit.Code, recSplit.Body.String())
	}

	occs, err := m.Occurrences(start, start.AddDate(0, 0, 6))
	if err != nil || len(occs) != 6 {
		t.Fatalf("expected 6 occurrences across May 4..9, got %d (err=%v)", len(occs), err)
	}
}

func TestWorkdaysRecurrenceAndRepeatingTodoCycle(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 2026-05-01 is Labor Day holiday (Off=true), 2026-05-09 Saturday is make-up workday (Off=false) in 2026.json
	if IsWorkday(time.Date(2026, 5, 1, 12, 0, 0, 0, loc)) {
		t.Fatalf("expected 2026-05-01 Labor Day to be off")
	}

	now := time.Date(2026, 5, 10, 9, 0, 0, 0, loc)
	m, h, _ := newTestModule(t, now)

	due := time.Date(2026, 5, 10, 0, 0, 0, 0, loc)
	rec := doJSON(t, h, http.MethodPost, "/schedule/todos", map[string]any{
		"title":    "每日复盘",
		"due_at":   due.UTC().Format(time.RFC3339),
		"all_day":  true,
		"repeat":   "daily",
		"priority": 3,
		"subtasks": []map[string]any{{"title": "整理收件箱", "done": true}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create todo status=%d body=%s", rec.Code, rec.Body.String())
	}
	var td TodoItem
	_ = json.Unmarshal(rec.Body.Bytes(), &td)

	// Complete repeating todo -> spawns next cycle with undone subtasks
	recToggle := doJSON(t, h, http.MethodPost, "/schedule/todos/"+td.ID+"/toggle", map[string]any{"done": true})
	if recToggle.Code != http.StatusOK {
		t.Fatalf("toggle status=%d body=%s", recToggle.Code, recToggle.Body.String())
	}
	var toggleResp struct {
		Completed TodoItem  `json:"completed"`
		Next      *TodoItem `json:"next"`
	}
	_ = json.Unmarshal(recToggle.Body.Bytes(), &toggleResp)
	if !toggleResp.Completed.Done || toggleResp.Next == nil {
		t.Fatalf("expected completed todo + spawned next cycle, got %+v", toggleResp)
	}
	if len(toggleResp.Next.Subtasks) != 1 || toggleResp.Next.Subtasks[0].Done {
		t.Fatalf("expected next cycle subtask reset to undone, got %+v", toggleResp.Next.Subtasks)
	}

	// Undo completion -> reclaims untouched next cycle cleanly
	recUndo := doJSON(t, h, http.MethodPost, "/schedule/todos/"+td.ID+"/toggle", map[string]any{"done": false})
	if recUndo.Code != http.StatusOK {
		t.Fatalf("undo toggle status=%d body=%s", recUndo.Code, recUndo.Body.String())
	}
	if gone, _ := m.st.GetScheduleTodo(toggleResp.Next.ID); gone != nil {
		t.Fatalf("expected untouched next cycle to be reclaimed on undo")
	}
}

// TestGoalsPlannerWhatNowRemindersAndBrokerCapabilities 接收 t（*testing.T），无返回值。
// 目标规划、提醒或能力的实际提供方与公开范围不符合声明时失败。
func TestGoalsPlannerWhatNowRemindersAndBrokerCapabilities(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 1, 9, 50, 0, 0, loc)
	m, h, bus := newTestModule(t, now)

	var reminders []events.Event
	bus.Tap(func(ev events.Event) {
		if ev.Type == EventTypeScheduleReminder {
			reminders = append(reminders, ev)
		}
	})

	// Create Goal + linked Todo
	recGoal := doJSON(t, h, http.MethodPost, "/schedule/goals", map[string]any{
		"title":    "独立拆分 Workbench 微内核",
		"horizon":  "quarterly",
		"priority": 3,
	})
	if recGoal.Code != http.StatusOK {
		t.Fatalf("create goal=%d %s", recGoal.Code, recGoal.Body.String())
	}
	var g Goal
	_ = json.Unmarshal(recGoal.Body.Bytes(), &g)

	// Generate daily plan & adopt all
	recGen := doJSON(t, h, http.MethodPost, "/schedule/planner/generate", map[string]any{"date": "2026-06-01"})
	if recGen.Code != http.StatusOK {
		t.Fatalf("generate plan=%d %s", recGen.Code, recGen.Body.String())
	}
	recAdopt := doJSON(t, h, http.MethodPost, "/schedule/planner/plans/2026-06-01/adopt", map[string]any{"adopt_all": true})
	if recAdopt.Code != http.StatusOK {
		t.Fatalf("adopt plan=%d %s", recAdopt.Code, recAdopt.Body.String())
	}

	// WhatNow coach
	recWN := doJSON(t, h, http.MethodPost, "/schedule/planner/what-now", map[string]any{"available_minutes": 30, "energy": "high"})
	if recWN.Code != http.StatusOK {
		t.Fatalf("what-now=%d %s", recWN.Code, recWN.Body.String())
	}

	// Schedule an event at 10:00 with 10m reminder -> fires at 09:50!
	evStart := time.Date(2026, 6, 1, 10, 0, 0, 0, loc)
	recEv := doJSON(t, h, http.MethodPost, "/schedule/events", map[string]any{
		"title":          "架构评审",
		"start_at":       evStart.Format(time.RFC3339),
		"end_at":         evStart.Add(30 * time.Minute).Format(time.RFC3339),
		"remind_minutes": 10,
	})
	var ev ScheduleEvent
	_ = json.Unmarshal(recEv.Body.Bytes(), &ev)

	m.CheckReminders()
	if len(reminders) != 1 || !reminders[0].Persist {
		t.Fatalf("expected 1 persisted reminder, got %+v", reminders)
	}

	// Snooze for 10m
	recSnz := doJSON(t, h, http.MethodPost, "/schedule/reminders/snooze", map[string]any{
		"link":  map[string]any{"module": "schedule", "tab": "agenda", "ref": ev.ID},
		"title": reminders[0].Summary,
		"for":   "10m",
	})
	if recSnz.Code != http.StatusOK {
		t.Fatalf("snooze=%d %s", recSnz.Code, recSnz.Body.String())
	}

	// 逐项核对注册表和声明，避免仅比较总数掩盖缺失或错绑。反向引用仅限内置调用者，不能随新能力公开。
	caps := m.Broker.ListCapabilities()
	registered := map[string]broker.CapabilityStatus{}
	for _, capability := range caps {
		registered[capability.ID] = capability
	}
	if len(caps) != len(scheduleCapabilitySpecs) || registered[referenceLookupV1].Visibility != "compiled_only" {
		t.Fatal("日程能力数量或关联权限异常", len(caps))
	}
	for _, spec := range scheduleCapabilitySpecs {
		actual, ok := registered[spec.ID]
		if !ok || actual.ProviderID != m.ID() || actual.Effect != spec.Effect || actual.Visibility != spec.Visibility {
			t.Fatal("日程能力注册不符合声明", spec.ID)
		}
	}
	res, err := m.Broker.Call(context.Background(), broker.BuiltinCaller("notes"), "schedule.upcoming.v1", json.RawMessage(`{"days":7}`))
	if err != nil || res == nil {
		t.Fatalf("broker schedule.upcoming.v1 failed: %v", err)
	}
}
