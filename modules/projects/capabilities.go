package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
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
	m.contributeCalendar(b)
	m.provideLocalRefs(b)

	b.RegisterSlot("projects", module.SlotSpec{
		ID:          "projects.detail.actions",
		Title:       "项目详情页扩展操作",
		Kind:        "action",
		Description: "在项目概览顶部工具栏注入跨模块动作（如关联笔记、触发巡检或外部连接器动作）",
	})

	_ = b.Provide(
		"projects",
		module.CapabilitySpec{
			ID:              "projects.list.v1",
			Title:           "查询受管项目目录摘要",
			Description:     "按关键词检索非归档项目的名称、类型、远端仓库标识与当前分支状态（不含凭据与本机绝对路径敏感细节）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取项目列表与分支状态摘要",
		},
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
		module.CapabilitySpec{
			ID:              "projects.get.v1",
			Title:           "读取单个项目概览与计划统计",
			Description:     "按项目 ID 返回脱敏后的仓库状态、关联笔记、常用链接以及里程碑与看板任务统计（不含凭据与私钥）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取项目概览与任务里程碑统计",
		},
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
		module.CapabilitySpec{
			ID:              "projects.list_tasks.v1",
			Title:           "查询项目看板任务列表",
			Description:     "按项目、状态（open / done / all）、里程碑、优先级、逾期标记或关键词查询任务列表",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取项目看板任务与里程碑关联",
		},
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
		module.CapabilitySpec{
			ID:              "projects.get_task.v1",
			Title:           "按 ID 读取单条项目看板任务",
			Description:     "按任务 ID 返回看板任务详情及其所属项目名称与里程碑标题",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取项目看板任务详情",
		},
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
		module.CapabilitySpec{
			ID:              "projects.create_task.v1",
			Title:           "新建项目看板任务",
			Description:     "向指定项目写入带自动编号（#N）的看板任务，同步刷新项目看板与日历视图",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "在指定项目下创建看板任务",
		},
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
		module.CapabilitySpec{
			ID:              "projects.update_task.v1",
			Title:           "更新项目看板任务或流转状态",
			Description:     "更新已有项目看板任务的标题、描述、状态、优先级、里程碑或截止时间（支持仅传 status 的快捷流转）",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "修改项目看板任务或变更任务状态",
		},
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
