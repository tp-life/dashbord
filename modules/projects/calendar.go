package projects

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/projects/contract"
	schedulecontract "dashbord/modules/schedule/contract"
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
	_ = schedulecontract.CalendarItemsV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarRange) (schedulecontract.CalendarItems, error) {
		items, err := cal.CalendarItems(req.From, req.To)
		if err != nil {
			return schedulecontract.CalendarItems{}, err
		}
		out := make([]schedulecontract.CalendarItem, 0, len(items))
		for _, it := range items {
			out = append(out, schedulecontract.CalendarItem{
				ID: it.ID, Title: it.Title, Description: it.Description,
				StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: it.RemindMinutes, RemindedAt: it.RemindedAt,
				ProjectID: it.ProjectID, ProjectName: it.ProjectName,
				Source: it.Source, Ref: it.Ref, Done: it.Done,
				Link: &schedulecontract.Link{Module: m.ID(), Tab: it.Tab, Ref: it.LinkRef},
			})
		}
		return schedulecontract.CalendarItems{Items: out}, nil
	})
	_ = schedulecontract.CalendarRemindedV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarReminded) (schedulecontract.CalendarRemindedRes, error) {
		if req.Owner != m.ID() {
			return schedulecontract.CalendarRemindedRes{}, nil
		}
		return schedulecontract.CalendarRemindedRes{}, cal.SetItemReminded(req.Source, req.Ref, req.Occurrence)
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
