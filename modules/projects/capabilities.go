package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
)

type ProjectSummaryItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	GithubRepo string `json:"github_repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Dirty      bool   `json:"dirty"`
	Archived   bool   `json:"archived"`
}

// RegisterCapabilities publishes projects' full-fidelity versioned capabilities
// (`projects.list.v1`, `projects.get.v1`, `projects.list_tasks.v1`, `projects.create_task.v1`)
// and extension slot (`projects.detail.actions`) onto CapabilityBroker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	m.contributeCalendar(b)
	m.provideLocalRefs(b)

	for _, sl := range projectsSlots {
		b.RegisterSlot("projects", sl)
	}

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.list.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				Query           string `json:"query"`
				IncludeArchived bool   `json:"include_archived"`
			}
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &in)
			}
			q := strings.ToLower(strings.TrimSpace(in.Query))
			list, err := m.st.ListProjects()
			if err != nil {
				return nil, err
			}
			out := make([]ProjectSummaryItem, 0, len(list))
			for _, p := range list {
				if p.Archived && !in.IncludeArchived {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(p.Name), q) && !strings.Contains(strings.ToLower(p.GithubRepo), q) {
					continue
				}
				item := ProjectSummaryItem{
					ID:         p.ID,
					Name:       p.Name,
					Kind:       string(p.Kind),
					GithubRepo: p.GithubRepo,
					Branch:     p.DefaultBranch,
					Archived:   p.Archived,
				}
				if p.Git != nil {
					if p.Git.Branch != "" {
						item.Branch = p.Git.Branch
					}
					item.Dirty = p.Git.Dirty()
				}
				out = append(out, item)
			}
			return map[string]any{"projects": out}, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.get.v1"),
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return nil, errors.New("缺少项目 id")
			}
			p, err := m.st.GetProject(id)
			if err != nil {
				return nil, err
			}
			ms, _ := m.st.ListMilestones(p.ID)
			tasks, _ := m.st.ListTasks(TaskFilter{ProjectID: p.ID})
			openCount, doneCount := 0, 0
			for _, t := range tasks {
				if t.Status == TaskDone {
					doneCount++
				} else {
					openCount++
				}
			}
			branch := p.DefaultBranch
			dirty, ahead, behind := false, 0, 0
			if p.Git != nil {
				if p.Git.Branch != "" {
					branch = p.Git.Branch
				}
				dirty = p.Git.Dirty()
				ahead = p.Git.Ahead
				behind = p.Git.Behind
			}
			out := map[string]any{
				"id":              p.ID,
				"name":            p.Name,
				"description":     p.Description,
				"kind":            p.Kind,
				"github_repo":     p.GithubRepo,
				"branch":          branch,
				"dirty":           dirty,
				"ahead":           ahead,
				"behind":          behind,
				"archived":        p.Archived,
				"pinned":          p.Pinned,
				"tags":            p.Tags,
				"links":           p.Links,
				"note_id":         p.NoteID,
				"milestones":      ms,
				"milestone_count": len(ms),
				"open_tasks":      openCount,
				"done_tasks":      doneCount,
			}
			if caller.Internal {
				out["local_dir"] = p.LocalDir
			}
			return out, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.list_tasks.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ProjectID       string `json:"project_id,omitempty"`
				Status          string `json:"status,omitempty"`
				MilestoneID     string `json:"milestone_id,omitempty"`
				Priority        *int   `json:"priority,omitempty"`
				Overdue         bool   `json:"overdue,omitempty"`
				Query           string `json:"q,omitempty"`
				IncludeArchived bool   `json:"include_archived,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
			}
			status := strings.TrimSpace(in.Status)
			if status == "" {
				status = "open"
			}
			f := TaskFilter{ProjectID: strings.TrimSpace(in.ProjectID)}
			switch status {
			case "open":
				f.Open = true
			case "done":
				f.DoneOnly = true
			case "all":
			default:
				return nil, errors.New("无效的 status 参数，支持 open | done | all")
			}
			tasks, err := m.st.ListTasks(f)
			if err != nil {
				return nil, err
			}
			pNames := map[string]string{}
			archived := map[string]bool{}
			if ps, err := m.st.ListProjects(); err == nil {
				for _, p := range ps {
					pNames[p.ID] = p.Name
					archived[p.ID] = p.Archived
				}
			}
			mNames := map[string]string{}
			if ms, err := m.st.ListMilestones(f.ProjectID); err == nil {
				for _, mi := range ms {
					mNames[mi.ID] = mi.Title
				}
			}
			includeArchived := in.IncludeArchived || f.ProjectID != ""
			msFilter := strings.TrimSpace(in.MilestoneID)
			kw := strings.ToLower(strings.TrimSpace(in.Query))
			now := time.Now()
			out := make([]AggregatedTask, 0, len(tasks))
			for _, t := range tasks {
				if !includeArchived && archived[t.ProjectID] {
					continue
				}
				if in.Priority != nil && t.Priority != *in.Priority {
					continue
				}
				if msFilter != "" && t.MilestoneID != msFilter {
					continue
				}
				if in.Overdue {
					if t.Status == TaskDone || t.DueAt == nil {
						continue
					}
					due := *t.DueAt
					if t.AllDay {
						due = due.Add(24 * time.Hour)
					}
					if !due.Before(now) {
						continue
					}
				}
				if kw != "" {
					if !strings.Contains(strings.ToLower(t.Title), kw) &&
						!strings.Contains(strings.ToLower(t.Description), kw) {
						continue
					}
				}
				out = append(out, AggregatedTask{
					Task:           t,
					ProjectName:    pNames[t.ProjectID],
					MilestoneTitle: mNames[t.MilestoneID],
				})
			}
			return map[string]any{"tasks": out}, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.get_task.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return nil, errors.New("缺少任务 id")
			}
			t, err := m.st.GetTask(id)
			if err != nil {
				return nil, err
			}
			var projName, msTitle string
			if p, err := m.st.GetProject(t.ProjectID); err == nil {
				projName = p.Name
			}
			if t.MilestoneID != "" {
				if ms, err := m.st.ListMilestones(t.ProjectID); err == nil {
					for _, mi := range ms {
						if mi.ID == t.MilestoneID {
							msTitle = mi.Title
							break
						}
					}
				}
			}
			return AggregatedTask{
				Task:           *t,
				ProjectName:    projName,
				MilestoneTitle: msTitle,
			}, nil
		},
	)

	_ = b.ProvideWithLocal(
		"projects",
		man.MustCapability("projects.create_task.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var in Task
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			in.ProjectID = strings.TrimSpace(in.ProjectID)
			if in.ProjectID == "" {
				return nil, errors.New("缺少 project_id")
			}
			t, err := m.st.CreateTask(in)
			if err != nil {
				return nil, err
			}
			m.planChanged(fmt.Sprintf("新建任务 #%d", t.Number))
			return t, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			in, ok := arg.(Task)
			if !ok {
				return nil, errors.New("invalid Task")
			}
			in.ProjectID = strings.TrimSpace(in.ProjectID)
			if in.ProjectID == "" {
				return nil, errors.New("缺少 project_id")
			}
			t, err := m.st.CreateTask(in)
			if err != nil {
				return nil, err
			}
			m.planChanged(fmt.Sprintf("新建任务 #%d", t.Number))
			return t, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.update_task.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var rawKeys map[string]json.RawMessage
			if err := json.Unmarshal(raw, &rawKeys); err != nil {
				return nil, err
			}
			var in struct {
				ID            string     `json:"id"`
				ProjectID     string     `json:"project_id,omitempty"`
				MilestoneID   *string    `json:"milestone_id,omitempty"`
				Title         *string    `json:"title,omitempty"`
				Description   *string    `json:"description,omitempty"`
				Status        *string    `json:"status,omitempty"`
				Priority      *int       `json:"priority,omitempty"`
				DueAt         *time.Time `json:"due_at,omitempty"`
				AllDay        *bool      `json:"all_day,omitempty"`
				RemindMinutes *int       `json:"remind_minutes,omitempty"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(in.ID)
			if id == "" {
				return nil, errors.New("缺少任务 id")
			}
			existing, err := m.st.GetTask(id)
			if err != nil {
				return nil, err
			}
			merged := *existing
			if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
				merged.Title = strings.TrimSpace(*in.Title)
			}
			if in.Description != nil {
				merged.Description = *in.Description
			}
			if in.Status != nil && strings.TrimSpace(*in.Status) != "" {
				merged.Status = strings.TrimSpace(*in.Status)
			}
			if in.MilestoneID != nil {
				merged.MilestoneID = *in.MilestoneID
			}
			if in.Priority != nil {
				merged.Priority = *in.Priority
			}
			if _, hasDue := rawKeys["due_at"]; hasDue {
				merged.DueAt = in.DueAt
			}
			if in.AllDay != nil {
				merged.AllDay = *in.AllDay
			}
			if in.RemindMinutes != nil {
				merged.RemindMinutes = *in.RemindMinutes
			}
			updated, err := m.st.UpdateTask(id, merged)
			if err != nil {
				return nil, err
			}
			m.planChanged(fmt.Sprintf("更新任务 #%d", updated.Number))
			return updated, nil
		},
	)
}
