package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/modules/schedule"
	wbevents "github.com/tp-life/dashbord/pkg/workbench/events"
)

// ---------------------------------------------------------------- HTTP

func (m *Module) mountPlan(r chi.Router) {
	r.Get("/projects-hub/tasks", m.handleListAllTasks)
	r.Get("/projects-hub/milestones", m.handleListAllMilestones)
	r.Get("/projects-hub/{id}/plan", m.handlePlan)
	r.Post("/projects-hub/{id}/milestones", m.handleCreateMilestone)
	r.Put("/projects-hub/milestones/{mid}", m.handleUpdateMilestone)
	r.Delete("/projects-hub/milestones/{mid}", m.handleDeleteMilestone)
	r.Post("/projects-hub/{id}/tasks", m.handleCreateTask)
	r.Post("/projects-hub/{id}/tasks/move", m.handleMoveTasks)
	r.Put("/projects-hub/tasks/{tid}", m.handleUpdateTask)
	r.Delete("/projects-hub/tasks/{tid}", m.handleDeleteTask)
}

func storeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("记录不存在"))
		return
	}
	writeErr(w, http.StatusBadRequest, err)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return false
	}
	return true
}

// AggregatedTask is a project task enriched with project and milestone titles for cross-project views.
type AggregatedTask struct {
	store.Task
	ProjectName    string `json:"project_name"`
	MilestoneTitle string `json:"milestone_title,omitempty"`
}

func (m *Module) handleListAllTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status == "" {
		status = "open"
	}
	f := store.TaskFilter{ProjectID: q.Get("project_id")}
	switch status {
	case "open":
		f.Open = true
	case "done":
		f.DoneOnly = true
	case "all":
	default:
		writeErr(w, http.StatusBadRequest, errors.New("无效的 status 参数，支持 open | done | all"))
		return
	}
	tasks, err := m.st.ListTasks(f)
	if err != nil {
		storeErr(w, err)
		return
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
	includeArchived := q.Get("include_archived") == "1" || f.ProjectID != ""
	priorityFilter := -1
	if ps := strings.TrimSpace(q.Get("priority")); ps != "" {
		if pv, perr := strconv.Atoi(ps); perr == nil && pv >= 0 && pv <= 3 {
			priorityFilter = pv
		}
	}
	overdueOnly := q.Get("overdue") == "1"
	msFilter := strings.TrimSpace(q.Get("milestone_id"))
	kw := strings.ToLower(strings.TrimSpace(q.Get("q")))
	now := time.Now()

	out := make([]AggregatedTask, 0, len(tasks))
	for _, t := range tasks {
		if !includeArchived && archived[t.ProjectID] {
			continue
		}
		if priorityFilter >= 0 && t.Priority != priorityFilter {
			continue
		}
		if msFilter != "" && t.MilestoneID != msFilter {
			continue
		}
		if overdueOnly {
			if t.Status == store.TaskDone || t.DueAt == nil {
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
				!strings.Contains(strings.ToLower(t.Description), kw) &&
				!strings.Contains(strings.ToLower(pNames[t.ProjectID]), kw) {
				continue
			}
		}
		out = append(out, AggregatedTask{
			Task:           t,
			ProjectName:    pNames[t.ProjectID],
			MilestoneTitle: mNames[t.MilestoneID],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

// AggregatedMilestone is a milestone enriched with project name and task completion counts.
type AggregatedMilestone struct {
	store.Milestone
	ProjectName string `json:"project_name"`
	TotalTasks  int    `json:"total_tasks"`
	DoneTasks   int    `json:"done_tasks"`
	Overdue     bool   `json:"overdue"`
}

func (m *Module) handleListAllMilestones(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	includeDone := q.Get("include_done") == "1"
	includeArchived := q.Get("include_archived") == "1"
	projectID := strings.TrimSpace(q.Get("project_id"))

	ms, err := m.st.ListMilestones(projectID)
	if err != nil {
		storeErr(w, err)
		return
	}
	pNames := map[string]string{}
	archived := map[string]bool{}
	if ps, err := m.st.ListProjects(); err == nil {
		for _, p := range ps {
			pNames[p.ID] = p.Name
			archived[p.ID] = p.Archived
		}
	}
	allTasks, _ := m.st.ListTasks(store.TaskFilter{ProjectID: projectID})
	totalByMS := map[string]int{}
	doneByMS := map[string]int{}
	for _, t := range allTasks {
		if t.MilestoneID == "" {
			continue
		}
		totalByMS[t.MilestoneID]++
		if t.Status == store.TaskDone {
			doneByMS[t.MilestoneID]++
		}
	}
	now := time.Now()
	out := make([]AggregatedMilestone, 0, len(ms))
	for _, mi := range ms {
		if !includeDone && mi.Done {
			continue
		}
		if !includeArchived && projectID == "" && archived[mi.ProjectID] {
			continue
		}
		overdue := !mi.Done && mi.DueAt != nil && mi.DueAt.Add(24*time.Hour).Before(now)
		out = append(out, AggregatedMilestone{
			Milestone:   mi,
			ProjectName: pNames[mi.ProjectID],
			TotalTasks:  totalByMS[mi.ID],
			DoneTasks:   doneByMS[mi.ID],
			Overdue:     overdue,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Overdue != out[j].Overdue {
			return out[i].Overdue
		}
		if out[i].DueAt != nil && out[j].DueAt != nil && !out[i].DueAt.Equal(*out[j].DueAt) {
			return out[i].DueAt.Before(*out[j].DueAt)
		}
		if (out[i].DueAt != nil) != (out[j].DueAt != nil) {
			return out[i].DueAt != nil
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	writeJSON(w, http.StatusOK, map[string]any{"milestones": out})
}

func (m *Module) handlePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ms, err := m.st.ListMilestones(id)
	if err != nil {
		storeErr(w, err)
		return
	}
	tasks, err := m.st.ListTasks(store.TaskFilter{ProjectID: id})
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"milestones": ms, "tasks": tasks})
}

func (m *Module) handleCreateMilestone(w http.ResponseWriter, r *http.Request) {
	var in store.Milestone
	if !decode(w, r, &in) {
		return
	}
	in.ProjectID = chi.URLParam(r, "id")
	ms, err := m.st.CreateMilestone(in)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("新建里程碑：" + ms.Title)
	writeJSON(w, http.StatusOK, ms)
}

func (m *Module) handleUpdateMilestone(w http.ResponseWriter, r *http.Request) {
	var in store.Milestone
	if !decode(w, r, &in) {
		return
	}
	ms, err := m.st.UpdateMilestone(chi.URLParam(r, "mid"), in)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("修改里程碑：" + ms.Title)
	writeJSON(w, http.StatusOK, ms)
}

func (m *Module) handleDeleteMilestone(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteMilestone(chi.URLParam(r, "mid")); err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("删除里程碑")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var in store.Task
	if !decode(w, r, &in) {
		return
	}
	in.ProjectID = chi.URLParam(r, "id")
	t, err := m.st.CreateTask(in)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged(fmt.Sprintf("新建任务 #%d", t.Number))
	writeJSON(w, http.StatusOK, t)
}

func (m *Module) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	var in store.Task
	if !decode(w, r, &in) {
		return
	}
	t, err := m.st.UpdateTask(chi.URLParam(r, "tid"), in)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged(fmt.Sprintf("修改任务 #%d", t.Number))
	writeJSON(w, http.StatusOK, t)
}

func (m *Module) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteTask(chi.URLParam(r, "tid")); err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("删除任务")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleMoveTasks(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Status string   `json:"status"`
		IDs    []string `json:"ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := m.st.MoveTasks(chi.URLParam(r, "id"), in.Status, in.IDs); err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("调整任务")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// planChanged refreshes project views and the calendar (tasks and milestones show there).
func (m *Module) planChanged(summary string) {
	m.changed(summary)
	m.publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: summary})
}

// ---------------------------------------------------------------- calendar source

// Calendar adapts the project plan to schedule.ExternalSource.
type Calendar struct{ m *Module }

// CalendarSource returns the module's calendar adapter.
func (m *Module) CalendarSource() *Calendar { return &Calendar{m} }

const timedTaskLength = 30 * time.Minute

func (c *Calendar) projectNames() map[string]string {
	names := map[string]string{}
	if list, err := c.m.st.ListProjects(); err == nil {
		for _, p := range list {
			names[p.ID] = p.Name
		}
	}
	return names
}

func (c *Calendar) ProjectName(id string) string {
	p, err := c.m.st.GetProject(id)
	if err != nil {
		return ""
	}
	return p.Name
}

// CalendarItems implements schedule.ExternalSource.
func (c *Calendar) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	tasks, err := c.m.st.ListTasks(store.TaskFilter{Dated: true})
	if err != nil {
		return nil, err
	}
	ms, err := c.m.st.ListMilestones("")
	if err != nil {
		return nil, err
	}
	names := c.projectNames()
	loc := c.m.Loc
	out := []schedule.ExternalItem{}
	add := func(it schedule.ExternalItem) {
		if it.EndAt.After(from) && it.StartAt.Before(to) {
			out = append(out, it)
		}
	}
	for _, t := range tasks {
		start := t.DueAt.UTC()
		end := start.Add(timedTaskLength)
		if t.AllDay {
			end = start.In(loc).AddDate(0, 0, 1).UTC()
		}
		ev := schedule.ScheduleEvent{
			ID: "task:" + t.ID, Title: fmt.Sprintf("#%d %s", t.Number, t.Title), Description: t.Description,
			StartAt: start, EndAt: end, AllDay: t.AllDay, RemindMinutes: t.RemindMinutes, Repeat: schedule.RepeatNone,
			ProjectID: t.ProjectID, RemindedAt: t.RemindedAt,
		}
		add(schedule.ExternalItem{
			ScheduleEvent: ev, Source: "task", Ref: t.ID, ProjectName: names[t.ProjectID], Done: t.Status == store.TaskDone,
			Link: &wbevents.Link{Module: "projects", Tab: t.ProjectID, Ref: "task:" + t.ID},
		})
	}
	for _, mi := range ms {
		if mi.DueAt == nil {
			continue
		}
		start := mi.DueAt.UTC()
		ev := schedule.ScheduleEvent{
			ID: "milestone:" + mi.ID, Title: "里程碑 · " + mi.Title, Description: mi.Description,
			StartAt: start, EndAt: start.In(loc).AddDate(0, 0, 1).UTC(), AllDay: true, RemindMinutes: mi.RemindMinutes,
			Repeat: schedule.RepeatNone, ProjectID: mi.ProjectID, RemindedAt: mi.RemindedAt,
		}
		add(schedule.ExternalItem{
			ScheduleEvent: ev, Source: "milestone", Ref: mi.ID, ProjectName: names[mi.ProjectID], Done: mi.Done,
			Link: &wbevents.Link{Module: "projects", Tab: mi.ProjectID, Ref: "milestone:" + mi.ID},
		})
	}
	return out, nil
}

// SetItemReminded implements schedule.ExternalSource.
func (c *Calendar) SetItemReminded(it schedule.ExternalItem, occ time.Time) error {
	if it.Source == "milestone" {
		return c.m.st.SetMilestoneReminded(it.Ref, occ)
	}
	return c.m.st.SetTaskReminded(it.Ref, occ)
}

// ---------------------------------------------------------------- commit links

// TaskRef is a task number mentioned in a commit message.
type TaskRef struct {
	Number int
	Closes bool
}

var (
	closeRe = regexp.MustCompile(`(?i)(?:\b(?:fix|fixes|fixed|close|closes|closed|resolve|resolves|resolved)|修复|关闭|解决|完成)[:：]?\s*#(\d{1,6})\b`)
	refRe   = regexp.MustCompile(`(?:^|[^\w&/#])#(\d{1,6})\b`)
)

// parseTaskRefs finds "#12" references; "fixes #12" (and 修复 / 关闭 / 解决 / 完成 #12) close the task.
func parseTaskRefs(msg string) []TaskRef {
	seen := map[int]int{}
	var out []TaskRef
	for _, mm := range refRe.FindAllStringSubmatch(msg, -1) {
		n, _ := strconv.Atoi(mm[1])
		if n <= 0 {
			continue
		}
		if _, ok := seen[n]; !ok {
			seen[n] = len(out)
			out = append(out, TaskRef{Number: n})
		}
	}
	for _, mm := range closeRe.FindAllStringSubmatch(msg, -1) {
		n, _ := strconv.Atoi(mm[1])
		if i, ok := seen[n]; ok {
			out[i].Closes = true
		} else if n > 0 {
			seen[n] = len(out)
			out = append(out, TaskRef{Number: n, Closes: true})
		}
	}
	return out
}

const maxLinkScan = 200

// linkCommits scans commits that arrived since the previous snapshot for task references.
// The first snapshot of a project only sets the baseline, so old history never touches new tasks.
func (m *Module) linkCommits(ctx context.Context, p *store.Project, prevHead, head, dir string) {
	if prevHead == "" || head == "" || prevHead == head {
		return
	}
	commits, err := gitLogRange(ctx, dir, prevHead, head, maxLinkScan)
	if err != nil {
		// The old head may be gone (rebase / reset): fall back to the latest commits.
		if commits, err = gitLog(ctx, dir, "HEAD", 0, 20); err != nil {
			return
		}
	}
	linked := 0
	for i := len(commits) - 1; i >= 0; i-- { // oldest first
		c := commits[i]
		for _, ref := range parseTaskRefs(c.Subject + "\n" + c.Body) {
			t, err := m.st.GetTaskByNumber(p.ID, ref.Number)
			if err != nil || c.At.Before(t.CreatedAt.Add(-time.Minute)) {
				continue // commits older than the task cannot be about it
			}
			isNew, err := m.st.LinkTaskCommit(t.ID, store.TaskCommit{SHA: c.SHA, Subject: c.Subject, Author: c.Author, At: c.At, Closes: ref.Closes})
			if err != nil {
				log.Printf("[projects] 关联提交失败: %v", err)
				continue
			}
			if !isNew {
				continue
			}
			linked++
			if ref.Closes && t.Status != store.TaskDone {
				m.publish(events.Event{
					Type: "projects.task.closed", Source: m.ID(), Severity: events.SeverityOK,
					Summary: fmt.Sprintf("%s · 任务 #%d 已由提交关闭", p.Name, t.Number),
					Detail:  t.Title + " — " + shortSHA(c.SHA) + " " + c.Subject,
					Link:    &events.Link{Module: "projects", Tab: p.ID, Ref: "task:" + t.ID},
				})
			}
		}
	}
	if linked > 0 {
		m.planChanged(fmt.Sprintf("%s：%d 个提交关联了任务", p.Name, linked))
	}
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// ---------------------------------------------------------------- summary helpers

// overdueAlerts returns one alert per project with open tasks past their due time.
func (m *Module) overdueAlerts(now time.Time, names map[string]string) []planAlert {
	tasks, err := m.st.ListTasks(store.TaskFilter{Dated: true, Open: true})
	if err != nil {
		return nil
	}
	count := map[string]int{}
	for _, t := range tasks {
		due := *t.DueAt
		if t.AllDay {
			due = due.In(m.Loc).AddDate(0, 0, 1) // overdue once the due day is over
		}
		if !due.After(now) {
			count[t.ProjectID]++
		}
	}
	out := []planAlert{}
	for pid, n := range count {
		if _, ok := names[pid]; ok {
			out = append(out, planAlert{projectID: pid, n: n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].projectID < out[j].projectID })
	return out
}

type planAlert struct {
	projectID string
	n         int
}
