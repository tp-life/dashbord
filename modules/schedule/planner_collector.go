package schedule

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"dashbord/modules/schedule/domain"
)

// PlannerContext is the structured, token-bounded snapshot collected from enabled data sources
// for daily planning and "What Now" recommendations.
type PlannerContext struct {
	PlanDate          string
	Now               time.Time
	IsWeekend         bool
	AvailableHours    float64
	BookedMinutes     int
	FreeMinutes       int
	MaxDailyFocus     int
	SourcesUsed       []string
	ActiveSources     PlannerSources
	Goals             []Goal
	TodayEvents       []Occurrence
	OpenTodos         []ScheduleTodo
	ProjectTasks      []plannerProjectTask
	ProjectMilestones []projectMilestoneSummary
	UserProfile       AIUserProfile
	RecentDigests     []noteDigestSummary
	WeeklyNextSteps   []string
	WeeklyNoteID      string
	PracticeCardsDue  int
	PracticeProblems  []practiceSummary
	CodelabItems      []codelabSummary
	CollectItems      []collectSummary
	RSSItems          []rssSummary
	GitHubSummary     string
	ReadingBooks      []string
	YesterdayUnfin    []DailyPlanItem

	ValidGoalIDs        map[string]Goal
	ValidTodoIDs        map[string]ScheduleTodo
	ValidProjectTaskIDs map[string]plannerProjectTask
	ValidPracticeSlugs  map[string]bool
	ValidCodelabRepoIDs map[string]bool
	ValidCollectIDs     map[string]bool
	ValidRSSIDs         map[string]bool
	ValidPractice       map[string]practiceSummary
	ValidCodelab        map[string]codelabSummary
	ValidCollect        map[string]collectSummary
	ValidRSS            map[string]rssSummary
	ValidNotes          map[string]string
}

type plannerProjectTask struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	ProjectName string     `json:"project_name"`
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	Priority    int        `json:"priority"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type projectMilestoneSummary struct {
	ID          string     `json:"id"`
	ProjectName string     `json:"project_name"`
	Title       string     `json:"title"`
	DueAt       *time.Time `json:"due_at,omitempty"`
}

type noteDigestSummary struct {
	NoteID    string
	Title     string
	Summary   string
	Themes    []string
	GoalHints []string
	UpdatedAt time.Time
}

type practiceSummary struct {
	Slug       string
	Title      string
	Difficulty string
}

type codelabSummary struct {
	RepoID   string `json:"repo_id"`
	RepoName string `json:"repo_name"`
	Route    string `json:"route"`
	NextStep string `json:"next_step"`
	EstMin   int    `json:"est_min"`
}

type collectSummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Site  string `json:"source_label"`
}

type rssSummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Later bool   `json:"later"`
}

// isFeatureEnabled 接收功能标识，返回当前宿主是否可提供该来源，缺失时对可选来源降级，无异常。
func (m *Module) isFeatureEnabled(id string) bool {
	if m.FeatureEnabled != nil {
		return m.FeatureEnabled(id)
	}
	// In standalone / modular hosts without explicit FeatureEnabled callback, detect optional sibling
	// modules dynamically via CapabilityBroker availability!
	switch id {
	case "projects":
		return m.hasBrokerCapability("projects.list.v1")
	case "notes":
		return m.hasBrokerCapability("notes.search.v1") || m.hasBrokerCapability("notes.list.v1")
	case "practice":
		return capPracticeDueSummary.Available(m.Broker)
	case "codelab":
		return m.hasBrokerCapability("codelab.repos.v1") || m.hasBrokerCapability("codelab.routes.v1")
	case "collect":
		return m.hasBrokerCapability("collect.search.v1") || m.hasBrokerCapability("collect.list.v1")
	case "rss":
		return m.hasBrokerCapability("rss.list_articles.v1") || m.hasBrokerCapability("rss.list.v1")
	case "github":
		return m.hasBrokerCapability("github.inbox_summary.v1")
	case "books":
		return m.hasBrokerCapability("books.list.v1")
	case "weekly_review":
		return m.hasBrokerCapability(capWeeklyLatest) || m.hasBrokerCapability(capWorkspaceWeeklyLatest)
	default:
		return true
	}
}

func (m *Module) EffectiveSources(base PlannerSources, override *PlannerSources) PlannerSources {
	s := base
	if override != nil {
		s = *override
	}
	// Q33 / A8 运行期强制核验数据源分级授权：已禁用或到期授权不得参与采集。
	if m.st != nil {
		if grants, err := m.st.GetSourceGrants(); err == nil {
			now := m.now().UTC()
			for _, g := range grants {
				if g.Level == "disabled" || (g.ExpiresAt != nil && g.ExpiresAt.Before(now)) {
					switch g.Source {
					case "goals":
						s.Goals = false
					case "schedule_events":
						s.ScheduleEvents = false
					case "todos":
						s.Todos = false
					case "projects":
						s.Projects = false
					case "notes":
						s.Notes = false
					case "practice":
						s.Practice = false
					case "codelab":
						s.Codelab = false
					case "collect":
						s.Collect = false
					case "rss":
						s.RSS = false
					case "github":
						s.GitHub = false
					case "books":
						s.Books = false
					}
				}
			}
		}
	}
	if !m.isFeatureEnabled("projects") {
		s.Projects = false
	}
	if !m.isFeatureEnabled("notes") {
		s.Notes = false
	}
	if !m.isFeatureEnabled("practice") {
		s.Practice = false
	}
	if !m.isFeatureEnabled("codelab") {
		s.Codelab = false
	}
	if !m.isFeatureEnabled("collect") {
		s.Collect = false
	}
	if !m.isFeatureEnabled("rss") {
		s.RSS = false
	}
	if !m.isFeatureEnabled("weekly_review") {
		s.WeeklyReview = false
	}
	return s
}

// CollectPlannerContext 接收当前时刻、计划日期、设置及可选来源覆盖，返回当日规划上下文。
// 各可选来源独立降级，授权失败不允许切换到旧协议重试。
func (m *Module) CollectPlannerContext(now time.Time, planDate string, cfg PlannerSettings, override *PlannerSources) *PlannerContext {
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	nowLoc := now.In(loc)
	dayStart, err := time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		y, mo, d := nowLoc.Date()
		dayStart = time.Date(y, mo, d, 0, 0, 0, 0, loc)
		planDate = dayStart.Format("2006-01-02")
	}
	dayEnd := dayStart.AddDate(0, 0, 1)
	wd := dayStart.Weekday()
	isWeekend := wd == time.Saturday || wd == time.Sunday
	availHours := cfg.WorkdayHours
	if isWeekend {
		availHours = cfg.WeekendHours
	}

	eff := m.EffectiveSources(cfg.Sources, override)
	pctx := &PlannerContext{
		PlanDate:            planDate,
		Now:                 nowLoc,
		IsWeekend:           isWeekend,
		AvailableHours:      availHours,
		MaxDailyFocus:       cfg.MaxDailyFocus,
		SourcesUsed:         eff.EnabledList(),
		ActiveSources:       eff,
		ValidGoalIDs:        map[string]Goal{},
		ValidTodoIDs:        map[string]ScheduleTodo{},
		ValidProjectTaskIDs: map[string]plannerProjectTask{},
		ValidPracticeSlugs:  map[string]bool{},
		ValidCodelabRepoIDs: map[string]bool{},
		ValidCollectIDs:     map[string]bool{},
		ValidRSSIDs:         map[string]bool{},
		ValidPractice:       map[string]practiceSummary{},
		ValidCodelab:        map[string]codelabSummary{},
		ValidCollect:        map[string]collectSummary{},
		ValidRSS:            map[string]rssSummary{},
		ValidNotes:          map[string]string{},
	}

	callCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 1. Goals
	if eff.Goals {
		if goals, err := m.st.ListGoals(); err == nil {
			for _, g := range goals {
				if g.Status == GoalStatusActive {
					pctx.Goals = append(pctx.Goals, g)
					pctx.ValidGoalIDs[g.ID] = g
				}
			}
			if len(pctx.Goals) > 25 {
				pctx.Goals = pctx.Goals[:25]
			}
		}
	}

	// 2. Schedule events & availability（A10 修复：合并重叠忙碌区间，采用法定调休判断工作日，
	// 允许可用额度为 0，且即使关闭向 AI 发送日程内容，本地依然避让忙碌时段）。
	dayStart2, dayEnd2, wins, fixedBusy, existingBlks, policy, berr := m.buildDayScheduleInputs(planDate)
	if berr == nil {
		evalNow := dayStart2
		if planDate == nowLoc.Format("2006-01-02") {
			evalNow = nowLoc
		}
		avail := domain.ComputeAvailability(dayStart2, dayEnd2, evalNow, wins, fixedBusy, existingBlks, policy)
		pctx.BookedMinutes = avail.BusyUnionMinutes
		pctx.FreeMinutes = avail.AutoQuotaMinutes
		pctx.IsWeekend = !IsWorkday(dayStart2)
	}
	if eff.ScheduleEvents {
		if evs, err := m.st.ListScheduleEvents(); err == nil {
			for i := range evs {
				dur := evs[i].EndAt.Sub(evs[i].StartAt)
				for _, st := range Overlapping(&evs[i], dayStart, dayEnd, loc) {
					o := Occurrence{
						ScheduleEvent: evs[i],
						Start:         st,
						End:           st.Add(dur),
					}
					pctx.TodayEvents = append(pctx.TodayEvents, o)
				}
			}
			sort.Slice(pctx.TodayEvents, func(i, j int) bool {
				return pctx.TodayEvents[i].Start.Before(pctx.TodayEvents[j].Start)
			})
		}
	}

	// 3. Personal GTD Todos
	if eff.Todos {
		if todos, err := m.st.ListScheduleTodos(TodoFilter{View: "all", Now: nowLoc, Loc: loc}); err == nil {
			sort.SliceStable(todos, func(i, j int) bool {
				oi := IsTodoOverdue(&todos[i], nowLoc, loc)
				oj := IsTodoOverdue(&todos[j], nowLoc, loc)
				if oi != oj {
					return oi
				}
				di := todos[i].DueAt != nil && todos[i].DueAt.In(loc).Before(dayEnd)
				dj := todos[j].DueAt != nil && todos[j].DueAt.In(loc).Before(dayEnd)
				if di != dj {
					return di
				}
				if todos[i].Priority != todos[j].Priority {
					return todos[i].Priority > todos[j].Priority
				}
				if (todos[i].GoalID != "") != (todos[j].GoalID != "") {
					return todos[i].GoalID != ""
				}
				return todos[i].UpdatedAt.After(todos[j].UpdatedAt)
			})
			if len(todos) > 30 {
				todos = todos[:30]
			}
			pctx.OpenTodos = todos
			for _, t := range todos {
				pctx.ValidTodoIDs[t.ID] = t
			}
		}
	}

	// 4. Optional Projects via Broker (`projects.list.v1` + `projects.list_tasks.v1`)
	if eff.Projects {
		var projResp struct {
			Projects []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"projects"`
		}
		if ok, err := m.callBroker(callCtx, "projects.list.v1", nil, &projResp); ok && err == nil {
			var tasks []plannerProjectTask
			for _, p := range projResp.Projects {
				var tkResp struct {
					Tasks []plannerProjectTask `json:"tasks"`
				}
				if ok2, err2 := m.callBroker(callCtx, "projects.list_tasks.v1", map[string]any{"project_id": p.ID}, &tkResp); ok2 && err2 == nil {
					for _, tk := range tkResp.Tasks {
						if tk.Status == "done" {
							continue
						}
						tk.ProjectID = p.ID
						tk.ProjectName = p.Name
						tasks = append(tasks, tk)
					}
				}
			}
			sort.SliceStable(tasks, func(i, j int) bool {
				if (tasks[i].Status == "doing") != (tasks[j].Status == "doing") {
					return tasks[i].Status == "doing"
				}
				if tasks[i].Priority != tasks[j].Priority {
					return tasks[i].Priority > tasks[j].Priority
				}
				return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
			})
			if len(tasks) > 20 {
				tasks = tasks[:20]
			}
			pctx.ProjectTasks = tasks
			for _, pt := range tasks {
				pctx.ValidProjectTaskIDs[pt.ID] = pt
			}
		}
	}

	// 5. Notes memory & structured user memory entries
	// A8 隐私保护：待重建画像（NeedsRebuild=true）禁止下发旧混合内容，只保留用户手写固定偏好；
	// 已排除（ai_exclude）、未授权加锁的笔记摘要、以及停用/过期/已撤权来源的结构化记忆绝不进入规划上下文。
	if prof, err := m.st.GetAIUserProfile(); err == nil {
		var activeEntries []MemoryEntry
		for _, e := range prof.Entries {
			if e.NoLearn || e.Sensitivity == "restricted" {
				continue
			}
			if e.ExpiresAt != nil && now.After(*e.ExpiresAt) {
				continue
			}
			if e.Source == "notes" && (!eff.Notes || prof.NeedsRebuild) {
				continue
			}
			if prof.NeedsRebuild && e.Source != "" && e.Source != "user" {
				continue
			}
			activeEntries = append(activeEntries, e)
		}
		if eff.Notes {
			if prof.NeedsRebuild {
				prof.Content = extractFixedPrefsSection(prof.Content)
			}
		} else {
			prof.Content = ""
		}
		prof.Entries = activeEntries
		pctx.UserProfile = prof
	}
	if eff.Notes {
		excludedNotes := m.listExcludedNoteIDs(callCtx)
		titleByID := map[string]string{}
		var notesResp struct {
			Notes []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"notes"`
		}
		if ok, err := m.callBroker(callCtx, "notes.search.v1", map[string]any{}, &notesResp); ok && err == nil {
			for _, n := range notesResp.Notes {
				titleByID[n.ID] = n.Title
			}
		} else if ok2, err2 := m.callBroker(callCtx, "notes.list.v1", map[string]any{"limit": 100}, &notesResp); ok2 && err2 == nil {
			for _, n := range notesResp.Notes {
				titleByID[n.ID] = n.Title
			}
		}
		notesAllowLocked := false
		if grants, gerr := m.st.GetSourceGrants(); gerr == nil {
			for _, g := range grants {
				if g.Source == "notes" {
					notesAllowLocked = g.AllowLocked
					break
				}
			}
		}
		if digests, err := m.listNoteDigests(callCtx, 24, notesAllowLocked && cfg.NoteUnlockPassword != ""); err == nil {
			cutoff := now.UTC().AddDate(0, 0, -21)
			for _, d := range digests {
				if d.Summary == "" || excludedNotes[d.NoteID] {
					continue
				}
				if d.SourceLocked && (!notesAllowLocked || cfg.NoteUnlockPassword == "") {
					continue
				}
				title := titleByID[d.NoteID]
				if title == "" {
					title = d.NoteID
				}
				if len(pctx.RecentDigests) >= 8 {
					break
				}
				if d.NoteUpdatedAt.Before(cutoff) && len(pctx.RecentDigests) >= 3 {
					continue
				}
				pctx.RecentDigests = append(pctx.RecentDigests, noteDigestSummary{
					NoteID:    d.NoteID,
					Title:     title,
					Summary:   d.Summary,
					Themes:    d.Themes,
					GoalHints: d.GoalHints,
					UpdatedAt: d.NoteUpdatedAt,
				})
				pctx.ValidNotes[d.NoteID] = title
			}
		}
	}

	// 6. Practice through practice.due_summary.v1
	if eff.Practice {
		at := nowLoc
		if dayStart.After(at) {
			at = dayStart
		}
		if sum, err := capPracticeDueSummary.Invoke(callCtx, m.Broker, m.ID(), practiceDueSummaryReq{At: at}); err == nil {
			pctx.PracticeCardsDue = sum.CardsDue
			for _, p := range sum.Problems {
				if p.Slug == "" {
					continue
				}
				ps := practiceSummary{Slug: p.Slug, Title: p.Title, Difficulty: p.Difficulty}
				pctx.PracticeProblems = append(pctx.PracticeProblems, ps)
				pctx.ValidPracticeSlugs[p.Slug] = true
				pctx.ValidPractice[p.Slug] = ps
			}
		}
	}

	// 7. Codelab / Collect / RSS via Broker capabilities when present
	if eff.Codelab {
		var reposResp struct {
			Repos []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
				RoutesCount int    `json:"routes_count"`
				StepsTotal  int    `json:"steps_total"`
				StepsDone   int    `json:"steps_done"`
			} `json:"repos"`
		}
		if ok, err := m.callBroker(callCtx, "codelab.repos.v1", map[string]any{}, &reposResp); ok && err == nil {
			for _, rp := range reposResp.Repos {
				if rp.ID == "" || (rp.StepsTotal > 0 && rp.StepsDone >= rp.StepsTotal) {
					continue
				}
				name := rp.DisplayName
				if name == "" {
					name = rp.ID
				}
				item := codelabSummary{
					RepoID:   rp.ID,
					RepoName: name,
					Route:    fmt.Sprintf("进度 %d/%d", rp.StepsDone, rp.StepsTotal),
					EstMin:   30,
				}
				pctx.CodelabItems = append(pctx.CodelabItems, item)
				pctx.ValidCodelabRepoIDs[rp.ID] = true
				pctx.ValidCodelab[rp.ID] = item
				if len(pctx.CodelabItems) >= 5 {
					break
				}
			}
		} else {
			var clResp struct {
				Items []codelabSummary `json:"items"`
			}
			if ok2, err2 := m.callBroker(callCtx, "codelab.routes.v1", map[string]any{"limit": 5}, &clResp); ok2 && err2 == nil {
				pctx.CodelabItems = clResp.Items
				for _, it := range clResp.Items {
					pctx.ValidCodelabRepoIDs[it.RepoID] = true
					pctx.ValidCodelab[it.RepoID] = it
				}
			}
		}
	}
	if eff.Collect {
		var colResp struct {
			Items []collectSummary `json:"items"`
		}
		if ok, err := m.callBroker(callCtx, "collect.search.v1", map[string]any{"limit": 6, "sort": "updated"}, &colResp); ok && err == nil {
			for _, it := range colResp.Items {
				if strings.TrimSpace(it.Title) == "" {
					continue
				}
				pctx.CollectItems = append(pctx.CollectItems, it)
				pctx.ValidCollectIDs[it.ID] = true
				pctx.ValidCollect[it.ID] = it
			}
		} else if ok2, err2 := m.callBroker(callCtx, "collect.list.v1", map[string]any{"limit": 6, "sort": "updated"}, &colResp); ok2 && err2 == nil {
			for _, it := range colResp.Items {
				if strings.TrimSpace(it.Title) == "" {
					continue
				}
				pctx.CollectItems = append(pctx.CollectItems, it)
				pctx.ValidCollectIDs[it.ID] = true
				pctx.ValidCollect[it.ID] = it
			}
		}
	}
	if eff.RSS {
		var rssResp struct {
			Articles []rssSummary `json:"articles"`
		}
		if ok, err := m.callBroker(callCtx, "rss.list_articles.v1", map[string]any{"view": "later", "limit": 6}, &rssResp); ok && err == nil {
			for _, a := range rssResp.Articles {
				a.Later = true
				pctx.RSSItems = append(pctx.RSSItems, a)
				pctx.ValidRSSIDs[a.ID] = true
				pctx.ValidRSS[a.ID] = a
			}
		} else if ok2, err2 := m.callBroker(callCtx, "rss.list.v1", map[string]any{"later": true, "limit": 6}, &rssResp); ok2 && err2 == nil {
			for _, a := range rssResp.Articles {
				pctx.RSSItems = append(pctx.RSSItems, a)
				pctx.ValidRSSIDs[a.ID] = true
				pctx.ValidRSS[a.ID] = a
			}
		}
	}
	if eff.GitHub {
		var ghResp struct {
			UnreadCount int `json:"unread_count"`
			ReviewPRs   []struct {
				Repo  string `json:"repo"`
				Title string `json:"title"`
			} `json:"review_prs"`
		}
		if ok, err := m.callBroker(callCtx, "github.inbox_summary.v1", map[string]any{}, &ghResp); ok && err == nil {
			if ghResp.UnreadCount > 0 || len(ghResp.ReviewPRs) > 0 {
				pctx.GitHubSummary = fmt.Sprintf("GitHub 未读通知 %d 条，待审 PR %d 个", ghResp.UnreadCount, len(ghResp.ReviewPRs))
				pctx.SourcesUsed = append(pctx.SourcesUsed, "github")
			}
		}
	}
	if eff.Books {
		var bResp struct {
			Books []struct {
				Title  string `json:"title"`
				Author string `json:"author"`
			} `json:"books"`
		}
		if ok, err := m.callBroker(callCtx, "books.list.v1", map[string]any{"status": "reading", "limit": 5}, &bResp); ok && err == nil {
			for _, bk := range bResp.Books {
				if strings.TrimSpace(bk.Title) != "" {
					pctx.ReadingBooks = append(pctx.ReadingBooks, bk.Title)
				}
			}
			if len(pctx.ReadingBooks) > 0 {
				pctx.SourcesUsed = append(pctx.SourcesUsed, "books")
			}
		}
	}

	// 仅旧宿主未注册新版能力时兼容原标识。若新版已停用或拒绝，禁止尝试旧能力绕过授权。
	if eff.WeeklyReview {
		var wResp struct {
			Week      string   `json:"week,omitempty"`
			NoteID    string   `json:"note_id,omitempty"`
			Overview  string   `json:"overview,omitempty"`
			NextSteps []string `json:"next_steps,omitempty"`
		}
		weeklyID := capWeeklyLatest
		if m.Broker != nil {
			if _, _, _, exists := m.Broker.LookupCapability(weeklyID); !exists {
				weeklyID = capWorkspaceWeeklyLatest
			}
		}
		if ok, err := m.callBroker(callCtx, weeklyID, map[string]any{}, &wResp); ok && err == nil {
			pctx.WeeklyNoteID = strings.TrimSpace(wResp.NoteID)
			for _, step := range wResp.NextSteps {
				step = strings.TrimSpace(step)
				if step != "" {
					pctx.WeeklyNextSteps = append(pctx.WeeklyNextSteps, step)
				}
			}
			if len(pctx.WeeklyNextSteps) > 0 {
				pctx.SourcesUsed = append(pctx.SourcesUsed, "weekly_review")
			}
		}
	}

	// Yesterday's unfinished adopted items
	yDate := dayStart.AddDate(0, 0, -1).Format("2006-01-02")
	if prev, err := m.st.GetDailyPlanByDate(yDate); err == nil {
		for _, it := range prev.Items {
			if !it.Adopted || it.Dismissed {
				continue
			}
			if it.TodoID != "" {
				if td, err := m.st.GetScheduleTodo(it.TodoID); err == nil && td.Done {
					continue
				}
			}
			pctx.YesterdayUnfin = append(pctx.YesterdayUnfin, it)
		}
	}

	return pctx
}

func (c *PlannerContext) RenderPromptContext() string {
	var b strings.Builder
	dayType := "工作日"
	if c.IsWeekend {
		dayType = "周末"
	}
	fmt.Fprintf(&b, "## 今日基本信息\n- 日期：%s（%s，当前时间 %s）\n- 计划专注预算：约 %.1f 小时（日历已占用 %d 分钟，建议安排总耗时不超过 %d 分钟）\n- 每日聚焦任务上限：%d 条\n- 本次启用数据源：%s\n\n",
		c.PlanDate, dayType, c.Now.Format("15:04"), c.AvailableHours, c.BookedMinutes, c.FreeMinutes, c.MaxDailyFocus, strings.Join(c.SourcesUsed, ", "))

	if len(c.UserProfile.Entries) > 0 {
		b.WriteString("## 用户结构化记忆条目\n")
		for _, e := range c.UserProfile.Entries {
			fmt.Fprintf(&b, "- [%s] %s\n", e.Category, truncateStr(e.Content, 200))
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Notes && (c.UserProfile.Content != "" || len(c.RecentDigests) > 0) {
		b.WriteString("## 个人日常画像与近期笔记摘要（仅作理解上下文，勿直接复制敏感隐私）\n")
		if c.UserProfile.Content != "" {
			b.WriteString(truncateStr(c.UserProfile.Content, 1800))
			b.WriteString("\n\n")
		}
		if len(c.RecentDigests) > 0 {
			b.WriteString("### 近期活跃笔记摘要（若建议回看某篇笔记可用 source_kind=\"note\", source_id=note_id）\n")
			for _, d := range c.RecentDigests {
				fmt.Fprintf(&b, "- [note_id=%s] 《%s》(%s)：%s", d.NoteID, d.Title, d.UpdatedAt.Format("01-02"), truncateStr(d.Summary, 160))
				if len(d.GoalHints) > 0 {
					fmt.Fprintf(&b, " [目标线索: %s]", strings.Join(d.GoalHints, " / "))
				}
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
	}

	if c.ActiveSources.Goals {
		b.WriteString("## 活跃远期与短期目标\n")
		if len(c.Goals) == 0 {
			b.WriteString("- （暂无活跃目标，可结合笔记/待办/项目在 goal_suggestions 中提议 1~2 个目标）\n")
		} else {
			for _, g := range c.Goals {
				kind := "远期目标"
				if g.ParentID != "" {
					kind = "短期阶段(父ID:" + g.ParentID + ")"
				}
				due := "无截止日"
				if g.TargetDate != nil {
					due = g.TargetDate.Format("2006-01-02")
				}
				fmt.Fprintf(&b, "- [goal_id=%s] (%s | %s | 优先级P%d | 进度%d%% | 待办%d/%d | 停滞%d天 | 截止%s) %s",
					g.ID, kind, g.Horizon, g.Priority, g.Progress, g.TodoDone, g.TodoTotal, g.StalledDays, due, g.Title)
				if g.Description != "" {
					fmt.Fprintf(&b, " — %s", truncateStr(g.Description, 100))
				}
				b.WriteString("\n")
			}
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.ScheduleEvents && len(c.TodayEvents) > 0 {
		b.WriteString("## 今日已有日历日程\n")
		for _, e := range c.TodayEvents {
			if e.AllDay {
				fmt.Fprintf(&b, "- [全天] %s\n", e.Title)
			} else {
				fmt.Fprintf(&b, "- [%s-%s] %s\n", e.Start.Format("15:04"), e.End.Format("15:04"), e.Title)
			}
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Todos && len(c.OpenTodos) > 0 {
		b.WriteString("## 个人待办候选（引用时 source_kind=\"todo\", source_id=todo_id）\n")
		for _, t := range c.OpenTodos {
			due := "无截止"
			if t.DueAt != nil {
				due = t.DueAt.Format("01-02")
				if IsTodoOverdue(&t, c.Now, c.Now.Location()) {
					due += "(已逾期)"
				}
			}
			goalPart := ""
			if t.GoalID != "" {
				goalPart = " | goal_id=" + t.GoalID
			}
			fmt.Fprintf(&b, "- [todo_id=%s] (P%d | %s%s) %s\n", t.ID, t.Priority, due, goalPart, t.Title)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Projects && (len(c.ProjectTasks) > 0 || len(c.ProjectMilestones) > 0) {
		b.WriteString("## 项目任务与里程碑（引用任务时 source_kind=\"project_task\", source_id=task_id）\n")
		for _, ml := range c.ProjectMilestones {
			due := ""
			if ml.DueAt != nil {
				due = " 截止" + ml.DueAt.Format("01-02")
			}
			fmt.Fprintf(&b, "- [里程碑] %s / %s%s\n", ml.ProjectName, ml.Title, due)
		}
		for _, pt := range c.ProjectTasks {
			fmt.Fprintf(&b, "- [task_id=%s] (%s | %s | P%d) %s\n", pt.ID, pt.ProjectName, pt.Status, pt.Priority, pt.Title)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.WeeklyReview && len(c.WeeklyNextSteps) > 0 {
		b.WriteString("## 最近周报的下周建议（引用时 source_kind=\"weekly\"")
		if c.WeeklyNoteID != "" {
			fmt.Fprintf(&b, ", source_id=%q", c.WeeklyNoteID)
		}
		b.WriteString("）\n")
		for _, s := range c.WeeklyNextSteps {
			fmt.Fprintf(&b, "- %s\n", s)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Practice && (c.PracticeCardsDue > 0 || len(c.PracticeProblems) > 0) {
		b.WriteString("## 学习 / 刷题与记忆卡片（引用单题或多题时 source_kind=\"practice\"；source_id 填主题目 slug，若一条任务包含多道题请在 source_ids 填入全部准确 slug 数组；仅复习卡片则留空）\n")
		if c.PracticeCardsDue > 0 {
			fmt.Fprintf(&b, "- 当前活跃待复习记忆卡片：%d 张\n", c.PracticeCardsDue)
		}
		for _, p := range c.PracticeProblems {
			fmt.Fprintf(&b, "- [slug=%s] (%s) %s\n", p.Slug, p.Difficulty, p.Title)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Codelab && len(c.CodelabItems) > 0 {
		b.WriteString("## 源码阅读进度（引用时 source_kind=\"codelab\", source_id=repo_id，多仓库填 source_ids）\n")
		for _, it := range c.CodelabItems {
			next := truncateStr(it.NextStep, 100)
			if next != "" {
				fmt.Fprintf(&b, "- [repo_id=%s] %s (%s) 下一步：%s (约 %d 分钟)\n", it.RepoID, it.RepoName, it.Route, next, maxInt(it.EstMin, 25))
			} else {
				fmt.Fprintf(&b, "- [repo_id=%s] %s (%s) (约 %d 分钟)\n", it.RepoID, it.RepoName, it.Route, maxInt(it.EstMin, 25))
			}
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Collect && len(c.CollectItems) > 0 {
		b.WriteString("## 收藏待复习（引用时 source_kind=\"collect\", source_id=collect_id，多条填 source_ids）\n")
		for _, it := range c.CollectItems {
			fmt.Fprintf(&b, "- [collect_id=%s] [%s] %s (%s)\n", it.ID, it.Kind, truncateStr(it.Title, 80), it.Site)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.RSS && len(c.RSSItems) > 0 {
		b.WriteString("## RSS 稍后阅读 / 重点文章（引用时 source_kind=\"rss\", source_id=article_id，多篇填 source_ids）\n")
		for _, it := range c.RSSItems {
			tag := "重点未读"
			if it.Later {
				tag = "稍后看"
			}
			fmt.Fprintf(&b, "- [article_id=%s] [%s] %s\n", it.ID, tag, truncateStr(it.Title, 80))
		}
		b.WriteString("\n")
	}

	if len(c.YesterdayUnfin) > 0 {
		b.WriteString("## 昨日已采纳但未完成的任务（请评估继续置顶、拆小起步或暂缓）\n")
		for _, it := range c.YesterdayUnfin {
			fmt.Fprintf(&b, "- %s (原预计 %d 分钟)\n", it.Title, it.EstMinutes)
		}
		b.WriteString("\n")
	}

	return b.String()
}

func truncateStr(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
