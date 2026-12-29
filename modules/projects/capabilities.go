// 项目公开能力只返回与调用目的相关的数据。本机仓库目录由专用的受限能力管理。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/modules/hostkit/safetext"
	"github.com/tp-life/workbench/broker"
)

// ProjectSummaryItem 是公开项目列表的最小状态视图。
type ProjectSummaryItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	GithubRepo string `json:"github_repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Dirty      bool   `json:"dirty"`
	Archived   bool   `json:"archived"`
}

// publicTask 接受任务值（Task），返回适用于外部调用者的副本，无异常。
// 提交记录带有作者和原始提交说明，任务工具不需要这些信息，不能序列化它们。
func publicTask(t Task) Task {
	t.Title = safetext.Clean(t.Title)
	t.Description = safetext.Clean(t.Description)
	t.Commits = nil
	t.ClosedByCommit = ""
	return t
}

// RegisterCapabilities 接受能力总线指针，注册查询与写入处理器，无返回值。未装配总线时跳过。
// 每个处理器接收上下文、经过权限检查的调用者与 JSON 入参，返回业务结果或解码、校验、存储错误。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	m.contributeCalendar(b)
	m.provideLocalRefs(b)
	_ = m.st.ProvideDeploymentReader(b)
	_ = b.Provide("projects", man.MustCapability("projects.references.v1"), m.projectReferences)
	_ = b.Provide("projects", man.MustCapability("projects.search.v1"), m.searchProjects)

	for _, sl := range projectsSlots {
		b.RegisterSlot("projects", sl)
	}

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.list.v1"),
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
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
				// 在匹配之前过滤，否则反复查询可推断被隐藏的片段。
				if !caller.Internal {
					p.Name = safetext.Clean(p.Name)
					p.GithubRepo = safetext.Clean(p.GithubRepo)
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
				if !caller.Internal {
					item.Branch = safetext.Clean(item.Branch)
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
			// 存储层返回本次查询独有的对象，处理只影响本次响应，不回写或触发同步。
			if !caller.Internal {
				p.Name = safetext.Clean(p.Name)
				p.Description = safetext.Clean(p.Description)
				p.GithubRepo = safetext.Clean(p.GithubRepo)
				branch = safetext.Clean(branch)
				for i, tag := range p.Tags {
					p.Tags[i] = safetext.Clean(tag)
				}
				for i := range ms {
					ms[i].Title = safetext.Clean(ms[i].Title)
					ms[i].Description = safetext.Clean(ms[i].Description)
				}
			}
			out := map[string]any{
				"id":          p.ID,
				"name":        p.Name,
				"description": p.Description,
				"kind":        p.Kind,
				"github_repo": p.GithubRepo,
				"branch":      branch,
				"dirty":       dirty,
				"ahead":       ahead,
				"behind":      behind,
				"archived":    p.Archived,
				"pinned":      p.Pinned,
				"tags":        p.Tags,

				"milestones":      ms,
				"milestone_count": len(ms),
				"open_tasks":      openCount,
				"done_tasks":      doneCount,
			}
			if caller.Internal {
				out["links"] = p.Links
				out["note_id"] = p.NoteID
			}
			return out, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.list_tasks.v1"),
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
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
					if !caller.Internal {
						p.Name = safetext.Clean(p.Name)
					}
					pNames[p.ID] = p.Name
					archived[p.ID] = p.Archived
				}
			}
			mNames := map[string]string{}
			if ms, err := m.st.ListMilestones(f.ProjectID); err == nil {
				for _, mi := range ms {
					if !caller.Internal {
						mi.Title = safetext.Clean(mi.Title)
					}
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
				if !caller.Internal {
					t = publicTask(t)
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
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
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
			if !caller.Internal {
				*t = publicTask(*t)
				projName = safetext.Clean(projName)
				msTitle = safetext.Clean(msTitle)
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
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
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
			if !caller.Internal {
				*t = publicTask(*t)
			}
			return t, nil
		},
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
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
			if !caller.Internal {
				*t = publicTask(*t)
			}
			return t, nil
		},
	)

	_ = b.Provide(
		"projects",
		man.MustCapability("projects.update_task.v1"),
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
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
			if !caller.Internal {
				*updated = publicTask(*updated)
			}
			return updated, nil
		},
	)
}
