package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/google/uuid"
)

// PlannerLLM is satisfied by *ai.Service and mock implementations in tests.
type PlannerLLM interface {
	Configured() bool
	Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

// GeneratePlanRequest configures a daily plan generation pass.
type GeneratePlanRequest struct {
	Date            string                `json:"date"`                       // YYYY-MM-DD (defaults to today local)
	SourcesOverride *store.PlannerSources `json:"sources_override,omitempty"` // optional one-shot override
	FocusHint       string                `json:"focus_hint,omitempty"`       // optional user hint for today
	ReplaceAdopted  bool                  `json:"replace_adopted,omitempty"`  // default false: keep adopted items
	SkipNoteDigest  bool                  `json:"skip_note_digest,omitempty"` // skip pre-plan incremental digest
}

// WhatNowRequest asks for an immediate next-action recommendation.
type WhatNowRequest struct {
	AvailableMinutes int                   `json:"available_minutes"`          // e.g. 15, 30, 60, 120
	Energy           string                `json:"energy"`                     // low | medium | high
	MoodNote         string                `json:"mood_note,omitempty"`        // optional short note
	SourcesOverride  *store.PlannerSources `json:"sources_override,omitempty"` // optional one-shot override
}

// WhatNowOption is one actionable suggestion for right now.
type WhatNowOption struct {
	Title      string `json:"title"`
	FirstStep  string `json:"first_step"`
	EstMinutes int    `json:"est_minutes"`
	Reason     string `json:"reason"`
	GoalID     string `json:"goal_id,omitempty"`
	GoalTitle  string `json:"goal_title,omitempty"`
	SourceKind string `json:"source_kind"`
	SourceID   string `json:"source_id,omitempty"`
	TodoID     string `json:"todo_id,omitempty"`
}

// WhatNowResponse returns the top action plus up to 2 alternatives.
type WhatNowResponse struct {
	Primary      WhatNowOption   `json:"primary"`
	Alternatives []WhatNowOption `json:"alternatives"`
	SourcesUsed  []string        `json:"sources_used"`
	Model        string          `json:"model"`
	GeneratedAt  time.Time       `json:"generated_at"`
}

// BreakdownResult holds AI-suggested milestones and todos for a Goal (preview before apply).
type BreakdownResult struct {
	GoalID     string               `json:"goal_id"`
	Milestones []BreakdownMilestone `json:"milestones"`
	Todos      []BreakdownTodo      `json:"todos"`
	Model      string               `json:"model"`
}

type BreakdownMilestone struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Horizon     string `json:"horizon"` // monthly | weekly | short
}

type BreakdownTodo struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Priority    int    `json:"priority"`
	EstMinutes  int    `json:"est_minutes"`
}

// DailyPlanItemView enriches DailyPlanItem with live completion status and goal metadata.
type DailyPlanItemView struct {
	store.DailyPlanItem
	Done      bool   `json:"done"`
	GoalTitle string `json:"goal_title,omitempty"`
	GoalColor string `json:"goal_color,omitempty"`
}

// DailyPlanView is returned to desktop & mobile frontends.
type DailyPlanView struct {
	store.DailyPlan
	Items []DailyPlanItemView `json:"items"`
}

func (m *Module) localDateString(t time.Time) string {
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("2006-01-02")
}

// EnrichDailyPlan attaches live done state (from ScheduleTodo / ProjectTask) and goal labels.
func (m *Module) EnrichDailyPlan(p *store.DailyPlan) DailyPlanView {
	view := DailyPlanView{
		DailyPlan: *p,
		Items:     make([]DailyPlanItemView, 0, len(p.Items)),
	}
	goalByID := map[string]store.Goal{}
	if goals, err := m.st.ListGoals(); err == nil {
		for _, g := range goals {
			goalByID[g.ID] = g
		}
	}
	for _, it := range p.Items {
		iv := DailyPlanItemView{DailyPlanItem: it}
		if it.EventID != "" {
			// The calendar block was deleted: show the item as not scheduled so it can be placed again.
			if _, err := m.st.GetScheduleEvent(it.EventID); errors.Is(err, store.ErrNotFound) {
				iv.EventID = ""
			}
		}
		if it.GoalID != "" {
			if g, ok := goalByID[it.GoalID]; ok {
				iv.GoalTitle = g.Title
				iv.GoalColor = g.Color
			}
		}
		if it.TodoID != "" {
			if td, err := m.st.GetScheduleTodo(it.TodoID); err == nil {
				iv.Done = td.Done
			}
		} else if it.SourceKind == "project_task" && it.SourceID != "" {
			if tk, err := m.st.GetTask(it.SourceID); err == nil {
				iv.Done = tk.Status == store.TaskDone
			}
		}
		view.Items = append(view.Items, iv)
	}
	return view
}

// GenerateDailyPlan generates (or regenerates) a focused plan for req.Date using configured sources.
func (m *Module) GenerateDailyPlan(ctx context.Context, req GeneratePlanRequest) (*store.DailyPlan, error) {
	m.plannerOpMu.Lock()
	defer m.plannerOpMu.Unlock()

	cfg, err := m.st.GetPlannerSettings()
	if err != nil {
		return nil, err
	}
	now := m.now()
	planDate := strings.TrimSpace(req.Date)
	if planDate == "" {
		planDate = m.localDateString(now)
	}

	eff := m.EffectiveSources(cfg.Sources, req.SourcesOverride)
	// Before planning, run a bounded incremental digest of recently changed notes if Notes source is ON.
	if eff.Notes && !req.SkipNoteDigest {
		if _, derr := m.digestNotesLocked(ctx, DigestModeRecent); derr != nil {
			log.Printf("[planner] 笔记增量消化警告（不阻塞今日规划）: %v", derr)
		}
	}

	pctx := m.CollectPlannerContext(now, planDate, cfg, req.SourcesOverride)

	var generated store.DailyPlan
	if m.AI != nil && m.AI.Configured() {
		plan, aiErr := m.generateDailyPlanWithAI(ctx, pctx, strings.TrimSpace(req.FocusHint))
		if aiErr == nil && len(plan.Items) > 0 {
			generated = plan
		} else {
			if aiErr != nil {
				log.Printf("[planner] AI 规划失败，降级本地规则引擎: %v", aiErr)
			}
			generated = m.generateRuleFallbackPlan(pctx)
		}
	} else {
		generated = m.generateRuleFallbackPlan(pctx)
	}

	// Preserve existing adopted items when regenerating unless ReplaceAdopted is true.
	if !req.ReplaceAdopted {
		if old, err := m.st.GetDailyPlanByDate(planDate); err == nil {
			var kept []store.DailyPlanItem
			seenTodo := map[string]bool{}
			seenSource := map[string]bool{}
			for _, it := range old.Items {
				if it.Adopted && !it.Dismissed {
					kept = append(kept, it)
					if it.TodoID != "" {
						seenTodo[it.TodoID] = true
					}
					if it.SourceKind != "" && it.SourceID != "" {
						seenSource[it.SourceKind+":"+it.SourceID] = true
					}
				}
			}
			if len(kept) > 0 {
				combined := append([]store.DailyPlanItem{}, kept...)
				for _, it := range generated.Items {
					if len(combined) >= cfg.MaxDailyFocus+2 {
						break
					}
					if it.TodoID != "" && seenTodo[it.TodoID] {
						continue
					}
					if it.SourceID != "" && uniqueSourceKind(it.SourceKind) && seenSource[it.SourceKind+":"+it.SourceID] {
						continue
					}
					it.IsTop = false
					combined = append(combined, it)
				}
				hasTop := false
				for i := range combined {
					combined[i].SortOrder = i + 1
					if combined[i].IsTop {
						hasTop = true
					}
				}
				if !hasTop && len(combined) > 0 {
					combined[0].IsTop = true
				}
				generated.Items = combined
				generated.Status = "active"
			}
		}
	}

	generated.PlanDate = planDate
	generated.SourcesUsed = pctx.SourcesUsed
	generated.GeneratedAt = now.UTC()

	saved, err := m.st.SaveDailyPlan(generated)
	if err != nil {
		return nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "生成今日规划"})
	}
	return saved, nil
}

type aiDailyPlanJSON struct {
	Summary   string `json:"summary"`
	FocusNote string `json:"focus_note"`
	Items     []struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		IsTop       bool   `json:"is_top"`
		EstMinutes  int    `json:"est_minutes"`
		Reason      string `json:"reason"`
		GoalID      string `json:"goal_id"`
		SourceKind  string `json:"source_kind"`
		SourceID    string `json:"source_id"`
	} `json:"items"`
	GoalSuggestions []struct {
		Kind        string `json:"kind"` // new_goal | new_milestone | stalled_nudge
		Title       string `json:"title"`
		Description string `json:"description"`
		Horizon     string `json:"horizon"`
		ParentID    string `json:"parent_id"`
		Reason      string `json:"reason"`
	} `json:"goal_suggestions"`
}

func (m *Module) generateDailyPlanWithAI(ctx context.Context, pctx *PlannerContext, focusHint string) (store.DailyPlan, error) {
	var b strings.Builder
	b.WriteString(pctx.RenderPromptContext())
	if focusHint != "" {
		fmt.Fprintf(&b, "## 用户今日补充诉求\n%s\n\n", focusHint)
	}
	fmt.Fprintf(&b, `请基于以上已启用的数据源，为用户制定今天（%s）最清晰、可执行、无心理负担的聚焦行动计划。

严格输出纯 JSON（不要 Markdown 代码块、不要多余说明），格式如下：
{
  "summary": "1-2句总结今天的节奏和重心",
  "focus_note": "一句话提醒今天的能量分配或防分心建议",
  "items": [
    {
      "title": "具体动词开头的行动标题（可直接上手）",
      "description": "1-2句执行要点或起步步骤",
      "is_top": true,
      "est_minutes": 45,
      "reason": "为什么要今天做它（关联目标/截止/近期笔记线索）",
      "goal_id": "若关联活跃目标请填写上方出现的准确 goal_id，否则留空",
      "source_kind": "todo | project_task | goal_new | practice | codelab | collect | rss | weekly",
      "source_id": "引用了上方已列出的具体条目时填写其准确 ID（todo_id / task_id / 练习题 slug / repo_id / collect_id / article_id），否则留空"
    }
  ],
  "goal_suggestions": [
    {
      "kind": "new_goal | new_milestone | stalled_nudge",
      "title": "建议创建的新目标/阶段目标标题或停滞目标唤醒建议",
      "description": "简短说明",
      "horizon": "long | quarterly | monthly | weekly | short",
      "parent_id": "若为 new_milestone 或 stalled_nudge 请填上方真实 goal_id，否则留空",
      "reason": "结合笔记或目标进度说明提出该建议的原因"
    }
  ]
}

约束：
1. items 数量为 3 到 %d 条（若候选极少可 1-3 条），恰好 1 条 is_top=true；总 est_minutes 不超过 %d 分钟。
2. 若某个活跃目标没有具体待办，请直接用 source_kind="goal_new" 为其拆出 1 条今天就能完成的 20-45 分钟最小具体行动！
3. 严禁编造上方未出现的 goal_id / todo_id / task_id。
4. goal_suggestions 最多 2 条（没有明显线索可为空数组 []）。
`, pctx.PlanDate, pctx.MaxDailyFocus, pctx.FreeMinutes)

	res, err := m.AI.Stream(ctx, ai.Request{
		System:    "你是冷静、克制、极度务实的个人日程与目标规划教练。帮助用户在迷茫时一眼看清今天最重要的 3~5 件事，始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 12000,
	}, nil)
	if err != nil {
		return store.DailyPlan{}, err
	}

	raw := extractJSON(res.Text)
	var parsed aiDailyPlanJSON
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return store.DailyPlan{}, fmt.Errorf("解析今日规划 JSON 失败: %w", err)
	}

	plan := store.DailyPlan{
		PlanDate:        pctx.PlanDate,
		Status:          "draft",
		Summary:         truncateStr(parsed.Summary, 300),
		FocusNote:       truncateStr(parsed.FocusNote, 200),
		Items:           make([]store.DailyPlanItem, 0, len(parsed.Items)),
		GoalSuggestions: make([]store.GoalSuggestion, 0, len(parsed.GoalSuggestions)),
		Model:           res.Model,
	}

	topSet := false
	for i, rawItem := range parsed.Items {
		if len(plan.Items) >= pctx.MaxDailyFocus {
			break
		}
		title := strings.TrimSpace(rawItem.Title)
		if title == "" {
			continue
		}
		est := rawItem.EstMinutes
		if est <= 0 || est > 240 {
			est = 30
		}
		// Sanitize IDs strictly against allowlists!
		goalID := strings.TrimSpace(rawItem.GoalID)
		if _, ok := pctx.ValidGoalIDs[goalID]; !ok {
			goalID = ""
		}
		srcKind, srcID := sanitizeSourceRef(pctx, rawItem.SourceKind, rawItem.SourceID)
		if srcKind == "todo" && goalID == "" {
			goalID = pctx.ValidTodoIDs[srcID].GoalID
		}

		isTop := rawItem.IsTop && !topSet
		if isTop {
			topSet = true
		}
		plan.Items = append(plan.Items, store.DailyPlanItem{
			ID:          uuid.NewString(),
			Title:       truncateStr(title, 180),
			Description: truncateStr(rawItem.Description, 400),
			IsTop:       isTop,
			EstMinutes:  est,
			Reason:      truncateStr(rawItem.Reason, 180),
			GoalID:      goalID,
			SourceKind:  srcKind,
			SourceID:    srcID,
			SortOrder:   i + 1,
		})
	}
	if !topSet && len(plan.Items) > 0 {
		plan.Items[0].IsTop = true
	}

	for _, s := range parsed.GoalSuggestions {
		if len(plan.GoalSuggestions) >= 3 {
			break
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			continue
		}
		kind := s.Kind
		if kind != "new_goal" && kind != "new_milestone" && kind != "stalled_nudge" {
			kind = "new_goal"
		}
		parentID := strings.TrimSpace(s.ParentID)
		if parentID != "" {
			if g, ok := pctx.ValidGoalIDs[parentID]; !ok || (kind == "new_milestone" && g.ParentID != "") {
				parentID = ""
			}
		}
		plan.GoalSuggestions = append(plan.GoalSuggestions, store.GoalSuggestion{
			ID:          uuid.NewString(),
			Kind:        kind,
			Title:       truncateStr(title, 150),
			Description: truncateStr(s.Description, 300),
			Horizon:     s.Horizon,
			ParentID:    parentID,
			Reason:      truncateStr(s.Reason, 180),
			Status:      "pending",
		})
	}

	return plan, nil
}

// generateRuleFallbackPlan builds a deterministic, zero-AI focus plan from enabled sources.
func (m *Module) generateRuleFallbackPlan(pctx *PlannerContext) store.DailyPlan {
	type scored struct {
		score int
		item  store.DailyPlanItem
	}
	var cands []scored
	loc := pctx.Now.Location()
	dayEnd := time.Date(pctx.Now.Year(), pctx.Now.Month(), pctx.Now.Day()+1, 0, 0, 0, 0, loc)

	// 1. Open todos
	for _, t := range pctx.OpenTodos {
		sc := 20 + t.Priority*12
		reason := "已有个人待办"
		if store.IsTodoOverdue(&t, pctx.Now, loc) {
			sc += 40
			reason = "已逾期，优先清掉心理负担"
		} else if t.DueAt != nil && t.DueAt.In(loc).Before(dayEnd) {
			sc += 30
			reason = "今日到期"
		}
		if t.GoalID != "" {
			if g, ok := pctx.ValidGoalIDs[t.GoalID]; ok {
				sc += 15 + g.Priority*4
				reason = fmt.Sprintf("推进目标「%s」", g.Title)
			}
		}
		cands = append(cands, scored{
			score: sc,
			item: store.DailyPlanItem{
				ID:          uuid.NewString(),
				Title:       t.Title,
				Description: t.Description,
				EstMinutes:  30,
				Reason:      reason,
				GoalID:      t.GoalID,
				SourceKind:  "todo",
				SourceID:    t.ID,
			},
		})
	}

	// 2. Open project tasks
	for _, pt := range pctx.ProjectTasks {
		sc := 18 + pt.Priority*12
		reason := fmt.Sprintf("项目「%s」任务", pt.ProjectName)
		if pt.Status == store.TaskDoing {
			sc += 20
			reason = fmt.Sprintf("项目「%s」进行中任务", pt.ProjectName)
		}
		cands = append(cands, scored{
			score: sc,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      fmt.Sprintf("[%s] %s", pt.ProjectName, pt.Title),
				EstMinutes: 45,
				Reason:     reason,
				SourceKind: "project_task",
				SourceID:   pt.ID,
			},
		})
	}

	// 3. Active goals lacking concrete open todos or stalled >= 7 days
	goalHasOpenTodo := map[string]bool{}
	for _, t := range pctx.OpenTodos {
		if t.GoalID != "" {
			goalHasOpenTodo[t.GoalID] = true
		}
	}
	var suggestions []store.GoalSuggestion
	for _, g := range pctx.Goals {
		if g.StalledDays >= 7 && len(suggestions) < 2 {
			suggestions = append(suggestions, store.GoalSuggestion{
				ID:          uuid.NewString(),
				Kind:        "stalled_nudge",
				Title:       g.Title,
				Description: fmt.Sprintf("该目标已停滞 %d 天，建议拆出一个 20 分钟最小起步动作。", g.StalledDays),
				ParentID:    g.ID,
				Reason:      fmt.Sprintf("已停滞 %d 天", g.StalledDays),
				Status:      "pending",
			})
		}
		if !goalHasOpenTodo[g.ID] {
			sc := 25 + g.Priority*10
			if g.StalledDays >= 7 {
				sc += 12
			}
			cands = append(cands, scored{
				score: sc,
				item: store.DailyPlanItem{
					ID:          uuid.NewString(),
					Title:       fmt.Sprintf("推进目标「%s」：完成一个 25 分钟最小行动", g.Title),
					Description: g.Description,
					EstMinutes:  25,
					Reason:      "该活跃目标尚无待办，先用 25 分钟启动",
					GoalID:      g.ID,
					SourceKind:  "goal_new",
				},
			})
		}
	}

	// 4. Weekly next steps / Practice / Codelab / Collect / RSS
	for _, step := range pctx.WeeklyNextSteps {
		cands = append(cands, scored{
			score: 26,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      step,
				EstMinutes: 30,
				Reason:     "来自最近周报的下周建议",
				SourceKind: "weekly",
				SourceID:   pctx.WeeklyNoteID,
			},
		})
	}
	if pctx.PracticeCardsDue > 0 {
		cands = append(cands, scored{
			score: 24,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      fmt.Sprintf("复习学习记忆卡片（当前 %d 张活跃）", pctx.PracticeCardsDue),
				EstMinutes: 15,
				Reason:     "保持艾宾浩斯复习节奏",
				SourceKind: "practice",
			},
		})
	}
	if len(pctx.CodelabItems) > 0 {
		cl := pctx.CodelabItems[0]
		cands = append(cands, scored{
			score: 22,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      fmt.Sprintf("源码阅读 %s：%s", cl.RepoName, truncateStr(cl.NextStep, 60)),
				EstMinutes: maxInt(cl.EstMin, 25),
				Reason:     "推进源码阅读路线下一步",
				SourceKind: "codelab",
				SourceID:   cl.RepoID,
			},
		})
	}
	if len(pctx.RSSItems) > 0 {
		cands = append(cands, scored{
			score: 16,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      "阅读稍后看文章：" + truncateStr(pctx.RSSItems[0].Title, 60),
				EstMinutes: 15,
				Reason:     "消化稍后阅读队列",
				SourceKind: "rss",
				SourceID:   pctx.RSSItems[0].ID,
			},
		})
	} else if len(pctx.CollectItems) > 0 {
		cands = append(cands, scored{
			score: 15,
			item: store.DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      "复习收藏：" + truncateStr(pctx.CollectItems[0].Title, 60),
				EstMinutes: 15,
				Reason:     "回顾近期收藏内容",
				SourceKind: "collect",
				SourceID:   pctx.CollectItems[0].ID,
			},
		})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		return cands[i].score > cands[j].score
	})

	limit := pctx.MaxDailyFocus
	if limit <= 0 {
		limit = 4
	}
	items := make([]store.DailyPlanItem, 0, limit)
	usedMin := 0
	for _, c := range cands {
		if len(items) >= limit {
			break
		}
		if len(items) > 0 && usedMin+c.item.EstMinutes > pctx.FreeMinutes {
			continue
		}
		c.item.SortOrder = len(items) + 1
		if len(items) == 0 {
			c.item.IsTop = true
		}
		items = append(items, c.item)
		usedMin += c.item.EstMinutes
	}

	summary := fmt.Sprintf("基于本地规则为您精选了 %d 项今日任务（总预计 %d 分钟）。", len(items), usedMin)
	if len(items) == 0 {
		summary = "当前启用数据源中暂无待处理任务，可以先新增 1 个近期目标或切换更多数据源。"
	}
	return store.DailyPlan{
		PlanDate:        pctx.PlanDate,
		Status:          "draft",
		Summary:         summary,
		FocusNote:       "先完成 Top 1 最重要事项，其余按精力节奏推进。",
		Items:           items,
		GoalSuggestions: suggestions,
		SourcesUsed:     pctx.SourcesUsed,
		Model:           "rule-fallback",
	}
}

// AdoptPlanItems materializes adopted items as real ScheduleTodos (single source of truth).
func (m *Module) AdoptPlanItems(planDate string, itemIDs []string, adoptAll bool) (*store.DailyPlan, error) {
	plan, err := m.st.GetDailyPlanByDate(planDate)
	if err != nil {
		return nil, err
	}
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	dayStart, err := time.ParseInLocation("2006-01-02", plan.PlanDate, loc)
	if err != nil {
		now := m.now().In(loc)
		dayStart = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	}
	dueToday := dayStart.UTC()

	wanted := map[string]bool{}
	for _, id := range itemIDs {
		wanted[id] = true
	}

	changedTodos := false
	for i := range plan.Items {
		it := &plan.Items[i]
		if it.Dismissed || it.Adopted {
			continue
		}
		if !adoptAll && !wanted[it.ID] {
			continue
		}
		switch it.SourceKind {
		case "todo":
			if it.SourceID != "" {
				if td, err := m.st.GetScheduleTodo(it.SourceID); err == nil {
					needUpdate := false
					if td.DueAt == nil {
						td.DueAt = &dueToday
						td.AllDay = true
						needUpdate = true
					}
					if td.GoalID == "" && it.GoalID != "" {
						td.GoalID = it.GoalID
						needUpdate = true
					}
					if needUpdate {
						_, _ = m.st.UpdateScheduleTodo(td.ID, *td)
						changedTodos = true
					}
					it.TodoID = td.ID
					it.Adopted = true
					continue
				}
			}
			// Fallback to creating a new todo if referenced todo disappeared.
			fallthrough
		case "goal_new", "practice", "codelab", "collect", "rss", "weekly":
			prio := store.TodoPriorityMedium
			if it.IsTop {
				prio = store.TodoPriorityHigh
			}
			desc := strings.TrimSpace(it.Description)
			if it.Reason != "" {
				if desc != "" {
					desc += "\n\n"
				}
				desc += "规划理由：" + it.Reason
			}
			created, err := m.st.CreateScheduleTodo(store.ScheduleTodo{
				Title:       it.Title,
				Description: desc,
				Priority:    prio,
				DueAt:       &dueToday,
				AllDay:      true,
				GoalID:      it.GoalID,
			})
			if err != nil {
				return nil, err
			}
			it.TodoID = created.ID
			it.Adopted = true
			changedTodos = true
		case "project_task":
			// Project task stays in projects module (single source of truth); just mark adopted.
			it.Adopted = true
		default:
			it.Adopted = true
		}
	}
	plan.Status = "active"
	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		return nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "采纳今日规划任务"})
		if changedTodos {
			m.Events.Publish(events.Event{Type: events.TypeTodosChanged, Source: m.ID(), Summary: "采纳生成今日待办"})
		}
	}
	return saved, nil
}

// DismissPlanItem marks an item or goal suggestion as dismissed.
func (m *Module) DismissPlanItem(planDate, itemID, suggestionID string) (*store.DailyPlan, error) {
	plan, err := m.st.GetDailyPlanByDate(planDate)
	if err != nil {
		return nil, err
	}
	for i := range plan.Items {
		if plan.Items[i].ID == itemID {
			plan.Items[i].Dismissed = true
		}
	}
	for i := range plan.GoalSuggestions {
		if plan.GoalSuggestions[i].ID == suggestionID {
			plan.GoalSuggestions[i].Status = "dismissed"
		}
	}
	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		return nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "更新今日规划"})
	}
	return saved, nil
}

// AcceptGoalSuggestion creates a real Goal from an AI suggestion card.
func (m *Module) AcceptGoalSuggestion(planDate, suggestionID string) (*store.Goal, *store.DailyPlan, error) {
	plan, err := m.st.GetDailyPlanByDate(planDate)
	if err != nil {
		return nil, nil, err
	}
	idx := -1
	for i := range plan.GoalSuggestions {
		if plan.GoalSuggestions[i].ID == suggestionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil, store.ErrNotFound
	}
	sugg := &plan.GoalSuggestions[idx]
	if sugg.Status == "accepted" {
		// Idempotent: do not create duplicate Goal rows on repeated clicks or retries.
		return nil, plan, nil
	}
	horizon := sugg.Horizon
	if horizon == "" {
		if sugg.ParentID != "" {
			horizon = store.GoalHorizonShort
		} else {
			horizon = store.GoalHorizonQuarterly
		}
	}
	parentID := ""
	if sugg.Kind == "new_milestone" {
		parentID = sugg.ParentID
	}
	created, err := m.st.CreateGoal(store.Goal{
		ParentID:    parentID,
		Title:       sugg.Title,
		Description: sugg.Description,
		Horizon:     horizon,
		Status:      store.GoalStatusActive,
		Priority:    2,
	})
	if err != nil {
		return nil, nil, err
	}
	sugg.Status = "accepted"
	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		return created, nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "采纳建议目标"})
	}
	return created, saved, nil
}

// SchedulePlanItemToCalendar creates a calendar time block (ScheduleEvent) for a plan item.
func (m *Module) SchedulePlanItemToCalendar(planDate, itemID string, startAt, endAt *time.Time) (*store.ScheduleEvent, *store.DailyPlan, error) {
	plan, err := m.st.GetDailyPlanByDate(planDate)
	if err != nil {
		return nil, nil, err
	}
	idx := -1
	for i := range plan.Items {
		if plan.Items[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil, store.ErrNotFound
	}
	it := &plan.Items[idx]
	if it.EventID != "" {
		if existing, gerr := m.st.GetScheduleEvent(it.EventID); gerr == nil {
			// Idempotent: item already has a scheduled calendar block.
			return existing, plan, nil
		}
	}
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	est := it.EstMinutes
	if est <= 0 {
		est = 30
	}
	var start, end time.Time
	if startAt != nil && !startAt.IsZero() {
		start = *startAt
		if endAt != nil && endAt.After(start) {
			end = *endAt
		} else {
			end = start.Add(time.Duration(est) * time.Minute)
		}
	} else {
		start, end = m.findNextFreeSlot(plan.PlanDate, est, loc)
	}

	ev, err := m.st.CreateScheduleEvent(store.ScheduleEvent{
		Title:         it.Title,
		Description:   it.Description,
		StartAt:       start.UTC(),
		EndAt:         end.UTC(),
		AllDay:        false,
		RemindMinutes: 5,
		Repeat:        store.RepeatNone,
	})
	if err != nil {
		return nil, nil, err
	}
	it.EventID = ev.ID
	saved, err := m.st.SaveDailyPlan(*plan)
	if err != nil {
		return ev, nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "已排入今日时间轴"})
	}
	return ev, saved, nil
}

func (m *Module) findNextFreeSlot(planDate string, minutes int, loc *time.Location) (time.Time, time.Time) {
	dayStart, err := time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		now := m.now().In(loc)
		dayStart = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	}
	dayEnd := dayStart.AddDate(0, 0, 1)
	now := m.now().In(loc)
	// Start scanning from max(dayStart+09:00, rounded next 15m from now).
	cursor := dayStart.Add(9 * time.Hour)
	if now.After(cursor) && now.Before(dayEnd) {
		rem := (15 - now.Minute()%15) % 15
		if rem == 0 {
			rem = 15
		}
		cursor = now.Truncate(time.Minute).Add(time.Duration(rem) * time.Minute)
	}

	var busy []Occurrence
	if evs, err := m.st.ListScheduleEvents(); err == nil {
		for i := range evs {
			dur := evs[i].EndAt.Sub(evs[i].StartAt)
			for _, st := range Overlapping(&evs[i], dayStart, dayEnd, loc) {
				if !evs[i].AllDay {
					busy = append(busy, Occurrence{ScheduleEvent: evs[i], Start: st, End: st.Add(dur)})
				}
			}
		}
	}
	sort.Slice(busy, func(i, j int) bool { return busy[i].Start.Before(busy[j].Start) })

	dur := time.Duration(minutes) * time.Minute
	latest := dayStart.Add(22 * time.Hour)
	for _, b := range busy {
		if !b.End.After(cursor) {
			continue
		}
		if !cursor.Add(dur).After(b.Start) {
			return cursor, cursor.Add(dur)
		}
		if b.End.After(cursor) {
			cursor = b.End
		}
		if cursor.After(latest) {
			break
		}
	}
	return cursor, cursor.Add(dur)
}

// WhatNow recommends the single best next concrete action right now given available minutes & energy.
func (m *Module) WhatNow(ctx context.Context, req WhatNowRequest) (WhatNowResponse, error) {
	cfg, err := m.st.GetPlannerSettings()
	if err != nil {
		return WhatNowResponse{}, err
	}
	mins := req.AvailableMinutes
	if mins <= 0 || mins > 480 {
		mins = 30
	}
	energy := strings.TrimSpace(req.Energy)
	if energy != "low" && energy != "high" {
		energy = "medium"
	}
	now := m.now()
	planDate := m.localDateString(now)
	pctx := m.CollectPlannerContext(now, planDate, cfg, req.SourcesOverride)

	var todayItems []store.DailyPlanItem
	if plan, err := m.st.GetDailyPlanByDate(planDate); err == nil {
		for _, it := range plan.Items {
			if it.Dismissed {
				continue
			}
			if it.TodoID != "" {
				if td, err := m.st.GetScheduleTodo(it.TodoID); err == nil && td.Done {
					continue
				}
			}
			todayItems = append(todayItems, it)
		}
	}

	if m.AI != nil && m.AI.Configured() {
		if resp, err := m.whatNowWithAI(ctx, pctx, todayItems, mins, energy, strings.TrimSpace(req.MoodNote)); err == nil && resp.Primary.Title != "" {
			return resp, nil
		}
	}
	return m.whatNowFallback(pctx, todayItems, mins, energy), nil
}

type aiWhatNowJSON struct {
	Primary      WhatNowOption   `json:"primary"`
	Alternatives []WhatNowOption `json:"alternatives"`
}

func (m *Module) whatNowWithAI(ctx context.Context, pctx *PlannerContext, todayItems []store.DailyPlanItem, mins int, energy, moodNote string) (WhatNowResponse, error) {
	var b strings.Builder
	b.WriteString(pctx.RenderPromptContext())
	if len(todayItems) > 0 {
		b.WriteString("## 今日计划中尚未完成的任务\n")
		for _, it := range todayItems {
			fmt.Fprintf(&b, "- %s (预计%d分钟 | is_top=%v | goal_id=%s | todo_id=%s)\n",
				it.Title, it.EstMinutes, it.IsTop, it.GoalID, it.TodoID)
		}
		b.WriteString("\n")
	}
	energyCN := map[string]string{"low": "精力偏低（适合低阻力、整理/复习/短任务）", "medium": "精力正常", "high": "精力充沛（适合攻坚高价值深度任务）"}[energy]
	fmt.Fprintf(&b, "## 当前状态\n- 现在可用时间：%d 分钟\n- 当前精力：%s\n", mins, energyCN)
	if moodNote != "" {
		fmt.Fprintf(&b, "- 用户补充：%s\n", moodNote)
	}
	b.WriteString(`
请立即推荐「现在最值得立刻动手做的 1 件事（primary）」和最多 2 个备选（alternatives），总耗时必须匹配当前可用时间。
严格返回纯 JSON：
{
  "primary": {
    "title": "任务标题",
    "first_step": "接下来 2 分钟内就能迈出的具体第一步（消除启动阻力）",
    "est_minutes": 25,
    "reason": "为什么此时此刻最适合做它",
    "goal_id": "真实 goal_id 或空",
    "source_kind": "todo | project_task | goal_new | practice | codelab | collect | rss | weekly",
    "source_id": "上方列出的真实条目 ID（todo_id / task_id / 练习题 slug / repo_id / collect_id / article_id）或空",
    "todo_id": "若对应已有待办填其 todo_id，否则留空"
  },
  "alternatives": [ ... 最多 2 个同结构项 ... ]
}
`)

	res, err := m.AI.Stream(ctx, ai.Request{
		System:    "你是用户的即时行动教练，专门帮用户在发呆/卡壳时 10 秒内找到最合适当下时间与精力的下一步行动。始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	}, nil)
	if err != nil {
		return WhatNowResponse{}, err
	}
	var parsed aiWhatNowJSON
	if err := json.Unmarshal([]byte(extractJSON(res.Text)), &parsed); err != nil {
		return WhatNowResponse{}, err
	}
	sanitize := func(opt *WhatNowOption) {
		if opt.EstMinutes <= 0 || opt.EstMinutes > mins+15 {
			opt.EstMinutes = mins
		}
		if g, ok := pctx.ValidGoalIDs[opt.GoalID]; ok {
			opt.GoalTitle = g.Title
		} else {
			opt.GoalID = ""
		}
		if _, ok := pctx.ValidTodoIDs[opt.TodoID]; !ok {
			opt.TodoID = ""
		}
		opt.SourceKind, opt.SourceID = sanitizeSourceRef(pctx, opt.SourceKind, opt.SourceID)
	}
	sanitize(&parsed.Primary)
	alts := make([]WhatNowOption, 0, len(parsed.Alternatives))
	for i := range parsed.Alternatives {
		if strings.TrimSpace(parsed.Alternatives[i].Title) == "" || len(alts) >= 2 {
			continue
		}
		sanitize(&parsed.Alternatives[i])
		alts = append(alts, parsed.Alternatives[i])
	}
	return WhatNowResponse{
		Primary:      parsed.Primary,
		Alternatives: alts,
		SourcesUsed:  pctx.SourcesUsed,
		Model:        res.Model,
		GeneratedAt:  m.now().UTC(),
	}, nil
}

func (m *Module) whatNowFallback(pctx *PlannerContext, todayItems []store.DailyPlanItem, mins int, energy string) WhatNowResponse {
	var opts []WhatNowOption
	for _, it := range todayItems {
		if energy == "low" && it.EstMinutes > mins && it.EstMinutes > 30 {
			continue
		}
		opt := WhatNowOption{
			Title:      it.Title,
			FirstStep:  "打开相关上下文，专注投入前 10 分钟即可建立惯性。",
			EstMinutes: minInt(maxInt(it.EstMinutes, 15), mins),
			Reason:     "今日聚焦清单中未完成事项",
			GoalID:     it.GoalID,
			SourceKind: it.SourceKind,
			SourceID:   it.SourceID,
			TodoID:     it.TodoID,
		}
		if g, ok := pctx.ValidGoalIDs[it.GoalID]; ok {
			opt.GoalTitle = g.Title
		}
		opts = append(opts, opt)
	}
	if len(opts) < 3 {
		fb := m.generateRuleFallbackPlan(pctx)
		for _, it := range fb.Items {
			if len(opts) >= 3 {
				break
			}
			opt := WhatNowOption{
				Title:      it.Title,
				FirstStep:  "设定一个 " + fmt.Sprintf("%d", minInt(it.EstMinutes, mins)) + " 分钟番茄钟立即开始。",
				EstMinutes: minInt(maxInt(it.EstMinutes, 15), mins),
				Reason:     it.Reason,
				GoalID:     it.GoalID,
				SourceKind: it.SourceKind,
				SourceID:   it.SourceID,
				TodoID:     it.SourceID,
			}
			if it.SourceKind != "todo" {
				opt.TodoID = ""
			}
			if g, ok := pctx.ValidGoalIDs[it.GoalID]; ok {
				opt.GoalTitle = g.Title
			}
			opts = append(opts, opt)
		}
	}
	if len(opts) == 0 {
		opts = append(opts, WhatNowOption{
			Title:      "花 10 分钟梳理 1 个近期想达成的短期目标",
			FirstStep:  "打开「目标」页，写下未来 2 周最想完成的一件事。",
			EstMinutes: minInt(10, mins),
			Reason:     "当前候选任务为空，先明确方向",
			SourceKind: "goal_new",
		})
	}
	resp := WhatNowResponse{
		Primary:      opts[0],
		Alternatives: []WhatNowOption{},
		SourcesUsed:  pctx.SourcesUsed,
		Model:        "rule-fallback",
		GeneratedAt:  m.now().UTC(),
	}
	if len(opts) > 1 {
		resp.Alternatives = opts[1:minInt(len(opts), 3)]
	}
	return resp
}

// BreakdownGoal suggests short-term milestones and/or concrete todos for a Goal.
func (m *Module) BreakdownGoal(ctx context.Context, goalID, mode string) (BreakdownResult, error) {
	goal, err := m.st.GetGoal(goalID)
	if err != nil {
		return BreakdownResult{}, err
	}
	if mode != "milestones" && mode != "todos" {
		mode = "both"
	}
	if goal.ParentID != "" {
		// Child goals cannot nest another level of milestones.
		mode = "todos"
	}

	if m.AI == nil || !m.AI.Configured() {
		out := BreakdownResult{
			GoalID: goal.ID,
			Model:  "rule-fallback",
			Todos: []BreakdownTodo{
				{Title: fmt.Sprintf("明确《%s》的完成标准与第一步", goal.Title), Priority: 2, EstMinutes: 20},
				{Title: fmt.Sprintf("为《%s》安排本周第一次 30 分钟专注推进", goal.Title), Priority: 2, EstMinutes: 30},
				{Title: fmt.Sprintf("检查《%s》当前卡点并整理所需资料", goal.Title), Priority: 1, EstMinutes: 25},
			},
		}
		if mode != "todos" {
			out.Milestones = []BreakdownMilestone{
				{Title: fmt.Sprintf("第一阶段：跑通《%s》最小闭环", goal.Title), Horizon: store.GoalHorizonMonthly},
			}
		}
		return out, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "目标标题：%s\n周期：%s\n描述：%s\n", goal.Title, goal.Horizon, goal.Description)
	if goal.TargetDate != nil {
		fmt.Fprintf(&b, "截止日期：%s\n", goal.TargetDate.Format("2006-01-02"))
	}
	if goal.NoteID != "" {
		if d, err := m.st.GetNoteDigest(goal.NoteID); err == nil && d.Summary != "" {
			fmt.Fprintf(&b, "关联笔记摘要：%s\n", d.Summary)
		}
	}
	fmt.Fprintf(&b, `
请把该目标拆解为具体可执行的步骤（拆解模式：%s）。
严格输出纯 JSON：
{
  "milestones": [{"title":"阶段目标标题","description":"验收标准","horizon":"monthly|weekly|short"}],
  "todos": [{"title":"具体可执行待办","description":"简要做法","priority":2,"est_minutes":30}]
}
约束：
- mode="todos" 时 milestones 必须为空数组 []；
- mode="milestones" 时 todos 可为空数组 []；
- milestones 最多 4 条，todos 最多 6 条，每条待办都应是 15-60 分钟能推进的具体动作。
`, mode)

	aiRes, err := m.AI.Stream(ctx, ai.Request{
		System:    "你是目标拆解专家，擅长把宏大目标拆成低阻力、可验证的短期里程碑和具体待办。始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	}, nil)
	if err != nil {
		return BreakdownResult{}, err
	}
	var parsed struct {
		Milestones []BreakdownMilestone `json:"milestones"`
		Todos      []BreakdownTodo      `json:"todos"`
	}
	if err := json.Unmarshal([]byte(extractJSON(aiRes.Text)), &parsed); err != nil {
		return BreakdownResult{}, fmt.Errorf("解析目标拆解 JSON 失败: %w", err)
	}
	if goal.ParentID != "" {
		parsed.Milestones = nil
	}
	if parsed.Milestones == nil {
		parsed.Milestones = []BreakdownMilestone{}
	}
	if parsed.Todos == nil {
		parsed.Todos = []BreakdownTodo{}
	}
	return BreakdownResult{
		GoalID:     goal.ID,
		Milestones: parsed.Milestones,
		Todos:      parsed.Todos,
		Model:      aiRes.Model,
	}, nil
}

// CheckDailyPlanner runs inside Module's periodic loop to trigger automatic morning daily planning
// once per day on devices with planner_local.auto_gen_on_this_device enabled.
func (m *Module) CheckDailyPlanner() {
	cfg, err := m.st.GetPlannerSettings()
	if err != nil || !cfg.AutoDailyEnabled {
		return
	}
	locState, err := m.st.GetPlannerLocal()
	if err != nil || !locState.AutoGenOnThisDevice {
		return
	}
	now := m.now()
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	nowLoc := now.In(loc)
	today := nowLoc.Format("2006-01-02")
	if locState.LastAutoPlanDate == today {
		return
	}
	triggerAt := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), cfg.AutoDailyHour, cfg.AutoDailyMinute, 0, 0, loc)
	if nowLoc.Before(triggerAt) {
		return
	}
	// If today already has a plan (e.g. synced from another device or manually generated), mark done without re-spending tokens.
	if _, err := m.st.GetDailyPlanByDate(today); err == nil {
		locState.LastAutoPlanDate = today
		_ = m.st.SavePlannerLocal(locState)
		return
	}

	m.stopMu.Lock()
	baseCtx := m.plannerCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	m.stopMu.Unlock()

	m.plannerMu.Lock()
	if m.plannerRunning {
		m.plannerMu.Unlock()
		return
	}
	m.plannerRunning = true
	m.plannerWG.Add(1)
	m.plannerMu.Unlock()

	go func() {
		defer m.plannerWG.Done()
		defer func() {
			m.plannerMu.Lock()
			m.plannerRunning = false
			m.plannerMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
		defer cancel()
		if _, err := m.GenerateDailyPlan(ctx, GeneratePlanRequest{Date: today}); err != nil {
			if baseCtx.Err() == nil {
				log.Printf("[planner] 早间自动规划失败: %v", err)
			}
			return
		}
		if baseCtx.Err() != nil {
			return
		}
		ls, _ := m.st.GetPlannerLocal()
		ls.LastAutoPlanDate = today
		_ = m.st.SavePlannerLocal(ls)
	}()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var _ = errors.New

// sanitizeSourceRef checks an AI-supplied source reference against the collected allowlists, so plan items only link
// to entries that exist. Unknown kinds and missing todo / project-task refs become "goal_new"; for learning and
// reading sources an unknown ID is dropped (the item then opens the module page). Weekly items always point at the
// note of the latest weekly report.
func sanitizeSourceRef(pctx *PlannerContext, kind, id string) (string, string) {
	kind = strings.TrimSpace(kind)
	id = strings.TrimSpace(id)
	valid := func(m map[string]bool) string {
		if m[id] {
			return id
		}
		return ""
	}
	switch kind {
	case "todo":
		if _, ok := pctx.ValidTodoIDs[id]; ok {
			return kind, id
		}
		return "goal_new", ""
	case "project_task":
		if _, ok := pctx.ValidProjectTaskIDs[id]; ok {
			return kind, id
		}
		return "goal_new", ""
	case "practice":
		return kind, valid(pctx.ValidPracticeSlugs)
	case "codelab":
		return kind, valid(pctx.ValidCodelabRepoIDs)
	case "collect":
		return kind, valid(pctx.ValidCollectIDs)
	case "rss":
		return kind, valid(pctx.ValidRSSIDs)
	case "weekly":
		return kind, pctx.WeeklyNoteID
	default:
		return "goal_new", ""
	}
}

// uniqueSourceKind reports whether a source ID names one actionable entry (so an adopted item with the same ref
// makes a regenerated one redundant). Weekly steps share the report note and codelab steps share the repo.
func uniqueSourceKind(kind string) bool {
	switch kind {
	case "todo", "project_task", "practice", "collect", "rss":
		return true
	}
	return false
}
