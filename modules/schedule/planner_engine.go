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

	"github.com/google/uuid"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/events"
)

// PlannerLLM is the host AI service (*ai.Service); when nil, schedule falls back to `ai.chat.v1`
// on the capability broker (if registered) or its deterministic local rule engine.
type PlannerLLM interface {
	Configured() bool
	Complete(ctx context.Context, req ai.Request) (ai.Result, error)
}

// aiChatReq / aiChatRes are the `ai.chat.v1` wire shapes.
type aiChatReq struct {
	System    string          `json:"system,omitempty"`
	Messages  []aiChatMessage `json:"messages"`
	MaxTokens int             `json:"max_tokens,omitempty"`
}

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRes struct {
	Text  string `json:"text"`
	Model string `json:"model,omitempty"`
}

func (m *Module) aiConfigured() bool {
	if m.AI != nil && m.AI.Configured() {
		return true
	}
	return m.hasBrokerCapability("ai.chat.v1")
}

func (m *Module) completeLLM(ctx context.Context, req ai.Request) (ai.Result, error) {
	if m.AI != nil && m.AI.Configured() {
		return m.AI.Complete(ctx, req)
	}
	in := aiChatReq{System: req.System, MaxTokens: req.MaxTokens, Messages: make([]aiChatMessage, len(req.Messages))}
	for i, msg := range req.Messages {
		in.Messages[i] = aiChatMessage{Role: msg.Role, Content: msg.Content}
	}
	var out aiChatRes
	ok, err := m.callBroker(ctx, "ai.chat.v1", in, &out)
	if !ok {
		return ai.Result{}, ErrAINotReady
	}
	return ai.Result{Text: out.Text, Model: out.Model}, err
}

type GeneratePlanRequest struct {
	Date            string          `json:"date"`
	SourcesOverride *PlannerSources `json:"sources_override,omitempty"`
	FocusHint       string          `json:"focus_hint,omitempty"`
	ReplaceAdopted  bool            `json:"replace_adopted,omitempty"`
	SkipNoteDigest  bool            `json:"skip_note_digest,omitempty"`
}

type WhatNowRequest struct {
	AvailableMinutes int             `json:"available_minutes"`
	Energy           string          `json:"energy"`
	MoodNote         string          `json:"mood_note,omitempty"`
	SourcesOverride  *PlannerSources `json:"sources_override,omitempty"`
}

type WhatNowOption struct {
	Title      string           `json:"title"`
	FirstStep  string           `json:"first_step"`
	EstMinutes int              `json:"est_minutes"`
	Reason     string           `json:"reason"`
	GoalID     string           `json:"goal_id,omitempty"`
	GoalTitle  string           `json:"goal_title,omitempty"`
	SourceKind string           `json:"source_kind"`
	SourceID   string           `json:"source_id,omitempty"`
	SourceIDs  []string         `json:"source_ids,omitempty"`
	Targets    []PlanTargetView `json:"targets,omitempty"`
	TodoID     string           `json:"todo_id,omitempty"`
}

type WhatNowResponse struct {
	Primary      WhatNowOption   `json:"primary"`
	Alternatives []WhatNowOption `json:"alternatives"`
	SourcesUsed  []string        `json:"sources_used"`
	Model        string          `json:"model"`
	GeneratedAt  time.Time       `json:"generated_at"`
}

type BreakdownResult struct {
	GoalID     string               `json:"goal_id"`
	Milestones []BreakdownMilestone `json:"milestones"`
	Todos      []BreakdownTodo      `json:"todos"`
	Model      string               `json:"model"`
}

type BreakdownMilestone struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Horizon     string `json:"horizon"`
}

type BreakdownTodo struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Priority    int    `json:"priority"`
	EstMinutes  int    `json:"est_minutes"`
}

type DailyPlanItemView struct {
	DailyPlanItem
	Targets   []PlanTargetView `json:"targets,omitempty"`
	Done      bool             `json:"done"`
	GoalTitle string           `json:"goal_title,omitempty"`
	GoalColor string           `json:"goal_color,omitempty"`
}

type DailyPlanView struct {
	DailyPlan
	Items []DailyPlanItemView `json:"items"`
}

func (m *Module) localDateString(t time.Time) string {
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("2006-01-02")
}

func (m *Module) EnrichDailyPlan(p *DailyPlan) DailyPlanView {
	view := DailyPlanView{
		DailyPlan: *p,
		Items:     make([]DailyPlanItemView, 0, len(p.Items)),
	}
	goalByID := map[string]Goal{}
	if goals, err := m.st.ListGoals(); err == nil {
		for _, g := range goals {
			goalByID[g.ID] = g
		}
	}
	todosByID := map[string]ScheduleTodo{}
	taskMetaByID := map[string]struct{ ProjectID, Title string }{}
	for _, it := range p.Items {
		iv := DailyPlanItemView{DailyPlanItem: it}
		if it.EventID != "" {
			if _, err := m.st.GetScheduleEvent(it.EventID); errors.Is(err, ErrNotFound) {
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
				todosByID[it.TodoID] = *td
			}
		} else if it.SourceKind == "todo" && it.SourceID != "" {
			if td, err := m.st.GetScheduleTodo(it.SourceID); err == nil {
				iv.Done = td.Done
				todosByID[it.SourceID] = *td
			}
		} else if it.SourceKind == "project_task" && it.SourceID != "" {
			var tk struct {
				ProjectID string `json:"project_id"`
				Title     string `json:"title"`
				Status    string `json:"status"`
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			if ok, err := m.callBroker(ctx, "projects.get_task.v1", map[string]any{"id": it.SourceID}, &tk); ok && err == nil {
				iv.Done = tk.Status == "done"
				taskMetaByID[it.SourceID] = struct{ ProjectID, Title string }{ProjectID: tk.ProjectID, Title: tk.Title}
			}
			cancel()
		}
		view.Items = append(view.Items, iv)
	}
	m.enrichDailyPlanTargets(view.Items, todosByID, taskMetaByID)
	return view
}

func (m *Module) GenerateDailyPlan(ctx context.Context, req GeneratePlanRequest) (*DailyPlan, error) {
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
	if eff.Notes && !req.SkipNoteDigest {
		if _, derr := m.digestNotesLocked(ctx, DigestModeRecent); derr != nil {
			log.Printf("[planner] 笔记增量消化警告（不阻塞今日规划）: %v", derr)
		}
	}

	pctx := m.CollectPlannerContext(now, planDate, cfg, req.SourcesOverride)

	var generated DailyPlan
	if m.aiConfigured() {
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

	if !req.ReplaceAdopted {
		if old, err := m.st.GetDailyPlanByDate(planDate); err == nil {
			var kept []DailyPlanItem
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
				combined := append([]DailyPlanItem{}, kept...)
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
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: "生成今日规划"})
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
		GoalID      string   `json:"goal_id"`
		SourceKind  string   `json:"source_kind"`
		SourceID    string   `json:"source_id"`
		SourceIDs   []string `json:"source_ids"`
	} `json:"items"`
	GoalSuggestions []struct {
		Kind        string `json:"kind"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Horizon     string `json:"horizon"`
		ParentID    string `json:"parent_id"`
		Reason      string `json:"reason"`
	} `json:"goal_suggestions"`
}

func (m *Module) generateDailyPlanWithAI(ctx context.Context, pctx *PlannerContext, focusHint string) (DailyPlan, error) {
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
      "source_kind": "todo | project_task | goal_new | practice | codelab | collect | rss | note | weekly",
      "source_id": "引用了上方已列出的具体条目时填写其准确 ID，否则留空",
      "source_ids": ["若同一行动包含多个具体条目（例如一次刷多道题、读多篇文章），请把所有准确 ID 依次填入此数组，否则省略或为空数组"]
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

	res, err := m.completeLLM(ctx, ai.Request{
		System:    "你是冷静、克制、极度务实的个人日程与目标规划教练。帮助用户在迷茫时一眼看清今天最重要的 3~5 件事，始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 12000,
	})
	if err != nil {
		return DailyPlan{}, err
	}

	raw := extractJSON(res.Text)
	var parsed aiDailyPlanJSON
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return DailyPlan{}, fmt.Errorf("解析今日规划 JSON 失败: %w", err)
	}

	plan := DailyPlan{
		PlanDate:        pctx.PlanDate,
		Status:          "draft",
		Summary:         truncateStr(parsed.Summary, 300),
		FocusNote:       truncateStr(parsed.FocusNote, 200),
		Items:           make([]DailyPlanItem, 0, len(parsed.Items)),
		GoalSuggestions: make([]GoalSuggestion, 0, len(parsed.GoalSuggestions)),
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
		goalID := strings.TrimSpace(rawItem.GoalID)
		if _, ok := pctx.ValidGoalIDs[goalID]; !ok {
			goalID = ""
		}
		srcKind, srcID, targets := sanitizeSourceTargets(pctx, rawItem.SourceKind, rawItem.SourceID, rawItem.SourceIDs, title, rawItem.Description)
		if srcKind == "todo" && goalID == "" {
			goalID = pctx.ValidTodoIDs[srcID].GoalID
		}

		isTop := rawItem.IsTop && !topSet
		if isTop {
			topSet = true
		}
		plan.Items = append(plan.Items, DailyPlanItem{
			ID:          uuid.NewString(),
			Title:       truncateStr(title, 180),
			Description: truncateStr(rawItem.Description, 400),
			IsTop:       isTop,
			EstMinutes:  est,
			Reason:      truncateStr(rawItem.Reason, 180),
			GoalID:      goalID,
			SourceKind:  srcKind,
			SourceID:    srcID,
			Targets:     targets,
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
		plan.GoalSuggestions = append(plan.GoalSuggestions, GoalSuggestion{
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

func (m *Module) generateRuleFallbackPlan(pctx *PlannerContext) DailyPlan {
	type scored struct {
		score int
		item  DailyPlanItem
	}
	var cands []scored
	loc := pctx.Now.Location()
	dayEnd := time.Date(pctx.Now.Year(), pctx.Now.Month(), pctx.Now.Day()+1, 0, 0, 0, 0, loc)

	for _, t := range pctx.OpenTodos {
		sc := 20 + t.Priority*12
		reason := "已有个人待办"
		if IsTodoOverdue(&t, pctx.Now, loc) {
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
			item: DailyPlanItem{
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

	for _, pt := range pctx.ProjectTasks {
		sc := 18 + pt.Priority*12
		reason := fmt.Sprintf("项目「%s」任务", pt.ProjectName)
		if pt.Status == "doing" {
			sc += 20
			reason = fmt.Sprintf("项目「%s」进行中任务", pt.ProjectName)
		}
		cands = append(cands, scored{
			score: sc,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      fmt.Sprintf("[%s] %s", pt.ProjectName, pt.Title),
				EstMinutes: 45,
				Reason:     reason,
				SourceKind: "project_task",
				SourceID:   pt.ID,
				Targets:    []PlanTarget{{Kind: "project_task", ID: pt.ID, Label: pt.Title, Meta: pt.ProjectID}},
			},
		})
	}

	goalHasOpenTodo := map[string]bool{}
	for _, t := range pctx.OpenTodos {
		if t.GoalID != "" {
			goalHasOpenTodo[t.GoalID] = true
		}
	}
	var suggestions []GoalSuggestion
	for _, g := range pctx.Goals {
		if g.StalledDays >= 7 && len(suggestions) < 2 {
			suggestions = append(suggestions, GoalSuggestion{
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
				item: DailyPlanItem{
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

	if len(pctx.PracticeProblems) > 0 {
		take := minInt(len(pctx.PracticeProblems), 2)
		picked := pctx.PracticeProblems[:take]
		names := make([]string, 0, take)
		targets := make([]PlanTarget, 0, take)
		for _, p := range picked {
			lbl := p.Title
			if lbl == "" {
				lbl = p.Slug
			}
			names = append(names, lbl)
			targets = append(targets, PlanTarget{Kind: "practice", ID: p.Slug, Label: lbl, Meta: p.Difficulty})
		}
		title := "刷题：" + strings.Join(names, "、")
		if take > 1 {
			title = fmt.Sprintf("完成今日 %d 道算法题：%s", take, strings.Join(names, "、"))
		}
		cands = append(cands, scored{
			score: 25,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      title,
				EstMinutes: 25 * take,
				Reason:     "推进今日算法练习与到期复盘",
				SourceKind: "practice",
				SourceID:   picked[0].Slug,
				Targets:    targets,
			},
		})
	}
	if pctx.PracticeCardsDue > 0 {
		cands = append(cands, scored{
			score: 24,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      fmt.Sprintf("复习学习记忆卡片（%d 张待复习）", pctx.PracticeCardsDue),
				EstMinutes: 15,
				Reason:     "保持艾宾浩斯复习节奏",
				SourceKind: "practice",
			},
		})
	}
	for i, step := range pctx.WeeklyNextSteps {
		if i >= 2 {
			break
		}
		var wt []PlanTarget
		if pctx.WeeklyNoteID != "" {
			wt = []PlanTarget{{Kind: "weekly", ID: pctx.WeeklyNoteID, Label: "最近周报"}}
		}
		cands = append(cands, scored{
			score: 22 - i,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      step,
				EstMinutes: 25,
				Reason:     "来自上周周报的待办延续",
				SourceKind: "weekly",
				SourceID:   pctx.WeeklyNoteID,
				Targets:    wt,
			},
		})
	}
	if len(pctx.CodelabItems) > 0 {
		c := pctx.CodelabItems[0]
		title := fmt.Sprintf("继续精读代码仓库「%s」", c.RepoName)
		if c.NextStep != "" {
			title = fmt.Sprintf("代码精读「%s」：%s", c.RepoName, c.NextStep)
		}
		cands = append(cands, scored{
			score: 18,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      title,
				EstMinutes: 30,
				Reason:     "推进进行中的代码学习路线",
				SourceKind: "codelab",
				SourceID:   c.RepoID,
				Targets:    []PlanTarget{{Kind: "codelab", ID: c.RepoID, Label: c.RepoName}},
			},
		})
	}
	if len(pctx.CollectItems) > 0 {
		col := pctx.CollectItems[0]
		cands = append(cands, scored{
			score: 15,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      "回顾收藏：" + col.Title,
				EstMinutes: 15,
				Reason:     "消化近期收藏的资料",
				SourceKind: "collect",
				SourceID:   col.ID,
				Targets:    []PlanTarget{{Kind: "collect", ID: col.ID, Label: col.Title}},
			},
		})
	}
	if len(pctx.RSSItems) > 0 {
		a := pctx.RSSItems[0]
		cands = append(cands, scored{
			score: 14,
			item: DailyPlanItem{
				ID:         uuid.NewString(),
				Title:      "阅读星标文章：" + a.Title,
				EstMinutes: 20,
				Reason:     "消化近期收藏的阅读内容",
				SourceKind: "rss",
				SourceID:   a.ID,
				Targets:    []PlanTarget{{Kind: "rss", ID: a.ID, Label: a.Title}},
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
	items := make([]DailyPlanItem, 0, limit)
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
		summary = "当前启用数据源中暂无待处理任务，可以先新增 1 个近期目标或录入新待办。"
	}
	return DailyPlan{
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

// PlanAdoptTodoID 为采纳每日计划建议派生的确定性待办 ID（A7 幂等与跨端收敛）。
// 相同计划 ID、建议项 ID、来源类型与来源 ID 在双端并发采纳或重试时始终收敛为同一待办。
func PlanAdoptTodoID(planID, itemID, sourceKind, sourceID string) string {
	return syncUUID5("plan-adopt", planID, itemID, sourceKind, sourceID)
}

// PlanScheduleEventID 为每日计划项排入时间轴派生的确定性日程事件 ID（A7 幂等保护）。
func PlanScheduleEventID(planID, itemID string) string {
	return syncUUID5("plan-schedule", planID, itemID)
}

// ErrNoFreeSlot 表示当天规划窗口内无满足时长要求的连续空档（A3 修复，禁止越界跨午夜排程）。
var ErrNoFreeSlot = errors.New("今天没有足够的连续空档，可查看明日、手动选择时段或保持未安排")

func (m *Module) AdoptPlanItems(planDate string, itemIDs []string, adoptAll bool) (*DailyPlan, error) {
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
	_ = dayStart

	wanted := map[string]bool{}
	for _, id := range itemIDs {
		wanted[id] = true
	}

	changedTodos := false
	enrichedView := m.EnrichDailyPlan(plan)
	viewTargetsByItem := map[string][]PlanTarget{}
	for _, iv := range enrichedView.Items {
		var pts []PlanTarget
		for _, tv := range iv.Targets {
			if tv.Kind == "todo" {
				continue
			}
			pts = append(pts, tv.PlanTarget)
		}
		if len(pts) > 0 {
			viewTargetsByItem[iv.ID] = normalizePlanTargets(pts)
		}
	}

	for i := range plan.Items {
		it := &plan.Items[i]
		if it.Dismissed || it.Adopted {
			continue
		}
		if !adoptAll && !wanted[it.ID] {
			continue
		}
		itemTargets := viewTargetsByItem[it.ID]
		if len(itemTargets) == 0 {
			itemTargets = normalizePlanTargets(it.Targets)
		}
		switch it.SourceKind {
		case "todo":
			if it.SourceID != "" {
				if td, err := m.st.GetScheduleTodo(it.SourceID); err == nil {
					needUpdate := false
					// Q7 / A9: 加入今日计划不篡改原待办的截止时间（原无截止则保持为空）。
					if td.GoalID == "" && it.GoalID != "" {
						td.GoalID = it.GoalID
						needUpdate = true
					}
					if len(itemTargets) > 0 {
						mergedTargets := normalizePlanTargets(append(append([]PlanTarget{}, td.Targets...), itemTargets...))
						if len(mergedTargets) != len(td.Targets) {
							td.Targets = mergedTargets
							needUpdate = true
						}
					}
					if needUpdate {
						if _, uerr := m.st.UpdateScheduleTodo(td.ID, *td); uerr != nil {
							return nil, uerr
						}
						changedTodos = true
					}
					it.TodoID = td.ID
					it.Adopted = true
					continue
				}
			}
			fallthrough
		case "goal_new", "practice", "codelab", "collect", "rss", "note", "weekly":
			prio := TodoPriorityMedium
			if it.IsTop {
				prio = TodoPriorityHigh
			}
			desc := strings.TrimSpace(it.Description)
			if it.Reason != "" {
				if desc != "" {
					desc += "\n\n"
				}
				desc += "规划理由：" + it.Reason
			}
			noteID := ""
			projectID := ""
			if (it.SourceKind == "note" || it.SourceKind == "weekly") && it.SourceID != "" {
				noteID = it.SourceID
			}
			var todoTargets []PlanTarget
			for _, tg := range itemTargets {
				if noteID == "" && (tg.Kind == "note" || tg.Kind == "weekly") {
					noteID = tg.ID
				}
				if projectID == "" && tg.Kind == "project" {
					projectID = tg.ID
				}
				if tg.Kind != "todo" {
					todoTargets = append(todoTargets, tg)
				}
			}
			// A7: 确定性待办 ID，重试与双端并发采纳同一建议收敛到同一待办；不伪造截止时间。
			detID := PlanAdoptTodoID(plan.ID, it.ID, it.SourceKind, it.SourceID)
			created, err := m.st.CreateScheduleTodo(ScheduleTodo{
				ID:          detID,
				Title:       it.Title,
				Description: desc,
				Priority:    prio,
				AllDay:      true,
				NoteID:      noteID,
				ProjectID:   projectID,
				GoalID:      it.GoalID,
				Targets:     normalizePlanTargets(todoTargets),
			})
			if err != nil {
				return nil, err
			}
			it.TodoID = created.ID
			it.Adopted = true
			changedTodos = true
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
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: "采纳今日规划任务"})
		if changedTodos {
			m.Events.Publish(events.Event{Type: EventTypeTodosChanged, Source: m.ID(), Summary: "采纳生成今日待办"})
		}
	}
	return saved, nil
}

func (m *Module) DismissPlanItem(planDate, itemID, suggestionID string) (*DailyPlan, error) {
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
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: "更新今日规划"})
	}
	return saved, nil
}

func (m *Module) AcceptGoalSuggestion(planDate, suggestionID string) (*Goal, *DailyPlan, error) {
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
		return nil, nil, ErrNotFound
	}
	sugg := &plan.GoalSuggestions[idx]
	if sugg.Status == "accepted" {
		return nil, plan, nil
	}
	horizon := sugg.Horizon
	if horizon == "" {
		if sugg.ParentID != "" {
			horizon = GoalHorizonShort
		} else {
			horizon = GoalHorizonQuarterly
		}
	}
	parentID := ""
	if sugg.Kind == "new_milestone" {
		parentID = sugg.ParentID
	}
	created, err := m.st.CreateGoal(Goal{
		ParentID:    parentID,
		Title:       sugg.Title,
		Description: sugg.Description,
		Horizon:     horizon,
		Status:      GoalStatusActive,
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
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: "采纳建议目标"})
	}
	return created, saved, nil
}

func (m *Module) SchedulePlanItemToCalendar(planDate, itemID string, startAt, endAt *time.Time) (*ScheduleEvent, *DailyPlan, error) {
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
		return nil, nil, ErrNotFound
	}
	it := &plan.Items[idx]
	if it.EventID != "" {
		if existing, gerr := m.st.GetScheduleEvent(it.EventID); gerr == nil {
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
		var serr error
		start, end, serr = m.findNextFreeSlot(plan.PlanDate, est, loc)
		if serr != nil {
			return nil, nil, serr
		}
	}

	// A7: 使用确定性事件 ID 并在同一 SQLite 事务内写入事件与更新每日计划，杜绝孤立事件或重复写入。
	evID := PlanScheduleEventID(plan.ID, it.ID)
	nowUTC := m.now().UTC()
	ev := ScheduleEvent{
		ID:            evID,
		Title:         it.Title,
		Description:   it.Description,
		StartAt:       start.UTC(),
		EndAt:         end.UTC(),
		AllDay:        false,
		RemindMinutes: 5,
		Repeat:        RepeatNone,
		RepeatInterval: 1,
		CreatedAt:     nowUTC,
		UpdatedAt:     nowUTC,
	}
	if err := m.st.validateEvent(&ev, nil); err != nil {
		return nil, nil, err
	}
	it.EventID = ev.ID
	plan.UpdatedAt = nowUTC

	tx, err := m.st.db().Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := syncUpsertScheduleEventExec(tx, ev); err != nil {
		return nil, nil, err
	}
	if err := syncUpsertDailyPlanExec(tx, *plan); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	m.st.recordSync(SyncModSchedule, "event", ev.ID, false)
	m.st.recordSync(SyncModSchedule, "daily_plan", plan.ID, false)

	savedEv, err := m.st.GetScheduleEvent(ev.ID)
	if err != nil {
		return nil, nil, err
	}
	savedPlan, err := m.st.GetDailyPlan(plan.ID)
	if err != nil {
		return savedEv, nil, err
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypeScheduleChanged, Source: m.ID(), Summary: "已排入今日时间轴"})
	}
	return savedEv, savedPlan, nil
}

// findNextFreeSlot 在规划日允许窗口内查找首个长度 >= minutes 且不越界、不跨午夜的连续空档（A3 修复）。
// 读取日程失败时显式返回错误，禁止在忙闲数据缺失时盲目写入。
func (m *Module) findNextFreeSlot(planDate string, minutes int, loc *time.Location) (time.Time, time.Time, error) {
	if minutes <= 0 {
		minutes = 30
	}
	dayStart, err := time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		now := m.now().In(loc)
		dayStart = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	}
	dayEnd := dayStart.AddDate(0, 0, 1)
	now := m.now().In(loc)
	if !dayEnd.After(now) {
		return time.Time{}, time.Time{}, ErrNoFreeSlot
	}

	windowStart := dayStart.Add(9 * time.Hour)
	windowEnd := dayStart.Add(22 * time.Hour)
	if windowEnd.After(dayEnd) {
		windowEnd = dayEnd
	}
	cursor := windowStart
	if now.After(cursor) && now.Before(dayEnd) {
		rem := (15 - now.Minute()%15) % 15
		if rem == 0 {
			rem = 15
		}
		cursor = now.Truncate(time.Minute).Add(time.Duration(rem) * time.Minute)
	}
	dur := time.Duration(minutes) * time.Minute
	if cursor.Add(dur).After(windowEnd) || cursor.Add(dur).After(dayEnd) {
		return time.Time{}, time.Time{}, ErrNoFreeSlot
	}

	evs, err := m.st.ListScheduleEvents()
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("读取日程忙闲失败，已暂停自动排程: %w", err)
	}
	type interval struct{ start, end time.Time }
	var rawBusy []interval
	for i := range evs {
		evDur := evs[i].EndAt.Sub(evs[i].StartAt)
		for _, st := range Overlapping(&evs[i], dayStart, dayEnd, loc) {
			if evs[i].AllDay {
				continue
			}
			en := st.Add(evDur)
			if st.Before(dayStart) {
				st = dayStart
			}
			if en.After(dayEnd) {
				en = dayEnd
			}
			if en.After(st) {
				rawBusy = append(rawBusy, interval{start: st, end: en})
			}
		}
	}
	sort.Slice(rawBusy, func(i, j int) bool { return rawBusy[i].start.Before(rawBusy[j].start) })
	var merged []interval
	for _, b := range rawBusy {
		if len(merged) == 0 || b.start.After(merged[len(merged)-1].end) {
			merged = append(merged, b)
		} else if b.end.After(merged[len(merged)-1].end) {
			merged[len(merged)-1].end = b.end
		}
	}

	for _, b := range merged {
		if !b.end.After(cursor) {
			continue
		}
		if !cursor.Add(dur).After(b.start) {
			if !cursor.Add(dur).After(windowEnd) && !cursor.Add(dur).After(dayEnd) {
				return cursor, cursor.Add(dur), nil
			}
			return time.Time{}, time.Time{}, ErrNoFreeSlot
		}
		if b.end.After(cursor) {
			cursor = b.end
		}
		if cursor.Add(dur).After(windowEnd) || cursor.Add(dur).After(dayEnd) {
			return time.Time{}, time.Time{}, ErrNoFreeSlot
		}
	}
	if cursor.Add(dur).After(windowEnd) || cursor.Add(dur).After(dayEnd) {
		return time.Time{}, time.Time{}, ErrNoFreeSlot
	}
	return cursor, cursor.Add(dur), nil
}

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

	var todayItems []DailyPlanItem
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

	if m.aiConfigured() {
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

func (m *Module) whatNowWithAI(ctx context.Context, pctx *PlannerContext, todayItems []DailyPlanItem, mins int, energy, moodNote string) (WhatNowResponse, error) {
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
    "source_kind": "todo | project_task | goal_new | practice | codelab | collect | rss | note | weekly",
    "source_id": "真实条目 ID 或空",
    "source_ids": ["涉及多个具体条目（如多道题目）时填写全部准确 ID 数组，否则省略"],
    "todo_id": "若对应已有待办填其 todo_id，否则留空"
  },
  "alternatives": []
}
`)

	res, err := m.completeLLM(ctx, ai.Request{
		System:    "你是用户的即时行动教练，专门帮用户在发呆/卡壳时 10 秒内找到最合适当下时间与精力的下一步行动。始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	})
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
		var targets []PlanTarget
		opt.SourceKind, opt.SourceID, targets = sanitizeSourceTargets(pctx, opt.SourceKind, opt.SourceID, opt.SourceIDs, opt.Title, opt.FirstStep)
		opt.SourceIDs = nil
		if len(targets) > 0 {
			opt.Targets = make([]PlanTargetView, len(targets))
			for i, tg := range targets {
				opt.Targets[i] = PlanTargetView{PlanTarget: tg}
			}
		}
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
	resp := WhatNowResponse{
		Primary:      parsed.Primary,
		Alternatives: alts,
		SourcesUsed:  pctx.SourcesUsed,
		Model:        res.Model,
		GeneratedAt:  m.now().UTC(),
	}
	m.enrichWhatNowTargets(&resp)
	return resp, nil
}

func (m *Module) whatNowFallback(pctx *PlannerContext, todayItems []DailyPlanItem, mins int, energy string) WhatNowResponse {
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
		for _, tg := range it.Targets {
			opt.Targets = append(opt.Targets, PlanTargetView{PlanTarget: tg})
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
				FirstStep:  fmt.Sprintf("设定一个 %d 分钟专注计时器立即开始。", minInt(it.EstMinutes, mins)),
				EstMinutes: minInt(maxInt(it.EstMinutes, 15), mins),
				Reason:     it.Reason,
				GoalID:     it.GoalID,
				SourceKind: it.SourceKind,
				SourceID:   it.SourceID,
				TodoID:     it.SourceID,
			}
			for _, tg := range it.Targets {
				opt.Targets = append(opt.Targets, PlanTargetView{PlanTarget: tg})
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
	m.enrichWhatNowTargets(&resp)
	return resp
}

func (m *Module) BreakdownGoal(ctx context.Context, goalID, mode string) (BreakdownResult, error) {
	goal, err := m.st.GetGoal(goalID)
	if err != nil {
		return BreakdownResult{}, err
	}
	if mode != "milestones" && mode != "todos" {
		mode = "both"
	}
	if goal.ParentID != "" {
		mode = "todos"
	}

	if !m.aiConfigured() {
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
				{Title: fmt.Sprintf("第一阶段：跑通《%s》最小闭环", goal.Title), Horizon: GoalHorizonMonthly},
			}
		}
		return out, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "目标标题：%s\n周期：%s\n描述：%s\n", goal.Title, goal.Horizon, goal.Description)
	if goal.TargetDate != nil {
		fmt.Fprintf(&b, "截止日期：%s\n", goal.TargetDate.Format("2006-01-02"))
	}
	fmt.Fprintf(&b, `
请把该目标拆解为具体可执行的步骤（拆解模式：%s）。
严格输出纯 JSON：
{
  "milestones": [{"title":"阶段目标标题","description":"验收标准","horizon":"monthly|weekly|short"}],
  "todos": [{"title":"具体可执行待办","description":"简要做法","priority":2,"est_minutes":30}]
}
`, mode)

	aiRes, err := m.completeLLM(ctx, ai.Request{
		System:    "你是目标拆解专家，擅长把宏大目标拆成低阻力、可验证的短期里程碑和具体待办。始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	})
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

func sanitizeSourceRef(pctx *PlannerContext, kind, id string) (string, string) {
	k, resolvedID, _ := sanitizeSourceTargets(pctx, kind, id, nil, "", "")
	return k, resolvedID
}

func uniqueSourceKind(kind string) bool {
	switch kind {
	case "todo", "project_task", "practice", "collect", "rss", "note":
		return true
	}
	return false
}
