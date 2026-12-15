// Package schedule is the "日程" module: calendar events with repeat rules and reminders that
// are delivered through the event bus into the notification center.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const (
	tickEvery = 30 * time.Second
	// grace separates on-time reminders from missed ones (panel restarts, sleep); it is also how far
	// back the very first check looks.
	grace = 15 * time.Minute
	// maxCatchUp is how far back reminders missed while the panel was not running are delivered.
	maxCatchUp = 24 * time.Hour
	// maxMissed is how many missed reminders are delivered one by one; more become one summary.
	maxMissed = 3
	// saveCheckEvery limits how often the last check time is written to disk.
	saveCheckEvery = 5 * time.Minute
	maxWindow      = 400 * 24 * time.Hour
)

// Module implements module.Module and module.Summarizer.
type Module struct {
	st     *store.Store
	Events *events.Bus
	Loc    *time.Location
	// External contributes read-only items (project tasks / milestones, 行情 dates); optional.
	External ExternalSource
	// AI powers daily planning, "What Now", goal breakdown, and incremental note memory; optional.
	AI PlannerLLM
	// NoteDecryptor attempts password decryption of locked notes for AI memory; optional.
	NoteDecryptor func(noteID string, lock *store.NoteLock, password string) (string, error)
	// FeatureEnabled checks whether an optional Dashbord module is enabled on this device; nil = all enabled.
	FeatureEnabled func(moduleID string) bool
	now            func() time.Time

	mu             sync.Mutex // serialises reminder checks
	lastCheck      time.Time
	savedCheck     time.Time // last check time on disk
	plannerMu      sync.Mutex
	plannerRunning bool
	plannerOpMu    sync.Mutex // serialises daily plan generation & note digest runs
	plannerCtx     context.Context
	plannerCancel  context.CancelFunc
	plannerWG      sync.WaitGroup
	stopMu         sync.Mutex
	stop           chan struct{}
	done           chan struct{}
}

// New creates the module; call Start to run the reminder loop.
func New(st *store.Store) *Module {
	return &Module{st: st, Loc: time.Local, now: time.Now}
}

// SetClock replaces the clock (tests in other packages).
func (m *Module) SetClock(now func() time.Time) { m.now = now }

func (m *Module) ID() string { return "schedule" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "日程", Kind: module.KindBuiltin, Enabled: true, State: "ok"}
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/schedule/occurrences", m.handleOccurrences)
	r.Get("/schedule/upcoming", m.handleUpcoming)
	r.Get("/schedule/events", m.handleList)
	r.Post("/schedule/events", m.handleCreate)
	r.Get("/schedule/events/{id}", m.handleGet)
	r.Put("/schedule/events/{id}", m.handleUpdate)
	r.Delete("/schedule/events/{id}", m.handleDelete)
	m.mountTodos(r)
	m.mountPlanner(r)
}

// Start runs the reminder loop until Stop/Close. Idempotent and safe to restart.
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
	m.lastCheck = m.st.ScheduleLastCheck() // zero on first run
	m.mu.Unlock()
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

// Stop halts the reminder loop; Start may be called again later.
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

// CheckReminders publishes a reminder for every occurrence whose reminder time has come since
// the previous check.
func (m *Module) CheckReminders() {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Round(0) drops the monotonic clock, which stands still while the machine sleeps.
	now := m.now().Round(0)
	since := m.lastCheck
	if since.IsZero() || since.After(now) {
		since = now.Add(-grace)
	} else if now.Sub(since) > maxCatchUp {
		since = now.Add(-maxCatchUp)
	}
	var due []dueReminder
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		log.Printf("[schedule] 读取日程失败: %v", err)
		return
	}
	for i := range list {
		e := &list[i]
		occ, ok := DueReminder(e, since, now, m.Loc)
		if !ok || createdAfterReminder(e, occ, now) {
			continue
		}
		if err := m.st.SetEventReminded(e.ID, occ); err != nil {
			log.Printf("[schedule] 记录提醒失败: %v", err)
			continue
		}
		due = append(due, dueReminder{at: reminderTime(e, occ), ev: events.Event{
			Type:     events.TypeScheduleReminder,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "日程提醒：" + e.Title,
			Detail:   m.describe(e, occ, now),
			Link:     &events.Link{Module: m.ID(), Tab: "agenda", Ref: e.ID},
		}})
	}
	due = append(due, m.checkExternalReminders(since, now)...)
	due = append(due, m.checkTodoReminders(since, now)...)
	m.publishReminders(due, now)
	m.lastCheck = now
	if now.Sub(m.savedCheck) >= saveCheckEvery || m.savedCheck.After(now) {
		m.saveLastCheck(now)
	}
}

// dueReminder is a reminder ready to be published and the time it was meant for.
type dueReminder struct {
	at time.Time
	ev events.Event
}

func reminderTime(e *store.ScheduleEvent, occ time.Time) time.Time {
	return occ.Add(-time.Duration(e.RemindMinutes) * time.Minute)
}

// createdAfterReminder skips catch-up reminders of items that did not exist yet when they were due.
func createdAfterReminder(e *store.ScheduleEvent, occ, now time.Time) bool {
	at := reminderTime(e, occ)
	return now.Sub(at) > grace && e.CreatedAt.After(at)
}

// publishReminders delivers on-time reminders as they are. Reminders missed while the panel was
// not running are marked as such, and merged into one when there are many.
func (m *Module) publishReminders(due []dueReminder, now time.Time) {
	var missed []dueReminder
	for _, d := range due {
		if now.Sub(d.at) > grace {
			missed = append(missed, d)
			continue
		}
		m.Events.Publish(d.ev)
	}
	sort.SliceStable(missed, func(i, j int) bool { return missed[i].at.Before(missed[j].at) })
	if len(missed) <= maxMissed {
		for _, d := range missed {
			d.ev.Detail = "错过的提醒 · " + d.ev.Detail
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
		Type:     events.TypeScheduleReminder,
		Source:   m.ID(),
		Severity: events.SeverityInfo,
		Summary:  fmt.Sprintf("错过 %d 条提醒", len(missed)),
		Detail:   strings.Join(names, "、") + " 等",
		Link:     &events.Link{Module: m.ID(), Tab: "agenda"},
	})
}

// describe renders "今天 15:00–16:00 · 10 分钟后开始 · 会议室".
func (m *Module) describe(e *store.ScheduleEvent, occ, now time.Time) string {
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

// ---------------------------------------------------------------- occurrences

// Occurrence is one expanded instance of an event.
type Occurrence struct {
	store.ScheduleEvent
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Source is set for items of other modules (task | milestone | market) or personal todos (todo).
	Source      string `json:"source,omitempty"`
	Ref         string `json:"ref,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Done        bool   `json:"done,omitempty"`
	Priority    int    `json:"priority,omitempty"`
	// Link is where a plugin item opens (plugin page tab / ref).
	Link *events.Link `json:"link,omitempty"`
}

// Occurrences expands every event overlapping [from, to), ordered by start.
func (m *Module) Occurrences(from, to time.Time) ([]Occurrence, error) {
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		return nil, err
	}
	out := []Occurrence{}
	for i := range list {
		e := list[i]
		dur := e.EndAt.Sub(e.StartAt)
		pname := ""
		if e.ProjectID != "" && m.External != nil {
			pname = m.External.ProjectName(e.ProjectID)
		}
		for _, s := range Overlapping(&e, from, to, m.Loc) {
			out = append(out, Occurrence{ScheduleEvent: e, Start: s, End: s.Add(dur), ProjectName: pname})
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

// NextOccurrence returns the current or next occurrence of an event (within two years),
// or its first one when it is entirely in the past.
func (m *Module) NextOccurrence(id string) (Occurrence, bool) {
	e, err := m.st.GetScheduleEvent(id)
	if err != nil {
		return Occurrence{}, false
	}
	dur := e.EndAt.Sub(e.StartAt)
	from := m.startOfDay(m.now())
	if s := Overlapping(e, from, from.AddDate(2, 0, 0), m.Loc); len(s) > 0 {
		return Occurrence{ScheduleEvent: *e, Start: s[0], End: s[0].Add(dur)}, true
	}
	return Occurrence{ScheduleEvent: *e, Start: e.StartAt, End: e.EndAt}, true
}

func (m *Module) startOfDay(t time.Time) time.Time {
	t = t.In(m.Loc)
	y, mo, d := t.Date()
	return time.Date(y, mo, d, 0, 0, 0, 0, m.Loc)
}

// Summary implements module.Summarizer.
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
		if overdueList, err := m.st.ListScheduleTodos(store.TodoFilter{View: "today", Now: now, Loc: m.Loc}); err == nil {
			for i := range overdueList {
				td := &overdueList[i]
				if store.IsTodoOverdue(td, now, m.Loc) && td.DueAt != nil {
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

// ---------------------------------------------------------------- HTTP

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

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListScheduleEvents()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"events": list})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	e, err := m.st.GetScheduleEvent(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, e)
}

func decodeEvent(w http.ResponseWriter, r *http.Request) (store.ScheduleEvent, error) {
	var e store.ScheduleEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&e); err != nil {
		return e, fmt.Errorf("请求格式错误: %w", err)
	}
	return e, nil
}

// errPastDay rejects events that start on a day before today (day precision: earlier today is fine).
var errPastDay = errors.New("不能添加过去日期的日程，开始日期最早为今天")

// pastDay reports whether t falls on a day before today.
func (m *Module) pastDay(t time.Time) bool {
	return t.In(m.Loc).Before(m.startOfDay(m.now()))
}

func (m *Module) changed(summary string) {
	m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: summary})
}

// todosChanged is changed plus todos.changed for listeners that only follow todos.
func (m *Module) todosChanged(summary string) {
	m.changed(summary)
	m.Events.Publish(events.Event{Type: events.TypeTodosChanged, Source: m.ID(), Summary: summary})
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	in, err := decodeEvent(w, r)
	if err != nil {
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

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	in, err := decodeEvent(w, r)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	// Past events stay editable, but cannot be moved to (another) past day.
	if !in.StartAt.IsZero() && m.pastDay(in.StartAt) {
		old, err := m.st.GetScheduleEvent(chi.URLParam(r, "id"))
		if err != nil {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		if !m.startOfDay(old.StartAt).Equal(m.startOfDay(in.StartAt)) {
			httpx.WriteErr(w, http.StatusBadRequest, errPastDay)
			return
		}
	}
	e, err := m.st.UpdateScheduleEvent(chi.URLParam(r, "id"), in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("修改日程：" + e.Title)
	httpx.WriteJSON(w, http.StatusOK, e)
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteScheduleEvent(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("删除日程")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
