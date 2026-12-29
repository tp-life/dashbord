package projects

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/projects/contract"
)

const (
	extScheduleCalendarItemsV1    = "schedule.calendar_items.v1"
	extScheduleCalendarRemindedV1 = "schedule.calendar_reminded.v1"
)

type scheduleCalendarRange struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type scheduleCalendarLink struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

type scheduleCalendarItem struct {
	ID            string                `json:"id"`
	Title         string                `json:"title"`
	Description   string                `json:"description,omitempty"`
	StartAt       time.Time             `json:"start_at"`
	EndAt         time.Time             `json:"end_at"`
	AllDay        bool                  `json:"all_day"`
	RemindMinutes int                   `json:"remind_minutes"`
	RemindedAt    *time.Time            `json:"reminded_at,omitempty"`
	ProjectID     string                `json:"project_id,omitempty"`
	ProjectName   string                `json:"project_name,omitempty"`
	Source        string                `json:"source"`
	Ref           string                `json:"ref,omitempty"`
	Done          bool                  `json:"done,omitempty"`
	Link          *scheduleCalendarLink `json:"link,omitempty"`
}

type scheduleCalendarItems struct {
	Items []scheduleCalendarItem `json:"items"`
}

type scheduleCalendarReminded struct {
	Owner      string    `json:"owner"`
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	Ref        string    `json:"ref,omitempty"`
	Occurrence time.Time `json:"occurrence"`
}

type scheduleCalendarRemindedRes struct{}

var (
	extScheduleCalendarItems    = broker.Ext[scheduleCalendarRange, scheduleCalendarItems](extScheduleCalendarItemsV1)
	extScheduleCalendarReminded = broker.Ext[scheduleCalendarReminded, scheduleCalendarRemindedRes](extScheduleCalendarRemindedV1)
)

const capNotesListV1 = "notes.list.v1"

type noteListReq struct{}

type noteListRes struct {
	Notes []struct {
		ID        string    `json:"id"`
		ParentID  string    `json:"parent_id,omitempty"`
		Title     string    `json:"title"`
		Icon      string    `json:"icon,omitempty"`
		Pinned    bool      `json:"pinned,omitempty"`
		SortOrder int       `json:"sort_order,omitempty"`
		Locked    bool      `json:"locked"`
		Excerpt   string    `json:"excerpt,omitempty"`
		UpdatedAt time.Time `json:"updated_at"`
	} `json:"notes"`
}

var capNotesList = broker.Cap[noteListReq, noteListRes](capNotesListV1)

// contributeCalendar puts dated tasks and milestones on the schedule calendar and records their
// reminders when schedule sends them.
func (m *Module) contributeCalendar(b *broker.Broker) {
	cal := m.CalendarSource()
	_ = extScheduleCalendarItems.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req scheduleCalendarRange) (scheduleCalendarItems, error) {
		items, err := cal.CalendarItems(req.From, req.To)
		if err != nil {
			return scheduleCalendarItems{}, err
		}
		out := make([]scheduleCalendarItem, 0, len(items))
		for _, it := range items {
			out = append(out, scheduleCalendarItem{
				ID: it.ID, Title: it.Title, Description: it.Description,
				StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: it.RemindMinutes, RemindedAt: it.RemindedAt,
				ProjectID: it.ProjectID, ProjectName: it.ProjectName,
				Source: it.Source, Ref: it.Ref, Done: it.Done,
				Link: &scheduleCalendarLink{Module: m.ID(), Tab: it.Tab, Ref: it.LinkRef},
			})
		}
		return scheduleCalendarItems{Items: out}, nil
	})
	_ = extScheduleCalendarReminded.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req scheduleCalendarReminded) (scheduleCalendarRemindedRes, error) {
		if req.Owner != m.ID() {
			return scheduleCalendarRemindedRes{}, nil
		}
		return scheduleCalendarRemindedRes{}, cal.SetItemReminded(req.Source, req.Ref, req.Occurrence)
	})
}

// provideLocalRefs publishes projects.local_refs.v1 (local checkouts for codelab imports).
func (m *Module) provideLocalRefs(b *broker.Broker) {
	_ = contract.LocalRefsV1.Provide(b, m.ID(), m.Manifest().MustCapability(contract.LocalRefsV1.ID), func(_ context.Context, _ broker.Caller, req contract.LocalRefsReq) (contract.LocalRefs, error) {
		out := contract.LocalRefs{Projects: []contract.LocalRef{}}
		if id := strings.TrimSpace(req.ID); id != "" {
			p, err := m.st.GetProject(id)
			if errors.Is(err, ErrNotFound) {
				return out, nil
			}
			if err != nil {
				return out, err
			}
			out.Projects = append(out.Projects, contract.LocalRef{ID: p.ID, Name: p.Name, LocalDir: p.LocalDir})
			return out, nil
		}
		list, err := m.st.ListProjects()
		if err != nil {
			return out, err
		}
		for _, p := range list {
			out.Projects = append(out.Projects, contract.LocalRef{ID: p.ID, Name: p.Name, LocalDir: p.LocalDir})
		}
		return out, nil
	})
}

// noteTree reads the active notes for a project's linked note tree through notes.list.v1; ok is
// false when notes is unavailable (switched off or not installed).
func (m *Module) noteTree(ctx context.Context) ([]NoteSummaryItem, bool, error) {
	res, err := capNotesList.Invoke(ctx, m.Broker, m.ID(), noteListReq{})
	if err != nil {
		if broker.IsUnavailable(err) || errors.Is(err, module.ErrModuleDisabled) {
			return nil, false, nil
		}
		return nil, true, err
	}
	out := make([]NoteSummaryItem, 0, len(res.Notes))
	for _, n := range res.Notes {
		out = append(out, NoteSummaryItem{
			ID: n.ID, ParentID: n.ParentID, Title: n.Title, Icon: n.Icon,
			Pinned: n.Pinned, SortOrder: n.SortOrder, Locked: n.Locked,
			Excerpt: n.Excerpt, UpdatedAt: n.UpdatedAt,
		})
	}
	return out, true, nil
}
