package schedule

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func readPlannerJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := json.NewDecoder(r.Body).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (m *Module) mountPlanner(r chi.Router) {
	// Goals
	r.Get("/schedule/goals", m.handleListGoals)
	r.Post("/schedule/goals", m.handleCreateGoal)
	r.Get("/schedule/goals/{id}", m.handleGetGoal)
	r.Put("/schedule/goals/{id}", m.handleUpdateGoal)
	r.Patch("/schedule/goals/{id}", m.handleUpdateGoal)
	r.Delete("/schedule/goals/{id}", m.handleDeleteGoal)
	r.Post("/schedule/goals/{id}/breakdown", m.handleBreakdownGoal)
	r.Post("/schedule/goals/{id}/breakdown/apply", m.handleApplyGoalBreakdown)

	// Daily Plans & What-Now
	r.Get("/schedule/planner/plans", m.handleListDailyPlans)
	r.Get("/schedule/planner/plans/{date}", m.handleGetDailyPlan)
	r.Post("/schedule/planner/generate", m.handleGenerateDailyPlan)
	r.Post("/schedule/planner/plans/{date}/adopt", m.handleAdoptPlanItems)
	r.Post("/schedule/planner/plans/{date}/dismiss", m.handleDismissPlanItem)
	r.Post("/schedule/planner/plans/{date}/accept-goal-suggestion", m.handleAcceptGoalSuggestion)
	r.Post("/schedule/planner/plans/{date}/schedule-item", m.handleSchedulePlanItem)
	r.Post("/schedule/planner/what-now", m.handleWhatNow)

	// Settings & Incremental Note Memory
	r.Get("/schedule/planner/settings", m.handleGetPlannerSettings)
	r.Put("/schedule/planner/settings", m.handleSavePlannerSettings)
	r.Get("/schedule/planner/memory", m.handleGetPlannerMemory)
	r.Put("/schedule/planner/memory/profile", m.handleSavePlannerProfile)
	r.Post("/schedule/planner/memory/digest", m.handleRunNoteDigest)
	r.Post("/schedule/planner/memory/rebuild-profile", m.handleRebuildPlannerProfile)
}

func (m *Module) plannerChanged(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: summary})
	}
}

// ---------------------------------------------------------------- Goals HTTP

func (m *Module) handleListGoals(w http.ResponseWriter, r *http.Request) {
	goals, err := m.st.ListGoals()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"goals": goals})
}

func (m *Module) handleGetGoal(w http.ResponseWriter, r *http.Request) {
	g, err := m.st.GetGoal(chi.URLParam(r, "id"))
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	todos, _ := m.st.ListScheduleTodos(store.TodoFilter{View: "all", GoalID: g.ID, IncludeDone: true, Now: m.now(), Loc: m.Loc})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"goal": g, "todos": todos})
}

func (m *Module) handleCreateGoal(w http.ResponseWriter, r *http.Request) {
	var in store.Goal
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	g, err := m.st.CreateGoal(in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.plannerChanged("新建目标：" + g.Title)
	httpx.WriteJSON(w, http.StatusOK, g)
}

func (m *Module) handleUpdateGoal(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	old, err := m.st.GetGoal(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	// Pre-populate from existing goal so PATCH works seamlessly alongside PUT.
	in := *old
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	g, err := m.st.UpdateGoal(id, in)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.plannerChanged("更新目标：" + g.Title)
	httpx.WriteJSON(w, http.StatusOK, g)
}

func (m *Module) handleDeleteGoal(w http.ResponseWriter, r *http.Request) {
	cascade := r.URL.Query().Get("cascade") == "1" || r.URL.Query().Get("cascade") == "true"
	if err := m.st.DeleteGoal(chi.URLParam(r, "id"), cascade); err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	m.plannerChanged("删除目标")
	m.todosChanged("更新待办目标关联")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleBreakdownGoal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"` // milestones | todos | both
	}
	_ = readPlannerJSON(r, &in)
	res, err := m.BreakdownGoal(r.Context(), chi.URLParam(r, "id"), in.Mode)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleApplyGoalBreakdown(w http.ResponseWriter, r *http.Request) {
	goalID := chi.URLParam(r, "id")
	goal, err := m.st.GetGoal(goalID)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	var in struct {
		Milestones []BreakdownMilestone `json:"milestones"`
		Todos      []BreakdownTodo      `json:"todos"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	createdGoals := []*store.Goal{}
	if goal.ParentID == "" {
		for _, ms := range in.Milestones {
			if strings.TrimSpace(ms.Title) == "" {
				continue
			}
			horizon := ms.Horizon
			if horizon == "" {
				horizon = store.GoalHorizonShort
			}
			cg, err := m.st.CreateGoal(store.Goal{
				ParentID:    goal.ID,
				Title:       ms.Title,
				Description: ms.Description,
				Horizon:     horizon,
				Status:      store.GoalStatusActive,
				Priority:    goal.Priority,
				Color:       goal.Color,
			})
			if err == nil {
				createdGoals = append(createdGoals, cg)
			}
		}
	}
	createdTodos := []*store.ScheduleTodo{}
	for _, td := range in.Todos {
		if strings.TrimSpace(td.Title) == "" {
			continue
		}
		ct, err := m.st.CreateScheduleTodo(store.ScheduleTodo{
			Title:       td.Title,
			Description: td.Description,
			Priority:    td.Priority,
			GoalID:      goal.ID,
			AllDay:      true,
		})
		if err == nil {
			createdTodos = append(createdTodos, ct)
		}
	}
	m.plannerChanged("已采纳目标拆解")
	if len(createdTodos) > 0 {
		m.todosChanged("已采纳目标拆解待办")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"milestones": createdGoals,
		"todos":      createdTodos,
	})
}

// ---------------------------------------------------------------- Daily Plans & What-Now HTTP

func (m *Module) handleListDailyPlans(w http.ResponseWriter, r *http.Request) {
	limit := 14
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 90 {
			limit = n
		}
	}
	plans, err := m.st.ListDailyPlans(limit)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]DailyPlanView, 0, len(plans))
	for i := range plans {
		out = append(out, m.EnrichDailyPlan(&plans[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plans": out})
}

func (m *Module) handleGetDailyPlan(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" || date == "" {
		date = m.localDateString(m.now())
	}
	p, err := m.st.GetDailyPlanByDate(date)
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": nil, "date": date})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": m.EnrichDailyPlan(p), "date": date})
}

func (m *Module) handleGenerateDailyPlan(w http.ResponseWriter, r *http.Request) {
	var req GeneratePlanRequest
	_ = readPlannerJSON(r, &req)
	p, err := m.GenerateDailyPlan(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": m.EnrichDailyPlan(p)})
}

func (m *Module) handleAdoptPlanItems(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		ItemIDs  []string `json:"item_ids"`
		AdoptAll bool     `json:"adopt_all"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := m.AdoptPlanItems(date, in.ItemIDs, in.AdoptAll)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": m.EnrichDailyPlan(p)})
}

func (m *Module) handleDismissPlanItem(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		ItemID       string `json:"item_id"`
		SuggestionID string `json:"suggestion_id"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := m.DismissPlanItem(date, in.ItemID, in.SuggestionID)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plan": m.EnrichDailyPlan(p)})
}

func (m *Module) handleAcceptGoalSuggestion(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		SuggestionID string `json:"suggestion_id"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	g, p, err := m.AcceptGoalSuggestion(date, in.SuggestionID)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"goal": g, "plan": m.EnrichDailyPlan(p)})
}

func (m *Module) handleSchedulePlanItem(w http.ResponseWriter, r *http.Request) {
	date := chi.URLParam(r, "date")
	if date == "today" {
		date = m.localDateString(m.now())
	}
	var in struct {
		ItemID  string     `json:"item_id"`
		StartAt *time.Time `json:"start_at,omitempty"`
		EndAt   *time.Time `json:"end_at,omitempty"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ev, p, err := m.SchedulePlanItemToCalendar(date, in.ItemID, in.StartAt, in.EndAt)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"event": ev, "plan": m.EnrichDailyPlan(p)})
}

func (m *Module) handleWhatNow(w http.ResponseWriter, r *http.Request) {
	var req WhatNowRequest
	_ = readPlannerJSON(r, &req)
	resp, err := m.WhatNow(r.Context(), req)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------- Settings & Memory HTTP

func (m *Module) handleGetPlannerSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := m.st.GetPlannerSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	// Never echo secret password back to browser!
	cfg.NoteUnlockPassword = ""
	loc, _ := m.st.GetPlannerLocal()
	enabledFeatures := map[string]bool{
		"goals":           true,
		"schedule_events": true,
		"todos":           true,
		"projects":        m.isFeatureEnabled("projects"),
		"notes":           m.isFeatureEnabled("notes"),
		"weekly_review":   true,
		"practice":        m.isFeatureEnabled("practice"),
		"codelab":         m.isFeatureEnabled("codelab"),
		"collect":         m.isFeatureEnabled("collect"),
		"rss":             m.isFeatureEnabled("rss"),
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"settings":         cfg,
		"local":            loc,
		"ai_configured":    m.AI != nil && m.AI.Configured(),
		"enabled_features": enabledFeatures,
	})
}

func (m *Module) handleSavePlannerSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Settings            store.PlannerSettings `json:"settings"`
		ClearNotePassword   bool                  `json:"clear_note_password"`
		AutoGenOnThisDevice *bool                 `json:"auto_gen_on_this_device,omitempty"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := m.st.SavePlannerSettings(in.Settings, in.ClearNotePassword)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	saved.NoteUnlockPassword = ""
	loc, _ := m.st.GetPlannerLocal()
	if in.AutoGenOnThisDevice != nil {
		loc.AutoGenOnThisDevice = *in.AutoGenOnThisDevice
		_ = m.st.SavePlannerLocal(loc)
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypePreferencesChanged, Source: m.ID(), Summary: "更新每日规划设置"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"settings": saved, "local": loc})
}

func (m *Module) handleGetPlannerMemory(w http.ResponseWriter, r *http.Request) {
	st, err := m.GetMemoryStatus()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (m *Module) handleSavePlannerProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Content string `json:"content"`
	}
	if err := readPlannerJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	prof, _ := m.st.GetAIUserProfile()
	prof.Content = truncateStr(in.Content, 3000)
	prof.NeedsRebuild = false
	prof.UpdatedAt = m.now().UTC()
	if err := m.st.SaveAIUserProfile(prof); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypePreferencesChanged, Source: m.ID(), Summary: "手动更新个人日常画像"})
	}
	httpx.WriteJSON(w, http.StatusOK, prof)
}

func (m *Module) handleRunNoteDigest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"` // recent | backfill
	}
	_ = readPlannerJSON(r, &in)
	res, err := m.DigestNotes(r.Context(), in.Mode)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	status, _ := m.GetMemoryStatus()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"result": res, "memory": status})
}

func (m *Module) handleRebuildPlannerProfile(w http.ResponseWriter, r *http.Request) {
	prof, err := m.RebuildUserProfile(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prof)
}
