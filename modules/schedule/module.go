// Package schedule implements the standalone, directly reusable "日程与待办" Workbench module
// (`github.com/tp-life/dashbord/modules/schedule`).
//
// It depends strictly on the pure Workbench Host Kernel (`pkg/workbench`) with zero imports from
// any legacy monolith (`dashbord/internal/*`), managing its own `schedule_*` SQLite tables via
// `module.Migrator`, publishing real-time SSE and Activity Center reminders via `events.Bus`,
// exposing 7 `schedule.*.v1` capabilities on `broker.Broker`, and softly integrating with optional
// sibling modules (`projects`, `notes`, `ai`, `practice`, `codelab`, `collect`, `rss`) through Broker.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

// Domain event type constants published by the schedule module onto events.Bus.
const (
	EventTypeScheduleChanged    = "schedule.changed"
	EventTypeTodosChanged       = "todos.changed"
	EventTypeScheduleReminder   = "schedule.reminder"
	EventTypeHolidaysChanged    = "holidays.changed"
	EventTypePreferencesChanged = "preferences.changed"
	EventTypeNotesChanged       = "notes.changed"
)

const (
	tickEvery      = 30 * time.Second
	grace          = 15 * time.Minute
	maxCatchUp     = 24 * time.Hour
	maxMissed      = 3
	saveCheckEvery = 5 * time.Minute
	maxWindow      = 400 * 24 * time.Hour
)

// Compile-time Workbench Kernel interface assertions.
var (
	_ module.Module          = (*Module)(nil)
	_ module.Migrator        = (*Module)(nil)
	_ module.Lifecycle       = (*Module)(nil)
	_ module.Describer       = (*Module)(nil)
	_ module.HomeContributor = (*Module)(nil)
	_ module.Summarizer      = (*Module)(nil)
	_ module.WeeklyReporter  = (*Module)(nil)
	_ wbsyncer.Provider      = (*Module)(nil)
)

// PracticeSource is an optional in-process adapter for spaced-repetition due counts (Broker `practice.due_summary.v1` is also supported).
type PracticeSource interface {
	PlannerSummary(now time.Time) PracticeSummary
}

type PracticeSummary struct {
	CardsDue int                  `json:"cards_due"`
	Problems []PracticeProblemRef `json:"problems"`
}

type PracticeProblemRef struct {
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty"`
}

// NoteLockPayload carries encrypted note parameters when decrypting locked notes for AI memory.
type NoteLockPayload struct {
	Salt   []byte
	Iter   int
	Sealed []byte
	AADID  string
}

// Module is the standalone Schedule, GTD Todo, Goal & Daily Focus Planner module.
type Module struct {
	st             *scheduleStore
	wb             *wbstore.Store
	Events         *events.Bus
	Broker         *broker.Broker
	Loc            *time.Location
	External       ExternalSource
	AI             PlannerLLM
	Practice       PracticeSource
	NoteDecryptor   func(noteID string, lock *NoteLockPayload, password string) (string, error)
	ExcludedNotesFn func() (map[string]bool, error)
	FeatureEnabled  func(moduleID string) bool
	now            func() time.Time

	mu             sync.Mutex
	lastCheck      time.Time
	savedCheck     time.Time
	plannerMu      sync.Mutex
	plannerRunning bool
	plannerOpMu    sync.Mutex
	plannerCtx     context.Context
	plannerCancel  context.CancelFunc
	plannerWG      sync.WaitGroup
	stopMu         sync.Mutex
	stop           chan struct{}
	done           chan struct{}
}

// New constructs a standalone Schedule module wired to the Workbench Kernel Store, Event Bus, and Capability Broker.
func New(wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) *Module {
	st := newScheduleStore(wb)
	m := &Module{
		st:     st,
		wb:     wb,
		Events: bus,
		Broker: brk,
		Loc:    time.Local,
		now:    time.Now,
	}
	if brk != nil {
		m.RegisterCapabilities(brk)
	}
	return m
}

// SetClock overrides the wall-clock provider (used in deterministic unit tests).
func (m *Module) SetClock(now func() time.Time) { m.now = now }

func (m *Module) ID() string { return "schedule" }

// Store returns the underlying schedule Store.
func (m *Module) Store() *Store { return m.st }

// SyncAdapter implements pkg/workbench/syncer.Provider so the host sync engine can synchronize
// schedule_events, schedule_todo_lists, schedule_todos (with subtasks), schedule_goals, and schedule_daily_plans.
func (m *Module) SyncAdapter() wbsyncer.Adapter {
	return NewSyncAdapter(m.st)
}

// HomeBlocks implements module.HomeContributor so the Workbench Home Engine places both the
// "今日专注" lead widget and "日程" summary card without host hardcoding.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "today-focus", Title: "今日专注", Description: "聚焦今天最重要的 3~5 件事与即时行动推荐", FeatureID: "schedule", Priority: 40, DefaultSpan: 6},
		{ID: "schedule", Title: "日程", Description: "今日日程、待办计数与近期安排摘要", FeatureID: "schedule", Priority: 60, DefaultSpan: 6},
	}
}

// Manifest implements module.Describer with full Manifest v2 metadata, capabilities, slots, and soft upstream dependencies.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion:  2,
		ID:               m.ID(),
		Title:            "日程",
		Description:      "日历日程、重复规则与法定节假日调休、GTD 待办清单、远短期目标及今日聚焦规划",
		Version:          "1.0.0",
		Kind:             module.KindBuiltin,
		Icon:             "calendar",
		Group:            "productivity",
		Enabled:          true,
		State:            "ok",
		MobileReady:      true,
		ActivationEvents: []string{"onStartup"},
		Page: &module.PageSpec{
			Title: "日程",
			Icon:  "calendar",
			Sub:   "今日 · 日历 · 待办 · 目标",
			Group: "效率",
		},
		HomeBlocks:   m.HomeBlocks(),
		Capabilities: scheduleCapabilitySpecs(),
		Slots: []module.SlotSpec{
			{ID: "schedule.toolbar.actions", Title: "日程工具栏扩展动作", Kind: "action", Description: "在日程与待办顶部工具栏注入快捷动作"},
			{ID: "schedule.todo.item.actions", Title: "待办条目扩展菜单", Kind: "action", Description: "对单条 GTD 待办执行自定义操作"},
		},
		Consumes: []module.ConsumedCapability{
			{ID: "projects.list.v1", Optional: true},
			{ID: "projects.get.v1", Optional: true},
			{ID: "projects.list_tasks.v1", Optional: true},
			{ID: "projects.get_task.v1", Optional: true},
			{ID: "projects.create_task.v1", Optional: true},
			{ID: "projects.update_task.v1", Optional: true},
			{ID: "notes.search.v1", Optional: true},
			{ID: "notes.get_markdown.v1", Optional: true},
			{ID: "notes.create.v1", Optional: true},
			{ID: "ai.chat.v1", Optional: true},
			{ID: "practice.today.v1", Optional: true},
			{ID: "codelab.repos.v1", Optional: true},
			{ID: "collect.search.v1", Optional: true},
			{ID: "rss.list_articles.v1", Optional: true},
		},
	}
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/schedule/occurrences", m.handleOccurrences)
	r.Get("/schedule/upcoming", m.handleUpcoming)
	r.Get("/schedule/events", m.handleList)
	r.Post("/schedule/events", m.handleCreate)
	r.Get("/schedule/events/{id}", m.handleGet)
	r.Put("/schedule/events/{id}", m.handleUpdate)
	r.Delete("/schedule/events/{id}", m.handleDelete)
	r.Get("/schedule/settings", m.handleGetSettings)
	r.Put("/schedule/settings", m.handleSaveSettings)
	r.Get("/schedule/holidays", m.handleHolidays)
	r.Post("/schedule/holidays/refresh", m.handleRefreshHolidays)
	r.Post("/schedule/reminders/snooze", m.handleSnooze)
	m.mountTodos(r)
	m.mountPlanner(r)
}

// callBroker invokes an optional sibling module capability through the CapabilityBroker.
func (m *Module) callBroker(ctx context.Context, capID string, input any, out any) (bool, error) {
	if m.Broker == nil {
		return false, nil
	}
	_, _, avail, exists := m.Broker.LookupCapability(capID)
	if !exists || !avail {
		return false, nil
	}
	var raw json.RawMessage
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return false, err
		}
		raw = b
	} else {
		raw = json.RawMessage(`{}`)
	}
	res, err := m.Broker.Call(ctx, broker.BuiltinCaller(m.ID()), capID, raw)
	if err != nil {
		return true, err
	}
	if out != nil && res != nil {
		b, err := json.Marshal(res)
		if err != nil {
			return true, err
		}
		if err := json.Unmarshal(b, out); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (m *Module) hasBrokerCapability(capID string) bool {
	if m.Broker == nil {
		return false
	}
	_, _, avail, exists := m.Broker.LookupCapability(capID)
	return exists && avail
}

// Start runs the reminder and morning planner loops until Stop/Close. Idempotent and safe to restart.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	pctx, pcancel := context.WithCancel(context.Background())
	m.stop, m.done = stop, done
	m.plannerCtx, m.plannerCancel = pctx, pcancel
	m.stopMu.Unlock()

	m.mu.Lock()
	m.lastCheck = m.st.ScheduleLastCheck()
	m.mu.Unlock()
	checked := m.loadHolidays()
	m.plannerWG.Add(1)
	go func() {
		defer m.plannerWG.Done()
		m.holidayLoop(pctx, checked)
	}()
	go func() {
		defer close(done)
		t := time.NewTicker(tickEvery)
		defer t.Stop()
		m.CheckReminders()
		m.CheckDailyPlanner()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				m.CheckReminders()
				m.CheckDailyPlanner()
			}
		}
	}()
}

// Stop halts background loops cleanly; Start may be called again later.
func (m *Module) Stop() {
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	pcancel := m.plannerCancel
	m.stop, m.done = nil, nil
	m.plannerCancel, m.plannerCtx = nil, nil
	m.stopMu.Unlock()
	if pcancel != nil {
		pcancel()
	}
	if stop != nil {
		close(stop)
		<-done
	}
	m.plannerWG.Wait()
	if stop != nil {
		m.mu.Lock()
		m.saveLastCheck(m.lastCheck)
		m.mu.Unlock()
	}
}

func (m *Module) saveLastCheck(at time.Time) {
	if at.IsZero() {
		return
	}
	if err := m.st.SaveScheduleLastCheck(at); err == nil {
		m.savedCheck = at
	}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

type dueReminder struct {
	at time.Time
	ev events.Event
}

func reminderTime(e *ScheduleEvent, occ time.Time, allDayAt time.Duration) time.Time {
	return occ.Add(-reminderLead(e, allDayAt))
}

func createdAfterReminder(e *ScheduleEvent, occ, now time.Time, allDayAt time.Duration) bool {
	at := reminderTime(e, occ, allDayAt)
	return now.Sub(at) > grace && e.CreatedAt.After(at)
}

// CheckReminders publishes reminders for every occurrence whose reminder time has arrived since the previous check.
func (m *Module) CheckReminders() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().Round(0)
	since := m.lastCheck
	if since.IsZero() || since.After(now) {
		since = now.Add(-grace)
	} else if now.Sub(since) > maxCatchUp {
		since = now.Add(-maxCatchUp)
	}
	allDayAt := m.allDayAt()
	due := m.checkSnoozes(now)
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		log.Printf("[schedule] 读取日程失败: %v", err)
		return
	}
	for i := range list {
		e := &list[i]
		occ, ok := DueReminder(e, since, now, m.Loc, allDayAt)
		if !ok || createdAfterReminder(e, occ, now, allDayAt) {
			continue
		}
		if err := m.st.SetEventReminded(e.ID, occ); err != nil {
			log.Printf("[schedule] 记录提醒失败: %v", err)
			continue
		}
		due = append(due, dueReminder{
			at: reminderTime(e, occ, allDayAt),
			ev: events.Event{
				Type:     EventTypeScheduleReminder,
				Source:   m.ID(),
				Severity: events.SeverityInfo,
				Summary:  "日程提醒：" + e.Title,
				Detail:   m.describe(e, occ, now),
				Link:     &events.Link{Module: m.ID(), Tab: "agenda", Ref: e.ID},
				Persist:  true,
			},
		})
	}
	due = append(due, m.checkExternalReminders(since, now, allDayAt)...)
	due = append(due, m.checkTodoReminders(since, now, allDayAt)...)
	m.publishReminders(due, now)
	m.lastCheck = now
	if now.Sub(m.savedCheck) >= saveCheckEvery || m.savedCheck.After(now) {
		m.saveLastCheck(now)
	}
}

func (m *Module) publishReminders(due []dueReminder, now time.Time) {
	if m.Events == nil {
		return
	}
	var missed []dueReminder
	for _, d := range due {
		if now.Sub(d.at) > grace {
			missed = append(missed, d)
			continue
		}
		d.ev.Persist = true
		m.Events.Publish(d.ev)
	}
	sort.SliceStable(missed, func(i, j int) bool { return missed[i].at.Before(missed[j].at) })
	if len(missed) <= maxMissed {
		for _, d := range missed {
			d.ev.Detail = "错过的提醒 · " + d.ev.Detail
			d.ev.Persist = true
			m.Events.Publish(d.ev)
		}
		return
	}
	names := make([]string, 0, maxMissed)
	for _, d := range missed[:maxMissed] {
		s := d.ev.Summary
		for _, p := range []string{"日程提醒：", "待办提醒："} {
			s = strings.TrimPrefix(s, p)
		}
		names = append(names, s)
	}
	m.Events.Publish(events.Event{
		Type:     EventTypeScheduleReminder,
		Source:   m.ID(),
		Severity: events.SeverityInfo,
		Summary:  fmt.Sprintf("错过 %d 条提醒", len(missed)),
		Detail:   strings.Join(names, "、") + " 等",
		Link:     &events.Link{Module: m.ID(), Tab: "agenda"},
		Persist:  true,
	})
}

func (m *Module) describe(e *ScheduleEvent, occ, now time.Time) string {
	occ = occ.In(m.Loc)
	end := occ.Add(e.EndAt.Sub(e.StartAt))
	s := dayLabel(occ, now.In(m.Loc))
	if e.AllDay {
		s += " 全天"
	} else {
		s += " " + occ.Format("15:04")
		if end.After(occ) {
			s += "–" + end.Format("15:04")
		}
		if d := occ.Sub(now); d >= time.Minute {
			s += fmt.Sprintf(" · %s后开始", humanDur(d))
		}
	}
	if e.Location != "" {
		s += " · " + e.Location
	}
	return s
}

func dayLabel(t, now time.Time) string {
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	days := int(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC).Sub(time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)).Hours() / 24)
	switch days {
	case 0:
		return "今天"
	case 1:
		return "明天"
	case 2:
		return "后天"
	case -1:
		return "昨天"
	}
	if y1 == y2 {
		return fmt.Sprintf("%d月%d日", m1, d1)
	}
	return fmt.Sprintf("%d年%d月%d日", y1, m1, d1)
}

func humanDur(d time.Duration) string {
	d = d.Round(time.Minute)
	if d >= 24*time.Hour {
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
	if d >= time.Hour {
		h, mm := int(d.Hours()), int(d.Minutes())%60
		if mm == 0 {
			return fmt.Sprintf("%d 小时", h)
		}
		return fmt.Sprintf("%d 小时 %d 分钟", h, mm)
	}
	return fmt.Sprintf("%d 分钟", int(d.Minutes()))
}

// ---------------------------------------------------------------- Occurrences & Summary

// Occurrence is one expanded instance of a calendar event, personal todo, or external item.
type Occurrence struct {
	ScheduleEvent
	Start       time.Time    `json:"start"`
	End         time.Time    `json:"end"`
	Date        string       `json:"date,omitempty"`
	Source      string       `json:"source,omitempty"`
	Ref         string       `json:"ref,omitempty"`
	ProjectName string       `json:"project_name,omitempty"`
	Done        bool         `json:"done,omitempty"`
	Priority    int          `json:"priority,omitempty"`
	Link        *events.Link `json:"link,omitempty"`
}

func (m *Module) Occurrences(from, to time.Time) ([]Occurrence, error) {
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		return nil, err
	}
	projNames := m.projectNameMap()
	out := []Occurrence{}
	for i := range list {
		e := list[i]
		pname := projNames[e.ProjectID]
		if pname == "" && e.ProjectID != "" && m.External != nil {
			pname = m.External.ProjectName(e.ProjectID)
		}
		for _, s := range Overlapping(&e, from, to, m.Loc) {
			o := m.occurrence(&e, s)
			o.ProjectName = pname
			out = append(out, o)
		}
	}
	out = append(out, m.todoOccurrences(from, to)...)
	out = append(out, m.externalOccurrences(from, to)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AllDay != out[j].AllDay {
			return out[i].AllDay
		}
		return out[i].Start.Before(out[j].Start)
	})
	return out, nil
}

func (m *Module) occurrence(e *ScheduleEvent, s time.Time) Occurrence {
	o := Occurrence{ScheduleEvent: *e, Start: s, End: s.Add(e.EndAt.Sub(e.StartAt))}
	if e.Repeat != RepeatNone {
		o.Date = DateKey(s, m.Loc)
	}
	return o
}

func (m *Module) NextOccurrence(id string) (Occurrence, bool) {
	e, err := m.st.GetScheduleEvent(id)
	if err != nil {
		return Occurrence{}, false
	}
	from := m.startOfDay(m.now())
	if s := Overlapping(e, from, from.AddDate(2, 0, 0), m.Loc); len(s) > 0 {
		return m.occurrence(e, s[0]), true
	}
	return m.occurrence(e, e.StartAt), true
}

func (m *Module) startOfDay(t time.Time) time.Time {
	t = t.In(m.Loc)
	y, mo, d := t.Date()
	return time.Date(y, mo, d, 0, 0, 0, 0, m.Loc)
}

// Summary implements module.Summarizer for the Home grid card.
func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	now := m.now()
	today := m.startOfDay(now)
	week, err := m.Occurrences(today, today.AddDate(0, 0, 7))
	if err != nil {
		return module.Summary{}, err
	}
	var todayN int
	var next *Occurrence
	for i := range week {
		o := &week[i]
		if o.Done {
			continue
		}
		if o.Start.Before(today.AddDate(0, 0, 1)) {
			todayN++
		}
		if next == nil && !o.AllDay && o.Start.After(now) {
			next = o
		}
	}
	counts, _ := m.st.TodoSmartCounts(now, m.Loc)
	var alerts []module.Alert
	if counts.Overdue > 0 {
		detail := ""
		var earliest time.Time
		if overdueList, err := m.st.ListScheduleTodos(TodoFilter{View: "today", Now: now, Loc: m.Loc}); err == nil {
			for i := range overdueList {
				td := &overdueList[i]
				if IsTodoOverdue(td, now, m.Loc) && td.DueAt != nil {
					if earliest.IsZero() || td.DueAt.Before(earliest) {
						earliest = *td.DueAt
						detail = td.Title
					}
				}
			}
		}
		alerts = append(alerts, module.Alert{
			ID:       "schedule.todos.overdue",
			Severity: module.ToneWarn,
			Title:    fmt.Sprintf("%d 项待办已逾期", counts.Overdue),
			Detail:   detail,
			Link:     &module.Link{Module: m.ID(), Tab: "todos"},
		})
	}
	headline := "今天没有日程"
	if todayN > 0 {
		headline = fmt.Sprintf("今天 %d 个日程", todayN)
	}
	if counts.Overdue > 0 {
		headline += fmt.Sprintf(" · %d 项待办逾期", counts.Overdue)
	} else if counts.All > 0 {
		headline += fmt.Sprintf(" · %d 项待办", counts.All)
	}
	nextVal := "—"
	if next != nil {
		nextVal = dayLabel(next.Start.In(m.Loc), now.In(m.Loc)) + " " + next.Start.In(m.Loc).Format("15:04")
		headline += " · 下一个：" + next.Title
	}
	overdueTone := module.Tone("")
	if counts.Overdue > 0 {
		overdueTone = module.ToneWarn
	}
	return module.Summary{
		State:    module.StateFromAlerts(alerts),
		Headline: headline,
		Metrics: []module.Metric{
			{Key: "today", Label: "今天", Value: strconv.Itoa(todayN)},
			{Key: "todos", Label: "待办", Value: strconv.Itoa(counts.All)},
			{Key: "overdue", Label: "逾期", Value: strconv.Itoa(counts.Overdue), Tone: overdueTone},
			{Key: "next", Label: "下一个", Value: nextVal},
		},
		Alerts: alerts,
	}, nil
}

// WeeklyStats implements module.WeeklyReporter.
func (m *Module) WeeklyStats(_ context.Context, from, to time.Time) (module.WeeklySection, error) {
	span := to.Sub(from)
	prevFrom := from.Add(-span)
	var curDone, prevDone int
	_ = m.st.db().QueryRow(`SELECT COUNT(*) FROM schedule_todos WHERE done=1 AND done_at >= ? AND done_at < ?`, from.UTC(), to.UTC()).Scan(&curDone)
	_ = m.st.db().QueryRow(`SELECT COUNT(*) FROM schedule_todos WHERE done=1 AND done_at >= ? AND done_at < ?`, prevFrom.UTC(), from.UTC()).Scan(&prevDone)
	curEvs, _ := m.Occurrences(from, to)
	prevEvs, _ := m.Occurrences(prevFrom, from)
	return module.WeeklySection{
		Module: m.ID(),
		Title:  "日程与待办",
		Metrics: []module.WeeklyMetric{
			{Label: "完成待办", Current: curDone, Previous: prevDone, Unit: "项"},
			{Label: "日程活动", Current: len(curEvs), Previous: len(prevEvs), Unit: "场"},
		},
	}, nil
}

// ---------------------------------------------------------------- Events HTTP

func parseTime(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("时间格式无效: %q", v)
}

func (m *Module) handleOccurrences(w http.ResponseWriter, r *http.Request) {
	from, err := parseTime(r.URL.Query().Get("from"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	to, err := parseTime(r.URL.Query().Get("to"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !to.After(from) || to.Sub(from) > maxWindow {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("时间范围无效（最长 400 天）"))
		return
	}
	list, err := m.Occurrences(from, to)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"occurrences": list})
}

func (m *Module) handleUpcoming(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 60 {
		days = 7
	}
	today := m.startOfDay(m.now())
	list, err := m.Occurrences(today, today.AddDate(0, 0, days))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"occurrences": list})
}

func (m *Module) handleList(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"events": list})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("occurrence") == "next" {
		if o, ok := m.NextOccurrence(chi.URLParam(r, "id")); ok {
			httpx.WriteJSON(w, http.StatusOK, o)
			return
		}
	}
	e, err := m.st.GetScheduleEvent(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, eventErrStatus(err), err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, e)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

var errPastDay = errors.New("不能添加过去日期的日程，开始日期最早为今天")

func (m *Module) pastDay(t time.Time) bool {
	return t.In(m.Loc).Before(m.startOfDay(m.now()))
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) todosChanged(summary string) {
	m.changed(summary)
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypeTodosChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in ScheduleEvent
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !in.StartAt.IsZero() && m.pastDay(in.StartAt) {
		httpx.WriteErr(w, http.StatusBadRequest, errPastDay)
		return
	}
	e, err := m.st.CreateScheduleEvent(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新建日程：" + e.Title)
	httpx.WriteJSON(w, http.StatusOK, e)
}

const (
	scopeAll       = "all"
	scopeOne       = "one"
	scopeFollowing = "following"
)

func (m *Module) editTarget(r *http.Request) (e *ScheduleEvent, scope, date string, occ time.Time, err error) {
	if e, err = m.st.GetScheduleEvent(chi.URLParam(r, "id")); err != nil {
		return
	}
	q := r.URL.Query()
	scope, date = q.Get("scope"), q.Get("date")
	if scope == "" {
		scope = scopeAll
	}
	if scope != scopeAll && scope != scopeOne && scope != scopeFollowing {
		err = errors.New("不支持的修改范围")
		return
	}
	if e.Repeat == RepeatNone || (date == "" && scope == scopeAll) {
		scope = scopeAll
		return
	}
	day, perr := time.ParseInLocation(time.DateOnly, date, m.Loc)
	if perr != nil {
		err = errors.New("日期无效")
		return
	}
	starts := Starts(e, day, day.AddDate(0, 0, 1), m.Loc)
	if len(starts) == 0 {
		err = errors.New("这一天没有该日程，可能已被修改，请刷新后重试")
		return
	}
	occ = starts[0]
	if scope == scopeFollowing && len(Starts(e, e.StartAt, occ, m.Loc)) == 0 {
		replaced, lerr := m.st.ListSeriesEvents(e.ID)
		if lerr != nil {
			err = lerr
			return
		}
		if !slices.ContainsFunc(replaced, func(r ScheduleEvent) bool { return r.OccurrenceDate < date }) {
			scope = scopeAll
		}
	}
	return
}

func eventErrStatus(err error) int {
	if errors.Is(err, ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func (m *Module) rebase(in, old *ScheduleEvent, occ time.Time) {
	if occ.IsZero() || in.StartAt.IsZero() || in.Repeat == RepeatNone || in.Repeat == "" {
		return
	}
	dur := in.EndAt.Sub(in.StartAt)
	from, to := m.startOfDay(occ), m.startOfDay(in.StartAt)
	days := int(math.Round(to.Sub(from).Hours() / 24))
	base := m.startOfDay(old.StartAt)
	if in.Repeat == RepeatWeekly && len(in.RepeatDays) > 0 {
		days = 0
		for i := 0; i < 7 && !slices.Contains(in.RepeatDays, ISOWeekday(base.AddDate(0, 0, i))); i++ {
			days = i + 1
		}
	} else if days != 0 {
		moved := make([]string, 0, len(in.ExDates))
		for _, d := range in.ExDates {
			if t, err := time.Parse(time.DateOnly, d); err == nil {
				moved = append(moved, t.AddDate(0, 0, days).Format(time.DateOnly))
			}
		}
		in.ExDates = moved
	}
	clock := in.StartAt.In(m.Loc)
	y, mo, d := base.AddDate(0, 0, days).Date()
	in.StartAt = time.Date(y, mo, d, clock.Hour(), clock.Minute(), clock.Second(), 0, m.Loc)
	in.EndAt = in.StartAt.Add(dur)
}

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	old, scope, date, occ, err := m.editTarget(r)
	if err != nil {
		httpx.WriteErr(w, eventErrStatus(err), err)
		return
	}
	in := *old
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.ExDates = old.ExDates
	was := old.StartAt
	if !occ.IsZero() {
		was = occ
	}
	if !in.StartAt.IsZero() && m.pastDay(in.StartAt) && !m.startOfDay(was).Equal(m.startOfDay(in.StartAt)) {
		httpx.WriteErr(w, http.StatusBadRequest, errPastDay)
		return
	}
	var e *ScheduleEvent
	switch scope {
	case scopeOne:
		e, err = m.st.SkipOccurrence(old.ID, date, &in)
	case scopeFollowing:
		e, err = m.st.SplitSeries(old.ID, date, m.startOfDay(occ), &in)
	default:
		m.rebase(&in, old, occ)
		e, err = m.st.UpdateScheduleEvent(old.ID, in)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("修改日程：" + e.Title)
	httpx.WriteJSON(w, http.StatusOK, e)
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	old, scope, date, occ, err := m.editTarget(r)
	if err == nil {
		switch scope {
		case scopeOne:
			_, err = m.st.SkipOccurrence(old.ID, date, nil)
		case scopeFollowing:
			_, err = m.st.SplitSeries(old.ID, date, m.startOfDay(occ), nil)
		default:
			err = m.st.DeleteScheduleEvent(old.ID)
		}
	}
	if err != nil {
		httpx.WriteErr(w, eventErrStatus(err), err)
		return
	}
	m.changed("删除日程")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
