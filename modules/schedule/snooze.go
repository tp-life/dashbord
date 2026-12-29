package schedule

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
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

type snoozeResolveState int

const (
	snoozeStateReady snoozeResolveState = iota
	snoozeStateInvalid
	snoozeStateTransientErr
)

func (m *Module) resolveSnoozeItem(mod, tab, ref, title string, occ time.Time) (events.Event, time.Time, snoozeResolveState) {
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
		from, to := now.Add(-maxLead), now.Add(maxLead)
		if !occ.IsZero() {
			from, to = occ.Add(-24*time.Hour), occ.Add(24*time.Hour)
		}
		batches, err := m.externalItemsByContributor(from, to)
		if err != nil {
			return ev, occ, snoozeStateTransientErr
		}
		var sawOwner bool
		var ownerFailed bool
		for _, b := range batches {
			if b.ContributorID == mod {
				sawOwner = true
				if b.Err != nil {
					ownerFailed = true
					continue
				}
			}
			if b.Err != nil {
				continue
			}
			for i := range b.Items {
				it := &b.Items[i]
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
					return ev, occ, snoozeStateInvalid
				}
				ev.Detail = m.describe(&it.ScheduleEvent, occ, now)
				return ev, occ, snoozeStateReady
			}
		}
		if ownerFailed || (len(batches) > 0 && !sawOwner) {
			// 来源暂时超时或未就绪时保留稍后队列记录，稍后重试（A4 修复）。
			return ev, occ, snoozeStateTransientErr
		}
		return ev, occ, snoozeStateInvalid
	}
	if tab == "todos" {
		t, err := m.st.GetScheduleTodo(ref)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ev, occ, snoozeStateInvalid
			}
			return ev, occ, snoozeStateTransientErr
		}
		if t.Done || t.DueAt == nil || (!occ.IsZero() && !t.DueAt.Equal(occ)) {
			return ev, occ, snoozeStateInvalid
		}
		ev.Summary, ev.Detail = "待办提醒："+t.Title, m.describeTodo(t, *t.DueAt, now)
		return ev, *t.DueAt, snoozeStateReady
	}
	e, err := m.st.GetScheduleEvent(ref)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ev, occ, snoozeStateInvalid
		}
		return ev, occ, snoozeStateTransientErr
	}
	if occ.IsZero() {
		if e.RemindedAt == nil {
			return ev, occ, snoozeStateInvalid
		}
		occ = *e.RemindedAt
	}
	if len(Starts(e, occ, occ.Add(time.Second), m.Loc)) == 0 {
		return ev, occ, snoozeStateInvalid
	}
	ev.Summary, ev.Detail = "日程提醒："+e.Title, m.describe(e, occ, now)
	return ev, occ, snoozeStateReady
}

func (m *Module) snoozeItem(mod, tab, ref, title string, occ time.Time) (events.Event, time.Time, bool) {
	ev, resolvedOcc, st := m.resolveSnoozeItem(mod, tab, ref, title, occ)
	return ev, resolvedOcc, st == snoozeStateReady
}

func (m *Module) handleSnooze(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Link     events.Link `json:"link"`
		Title    string      `json:"title"`
		For      string      `json:"for"`
		CustomAt *time.Time  `json:"custom_at,omitempty"`
		Scope    string      `json:"scope,omitempty"` // local | all_devices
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
	case "custom":
		if in.CustomAt == nil || !in.CustomAt.After(now) {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("自定义稍后提醒时间必须晚于当前时间"))
			return
		}
		at = in.CustomAt.UTC()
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
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"at": at, "scope": in.Scope})
}

// checkSnoozes 采用「先读取核验、再出队」策略（A4 修复）：
// 来源确认有效 -> 加入本次投递并删除队列记录；来源确认已失效 -> 删除队列记录；
// 来源暂时超时/不可用 -> 保留队列记录并顺延 1 分钟重试，绝不提前删库丢提醒。
func (m *Module) checkSnoozes(now time.Time) []dueReminder {
	list, err := m.st.ListDueSnoozes(now)
	if err != nil {
		log.Printf("[schedule] 读取稍后提醒失败: %v", err)
		return nil
	}
	var out []dueReminder
	for _, z := range list {
		ev, _, st := m.resolveSnoozeItem(z.Module, z.Tab, z.Ref, z.Title, z.OccAt)
		switch st {
		case snoozeStateReady:
			if err := m.st.DeleteSnooze(z.ID); err != nil {
				log.Printf("[schedule] 出队稍后提醒失败: %v", err)
				continue
			}
			out = append(out, dueReminder{at: z.FireAt, ev: ev})
		case snoozeStateInvalid:
			_ = m.st.DeleteSnooze(z.ID)
		case snoozeStateTransientErr:
			// 仅在重试窗口未超过 maxCatchUp 时保留重试，避免永久死循环。
			if now.Sub(z.FireAt) > maxCatchUp {
				_ = m.st.DeleteSnooze(z.ID)
			} else {
				_ = m.st.PostponeSnoozeRetry(z.ID, now.Add(time.Minute))
			}
		}
	}
	return out
}

// checkGlobalSnoozes 消费跨端同步的全设备稍后指令（Q57）：到点且原事项仍有效时投递并标记 dismissed=true，
// 若原事项已完成/删除则静默标记 dismissed=true 抑制冗余提醒。
func (m *Module) checkGlobalSnoozes(now time.Time) []dueReminder {
	list, err := m.st.ListAllGlobalSnoozesForSync()
	if err != nil || len(list) == 0 {
		return nil
	}
	var out []dueReminder
	for _, gs := range list {
		if gs.Dismissed || gs.FireAt.After(now) {
			continue
		}
		tab := "agenda"
		if gs.EntityType == "todo" {
			tab = "todos"
		}
		ev, _, st := m.resolveSnoozeItem(m.ID(), tab, gs.EntityID, "", time.Time{})
		switch st {
		case snoozeStateReady:
			gs.Dismissed = true
			if _, serr := m.st.SaveGlobalSnooze(gs); serr == nil {
				out = append(out, dueReminder{at: gs.FireAt, ev: ev})
			}
		case snoozeStateInvalid:
			gs.Dismissed = true
			_, _ = m.st.SaveGlobalSnooze(gs)
		}
	}
	return out
}
