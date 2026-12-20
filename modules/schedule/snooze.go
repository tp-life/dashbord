package schedule

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	cfg, err := m.st.GetScheduleSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := m.st.GetScheduleSettings()
	if err == nil {
		err = decodeBody(w, r, &cfg)
	}
	if err == nil {
		err = m.st.SaveScheduleSettings(cfg)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypePreferencesChanged, Source: m.ID(), Summary: "更新日程设置"})
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (m *Module) allDayAt() time.Duration {
	cfg, err := m.st.GetScheduleSettings()
	if err != nil {
		log.Printf("[schedule] 读取日程设置失败: %v", err)
	}
	return time.Duration(cfg.AllDayRemindMinute) * time.Minute
}

func (m *Module) snoozeItem(mod, tab, ref, title string, occ time.Time) (events.Event, time.Time, bool) {
	now := m.now()
	link := &events.Link{Module: mod, Tab: tab, Ref: ref}
	ev := events.Event{
		Type:     EventTypeScheduleReminder,
		Source:   m.ID(),
		Severity: events.SeverityInfo,
		Summary:  title,
		Link:     link,
		Persist:  true,
	}
	if mod != m.ID() {
		if m.External == nil {
			return ev, occ, false
		}
		from, to := now.Add(-maxLead), now.Add(maxLead)
		if !occ.IsZero() {
			from, to = occ.Add(-24*time.Hour), occ.Add(24*time.Hour)
		}
		items, err := m.External.CalendarItems(from, to)
		if err != nil {
			return ev, occ, false
		}
		for i := range items {
			it := &items[i]
			if it.Done || it.Link == nil || *it.Link != *link || !strings.HasSuffix(title, it.Title) {
				continue
			}
			if occ.IsZero() {
				if it.RemindedAt == nil {
					continue
				}
				occ = *it.RemindedAt
			}
			if !it.StartAt.Equal(occ) {
				return ev, occ, false
			}
			ev.Detail = m.describe(&it.ScheduleEvent, occ, now)
			return ev, occ, true
		}
		return ev, occ, false
	}
	if tab == "todos" {
		t, err := m.st.GetScheduleTodo(ref)
		if err != nil || t.Done || t.DueAt == nil || (!occ.IsZero() && !t.DueAt.Equal(occ)) {
			return ev, occ, false
		}
		ev.Summary, ev.Detail = "待办提醒："+t.Title, m.describeTodo(t, *t.DueAt, now)
		return ev, *t.DueAt, true
	}
	e, err := m.st.GetScheduleEvent(ref)
	if err != nil {
		return ev, occ, false
	}
	if occ.IsZero() {
		if e.RemindedAt == nil {
			return ev, occ, false
		}
		occ = *e.RemindedAt
	}
	if len(Starts(e, occ, occ.Add(time.Second), m.Loc)) == 0 {
		return ev, occ, false
	}
	ev.Summary, ev.Detail = "日程提醒："+e.Title, m.describe(e, occ, now)
	return ev, occ, true
}

func (m *Module) handleSnooze(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Link  events.Link `json:"link"`
		Title string      `json:"title"`
		For   string      `json:"for"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	now := m.now()
	var at time.Time
	switch in.For {
	case "10m":
		at = now.Add(10 * time.Minute)
	case "1h":
		at = now.Add(time.Hour)
	case "tomorrow":
		at = m.startOfDay(now).AddDate(0, 0, 1)
		at = time.Date(at.Year(), at.Month(), at.Day(), 9, 0, 0, 0, m.Loc)
	default:
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的稍后提醒时间"))
		return
	}
	_, occ, ok := m.snoozeItem(in.Link.Module, in.Link.Tab, in.Link.Ref, in.Title, time.Time{})
	if !ok {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("事项已完成、删除或改期，无需再提醒"))
		return
	}
	z := Snooze{
		Module: in.Link.Module,
		Tab:    in.Link.Tab,
		Ref:    in.Link.Ref,
		Title:  in.Title,
		OccAt:  occ,
		FireAt: at,
	}
	if err := m.st.SaveSnooze(z); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"at": at})
}

func (m *Module) checkSnoozes(now time.Time) []dueReminder {
	list, err := m.st.TakeDueSnoozes(now)
	if err != nil {
		log.Printf("[schedule] 读取稍后提醒失败: %v", err)
	}
	var out []dueReminder
	for _, z := range list {
		if ev, _, ok := m.snoozeItem(z.Module, z.Tab, z.Ref, z.Title, z.OccAt); ok {
			out = append(out, dueReminder{at: z.FireAt, ev: ev})
		}
	}
	return out
}
