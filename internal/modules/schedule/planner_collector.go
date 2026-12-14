package schedule

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"dashbord/internal/store"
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
	ActiveSources     store.PlannerSources
	Goals             []store.Goal
	TodayEvents       []Occurrence
	OpenTodos         []store.ScheduleTodo
	ProjectTasks      []plannerProjectTask
	ProjectMilestones []projectMilestoneSummary
	UserProfile       store.AIUserProfile
	RecentDigests     []noteDigestSummary
	WeeklyNextSteps   []string
	WeeklyNoteID      string // note holding the weekly report the next steps come from (may be empty)
	PracticeCardsDue  int
	PracticeProblems  []practiceSummary
	CodelabItems      []codelabSummary
	CollectItems      []collectSummary
	RSSItems          []rssSummary
	YesterdayUnfin    []store.DailyPlanItem

	// Strict allowlists used to sanitize AI output and prevent hallucinated IDs.
	ValidGoalIDs        map[string]store.Goal
	ValidTodoIDs        map[string]store.ScheduleTodo
	ValidProjectTaskIDs map[string]plannerProjectTask
	// Entity refs of learning/reading sources, so plan items can link to the exact entry.
	ValidPracticeSlugs  map[string]bool
	ValidCodelabRepoIDs map[string]bool
	ValidCollectIDs     map[string]bool
	ValidRSSIDs         map[string]bool
}

type plannerProjectTask struct {
	ID          string
	ProjectID   string
	ProjectName string
	Title       string
	Status      string
	Priority    int
	DueAt       *time.Time
	UpdatedAt   time.Time
}

type projectMilestoneSummary struct {
	ID          string
	ProjectName string
	Title       string
	DueAt       *time.Time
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
	RepoID   string
	RepoName string
	Route    string
	NextStep string
	EstMin   int
}

type collectSummary struct {
	ID    string
	Title string
	Kind  string
	Site  string
}

type rssSummary struct {
	ID    string
	Title string
	Later bool
}

func (m *Module) isFeatureEnabled(id string) bool {
	if m.FeatureEnabled == nil {
		return true
	}
	return m.FeatureEnabled(id)
}

// EffectiveSources resolves which data sources are active after applying optional per-call
// overrides and module feature switches.
func (m *Module) EffectiveSources(base store.PlannerSources, override *store.PlannerSources) store.PlannerSources {
	s := base
	if override != nil {
		s = *override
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
	return s
}

// CollectPlannerContext gathers bounded, structured context strictly from the enabled sources.
func (m *Module) CollectPlannerContext(now time.Time, planDate string, cfg store.PlannerSettings, override *store.PlannerSources) *PlannerContext {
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
	ctx := &PlannerContext{
		PlanDate:            planDate,
		Now:                 nowLoc,
		IsWeekend:           isWeekend,
		AvailableHours:      availHours,
		MaxDailyFocus:       cfg.MaxDailyFocus,
		SourcesUsed:         eff.EnabledList(),
		ActiveSources:       eff,
		ValidGoalIDs:        map[string]store.Goal{},
		ValidTodoIDs:        map[string]store.ScheduleTodo{},
		ValidProjectTaskIDs: map[string]plannerProjectTask{},
		ValidPracticeSlugs:  map[string]bool{},
		ValidCodelabRepoIDs: map[string]bool{},
		ValidCollectIDs:     map[string]bool{},
		ValidRSSIDs:         map[string]bool{},
	}

	// 1. Goals
	if eff.Goals {
		if goals, err := m.st.ListGoals(); err == nil {
			for _, g := range goals {
				if g.Status == store.GoalStatusActive {
					ctx.Goals = append(ctx.Goals, g)
					ctx.ValidGoalIDs[g.ID] = g
				}
			}
			if len(ctx.Goals) > 25 {
				ctx.Goals = ctx.Goals[:25]
			}
		}
	}

	// 2. Schedule events (today's busy slots)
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
					ctx.TodayEvents = append(ctx.TodayEvents, o)
					if !o.AllDay {
						mins := int(dur.Minutes())
						if mins > 0 && mins < 16*60 {
							ctx.BookedMinutes += mins
						}
					}
				}
			}
			sort.Slice(ctx.TodayEvents, func(i, j int) bool {
				return ctx.TodayEvents[i].Start.Before(ctx.TodayEvents[j].Start)
			})
		}
	}
	totalAvailMin := int(availHours * 60)
	ctx.FreeMinutes = totalAvailMin - ctx.BookedMinutes/2
	if ctx.FreeMinutes < 45 {
		ctx.FreeMinutes = 45
	}

	// 3. Personal GTD Todos
	if eff.Todos {
		if todos, err := m.st.ListScheduleTodos(store.TodoFilter{View: "all", Now: nowLoc, Loc: loc}); err == nil {
			// Sort: overdue / today first, then high priority, then linked to goal.
			sort.SliceStable(todos, func(i, j int) bool {
				oi := store.IsTodoOverdue(&todos[i], nowLoc, loc)
				oj := store.IsTodoOverdue(&todos[j], nowLoc, loc)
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
			ctx.OpenTodos = todos
			for _, t := range todos {
				ctx.ValidTodoIDs[t.ID] = t
			}
		}
	}

	// 4. Projects (open tasks + upcoming milestones)
	if eff.Projects {
		if projs, err := m.st.ListProjects(); err == nil {
			var tasks []plannerProjectTask
			for _, p := range projs {
				if ptasks, err := m.st.ListTasks(store.TaskFilter{ProjectID: p.ID}); err == nil {
					for _, tk := range ptasks {
						if tk.Status == store.TaskDone {
							continue
						}
						tasks = append(tasks, plannerProjectTask{
							ID:          tk.ID,
							ProjectID:   p.ID,
							ProjectName: p.Name,
							Title:       tk.Title,
							Status:      tk.Status,
							Priority:    tk.Priority,
							DueAt:       tk.DueAt,
							UpdatedAt:   tk.UpdatedAt,
						})
					}
				}
				if ms, err := m.st.ListMilestones(p.ID); err == nil {
					for _, ml := range ms {
						if !ml.Done {
							ctx.ProjectMilestones = append(ctx.ProjectMilestones, projectMilestoneSummary{
								ID: ml.ID, ProjectName: p.Name, Title: ml.Title, DueAt: ml.DueAt,
							})
						}
					}
				}
			}
			sort.SliceStable(tasks, func(i, j int) bool {
				if (tasks[i].Status == store.TaskDoing) != (tasks[j].Status == store.TaskDoing) {
					return tasks[i].Status == store.TaskDoing
				}
				if tasks[i].Priority != tasks[j].Priority {
					return tasks[i].Priority > tasks[j].Priority
				}
				return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
			})
			if len(tasks) > 20 {
				tasks = tasks[:20]
			}
			ctx.ProjectTasks = tasks
			for _, pt := range tasks {
				ctx.ValidProjectTaskIDs[pt.ID] = pt
			}
			if len(ctx.ProjectMilestones) > 8 {
				ctx.ProjectMilestones = ctx.ProjectMilestones[:8]
			}
		}
	}

	// 5. Notes memory (compact user profile + recent non-excluded digests ONLY; never raw long notes)
	if eff.Notes {
		if prof, err := m.st.GetAIUserProfile(); err == nil {
			ctx.UserProfile = prof
		}
		excluded, _ := m.st.ListAIExcludedNoteIDs()
		titleByID := map[string]string{}
		if notes, err := m.st.ListNotes(""); err == nil {
			for _, n := range notes {
				titleByID[n.ID] = n.Title
			}
		}
		if digests, err := m.st.ListNoteDigests(24); err == nil {
			cutoff := now.UTC().AddDate(0, 0, -21)
			for _, d := range digests {
				if excluded[d.NoteID] || d.Summary == "" {
					continue
				}
				title, exists := titleByID[d.NoteID]
				if !exists {
					continue
				}
				if len(ctx.RecentDigests) >= 8 {
					break
				}
				if d.NoteUpdatedAt.Before(cutoff) && len(ctx.RecentDigests) >= 3 {
					continue
				}
				ctx.RecentDigests = append(ctx.RecentDigests, noteDigestSummary{
					NoteID:    d.NoteID,
					Title:     title,
					Summary:   d.Summary,
					Themes:    d.Themes,
					GoalHints: d.GoalHints,
					UpdatedAt: d.NoteUpdatedAt,
				})
			}
		}
	}

	// 6. Weekly review NextSteps
	if eff.WeeklyReview {
		if locWR, err := m.st.GetWeeklyReviewLocal(); err == nil && locWR.LastReport != nil {
			ctx.WeeklyNoteID = strings.TrimSpace(locWR.LastReport.NoteID)
			for _, s := range locWR.LastReport.NextSteps {
				s = strings.TrimSpace(s)
				if s != "" {
					ctx.WeeklyNextSteps = append(ctx.WeeklyNextSteps, s)
				}
			}
		}
	}

	// 7. Practice (cards + unsolved problems)
	if eff.Practice {
		if cards, err := m.st.ListPracticeCards("", "active"); err == nil {
			ctx.PracticeCardsDue = len(cards)
		}
		if probs, err := m.st.ListPracticeProblems(); err == nil {
			for _, p := range probs {
				if len(ctx.PracticeProblems) >= 5 {
					break
				}
				title := p.TitleCN
				if title == "" {
					title = p.Title
				}
				ctx.PracticeProblems = append(ctx.PracticeProblems, practiceSummary{
					Slug: p.Slug, Title: title, Difficulty: p.Difficulty,
				})
				ctx.ValidPracticeSlugs[p.Slug] = true
			}
		}
	}

	// 8. Codelab (reading routes)
	if eff.Codelab {
		if repos, err := m.st.ListCodelabRepos(); err == nil {
			for _, repo := range repos {
				if len(ctx.CodelabItems) >= 5 {
					break
				}
				routes, err := m.st.ListCodelabRoutes(repo.ID)
				if err != nil {
					continue
				}
				for _, rt := range routes {
					doneIdx := map[int]bool{}
					if progs, err := m.st.ListCodelabProgress(rt.ID); err == nil {
						for _, pr := range progs {
							doneIdx[pr.StepIndex] = true
						}
					}
					for i, stp := range rt.Steps {
						if !doneIdx[i] {
							ctx.CodelabItems = append(ctx.CodelabItems, codelabSummary{
								RepoID:   repo.ID,
								RepoName: repo.DisplayName,
								Route:    rt.Goal,
								NextStep: fmt.Sprintf("%s: %s", stp.File, stp.Question),
								EstMin:   stp.EstMin,
							})
							ctx.ValidCodelabRepoIDs[repo.ID] = true
							break
						}
					}
					if len(ctx.CodelabItems) >= 5 {
						break
					}
				}
			}
		}
	}

	// 9. Collect (recent / pinned unarchived items)
	if eff.Collect {
		if items, _, err := m.st.ListCollectItems(store.CollectFilter{Limit: 6, Sort: "updated"}); err == nil {
			for _, it := range items {
				title := strings.TrimSpace(it.Title)
				if title == "" {
					title = it.URL
				}
				if title == "" {
					continue
				}
				ctx.CollectItems = append(ctx.CollectItems, collectSummary{
					ID: it.ID, Title: title, Kind: it.Kind, Site: it.SourceLabel,
				})
				ctx.ValidCollectIDs[it.ID] = true
			}
		}
	}

	// 10. RSS (later queue first, then starred unread)
	if eff.RSS {
		seen := map[string]bool{}
		if arts, err := m.st.ListRSSArticles(store.RSSFilter{Later: true, Limit: 6}); err == nil {
			for _, a := range arts {
				seen[a.ID] = true
				ctx.RSSItems = append(ctx.RSSItems, rssSummary{ID: a.ID, Title: a.Title, Later: true})
				ctx.ValidRSSIDs[a.ID] = true
			}
		}
		if len(ctx.RSSItems) < 6 {
			if arts, err := m.st.ListRSSArticles(store.RSSFilter{Starred: true, Unread: true, Limit: 6 - len(ctx.RSSItems)}); err == nil {
				for _, a := range arts {
					if seen[a.ID] {
						continue
					}
					ctx.RSSItems = append(ctx.RSSItems, rssSummary{ID: a.ID, Title: a.Title, Later: false})
					ctx.ValidRSSIDs[a.ID] = true
				}
			}
		}
	}

	// Yesterday's unfinished adopted items (for AI re-evaluation rather than blind rollover).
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
			ctx.YesterdayUnfin = append(ctx.YesterdayUnfin, it)
		}
	}

	return ctx
}

// RenderPromptContext formats the collected snapshot into a compact, token-efficient markdown block.
func (c *PlannerContext) RenderPromptContext() string {
	var b strings.Builder
	dayType := "工作日"
	if c.IsWeekend {
		dayType = "周末"
	}
	fmt.Fprintf(&b, "## 今日基本信息\n- 日期：%s（%s，当前时间 %s）\n- 计划专注预算：约 %.1f 小时（日历已占用 %d 分钟，建议安排总耗时不超过 %d 分钟）\n- 每日聚焦任务上限：%d 条\n- 本次启用数据源：%s\n\n",
		c.PlanDate, dayType, c.Now.Format("15:04"), c.AvailableHours, c.BookedMinutes, c.FreeMinutes, c.MaxDailyFocus, strings.Join(c.SourcesUsed, ", "))

	if c.ActiveSources.Notes && (c.UserProfile.Content != "" || len(c.RecentDigests) > 0) {
		b.WriteString("## 个人日常画像与近期笔记摘要（仅作理解上下文，勿直接复制敏感隐私）\n")
		if c.UserProfile.Content != "" {
			b.WriteString(truncateStr(c.UserProfile.Content, 1800))
			b.WriteString("\n\n")
		}
		if len(c.RecentDigests) > 0 {
			b.WriteString("### 近期活跃笔记摘要\n")
			for _, d := range c.RecentDigests {
				fmt.Fprintf(&b, "- 《%s》(%s)：%s", d.Title, d.UpdatedAt.Format("01-02"), truncateStr(d.Summary, 160))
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
				if store.IsTodoOverdue(&t, c.Now, c.Now.Location()) {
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
		b.WriteString("## 最近周报的下周建议\n")
		for _, s := range c.WeeklyNextSteps {
			fmt.Fprintf(&b, "- %s\n", s)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Practice && (c.PracticeCardsDue > 0 || len(c.PracticeProblems) > 0) {
		b.WriteString("## 学习 / 刷题与记忆卡片（source_kind=\"practice\"；引用练习题时 source_id=slug，复习记忆卡片时 source_id 留空）\n")
		if c.PracticeCardsDue > 0 {
			fmt.Fprintf(&b, "- 当前活跃待复习记忆卡片：%d 张\n", c.PracticeCardsDue)
		}
		for _, p := range c.PracticeProblems {
			fmt.Fprintf(&b, "- 练习题 [slug=%s] (%s): %s\n", p.Slug, p.Difficulty, p.Title)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Codelab && len(c.CodelabItems) > 0 {
		b.WriteString("## 源码阅读进度（source_kind=\"codelab\", source_id=repo_id）\n")
		for _, it := range c.CodelabItems {
			fmt.Fprintf(&b, "- [repo_id=%s] %s (%s) 下一步：%s (约 %d 分钟)\n", it.RepoID, it.RepoName, it.Route, truncateStr(it.NextStep, 100), maxInt(it.EstMin, 25))
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.Collect && len(c.CollectItems) > 0 {
		b.WriteString("## 收藏待复习（source_kind=\"collect\", source_id=collect_id）\n")
		for _, it := range c.CollectItems {
			fmt.Fprintf(&b, "- [collect_id=%s] [%s] %s (%s)\n", it.ID, it.Kind, truncateStr(it.Title, 80), it.Site)
		}
		b.WriteString("\n")
	}

	if c.ActiveSources.RSS && len(c.RSSItems) > 0 {
		b.WriteString("## RSS 稍后阅读 / 重点文章（source_kind=\"rss\", source_id=article_id）\n")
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
