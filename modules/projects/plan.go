// 项目计划接口、日历投影与本机提交引用扫描。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/attention"
	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/repository"

	"github.com/tp-life/workbench/events"

	"github.com/go-chi/chi/v5"
)

// ---------------------------------------------------------------- HTTP

// mountPlan 接受 r（chi.Router），登记项目计划接口，无返回值。新定位协议独立注册，避免旧端误用整列覆盖。
// 路由冲突由宿主装配检查报告。
func (m *Module) mountPlan(r chi.Router) {
	r.Post("/projects-hub/empty", m.handleCreateEmptyProject)
	r.Get("/projects-hub/development", m.handleDevelopment)
	r.Get("/projects-hub/development/risks", m.handleDevelopmentRisks)
	r.Post("/projects-hub/development/risks/details", m.handleRiskDetails)
	r.Get("/projects-hub/development/agenda", m.handleAgenda)
	// 只读定位通过请求体传入，避免将设备的最近访问标识写入地址、书签和代理访问日志。
	r.Post("/projects-hub/development/resume", m.handleResume)
	r.Get("/projects-hub/drafts/v1", m.handleDraftScope)
	r.Get("/projects-hub/{id}/iterations", m.handleIterations)
	r.Post("/projects-hub/{id}/iterations", m.handleSaveIteration)
	r.Post("/projects-hub/{id}/iterations/{iid}/close", m.handleCloseIteration)
	r.Post("/projects-hub/iterations/{iid}/recycle", m.handleRecycleIteration)
	r.Post("/projects-hub/drafts/v1/iterations", m.handleIterationDraft)
	r.Post("/projects-hub/drafts/v1/requirements", m.handleRequirementDraft)
	r.Post("/projects-hub/{id}/requirements/{rid}/tasks", m.handleCreateTask)
	r.Post("/projects-hub/drafts/v1/tasks", m.handleTaskDraft)
	r.Post("/projects-hub/drafts/v1/milestones", m.handleMilestoneDraft)
	r.Post("/projects-hub/drafts/v1/positions", m.handlePositionDraft)
	r.Post("/projects-hub/drafts/v1/projects", m.handleProjectDraft)
	r.Get("/projects-hub/tasks", m.handleListAllTasks)
	r.Get("/projects-hub/milestones", m.handleListAllMilestones)
	r.Post("/projects-hub/{id}/requirements", m.handleSaveRequirement)
	r.Post("/projects-hub/requirements/{rid}/recycle", m.handleRecycleRequirement)
	r.Get("/projects-hub/{id}/plan", m.handlePlan)
	r.Post("/projects-hub/{id}/plan/prerequisites", m.handlePrerequisites)
	r.Get("/projects-hub/{id}/plan/family", m.handleTaskFamily)
	r.Post("/projects-hub/{id}/plan/parents", m.handleTaskFamily)
	r.Get("/projects-hub/{id}/plan/timeline", m.handleTimeline)
	r.Post("/projects-hub/{id}/plan/timeline", m.handleTimeline)
	r.Post("/projects-hub/{id}/plan/columns", m.handleBoardColumns)
	r.Get("/projects-hub/{id}/recycle", m.handleRecycleList)
	r.Post("/projects-hub/{id}/recycle/restore", m.handleRestorePlan)
	r.Post("/projects-hub/tasks/{tid}/today", m.handleToday)
	r.Post("/projects-hub/tasks/{tid}/recycle", m.handleDeleteTask)
	r.Post("/projects-hub/milestones/{mid}/recycle", m.handleDeleteMilestone)
	r.Post("/projects-hub/{id}/milestones", m.handleCreateMilestone)
	r.Put("/projects-hub/milestones/{mid}", m.handleUpdateMilestone)
	r.Delete("/projects-hub/milestones/{mid}", m.handleDeleteMilestone)
	r.Delete("/projects-hub/milestones/{mid}/v2", m.handleDeleteMilestone)
	r.Post("/projects-hub/{id}/tasks", m.handleCreateTask)
	r.Post("/projects-hub/{id}/tasks/move", m.handleMoveTasks)
	r.Post("/projects-hub/{id}/tasks/position", m.handlePositionTask)
	r.Put("/projects-hub/tasks/{tid}", m.handleUpdateTask)
	r.Delete("/projects-hub/tasks/{tid}", m.handleDeleteTask)
	r.Delete("/projects-hub/tasks/{tid}/v2", m.handleDeleteTask)
}

// storeErr 把 err（error）转为 w（http.ResponseWriter）的错误响应，无返回值。
// 版本冲突单独返回 409，避免前端将其作为可盲目重发的失败。
func storeErr(w http.ResponseWriter, err error) {
	// 数据库已提交时返回可重试的服务错误。不能将底层账本异常或者尚未确认的成功回执发送给浏览器。
	if errors.Is(err, errRecyclePending) {
		writeErr(w, http.StatusServiceUnavailable, errors.New("本机已保存，等待同步登记，请稍后核对原操作"))
		return
	}
	if errors.Is(err, board.ErrUnfinished) || errors.Is(err, board.ErrBlocked) || errors.Is(err, board.ErrUnresolved) || errors.Is(err, errIterationConflict) || errors.Is(err, errRequirementConflict) || errors.Is(err, errTaskConflict) || errors.Is(err, errMilestoneConflict) || errors.Is(err, errDraftDependency) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("记录不存在"))
		return
	}
	writeErr(w, http.StatusBadRequest, err)
}

// decode 接收 w（响应写入器）、r（请求）和 v（解码目标），返回是否成功，错误直接写入响应。
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return false
	}
	return true
}

// AggregatedTask is a project task enriched with project and milestone titles for cross-project views.
type AggregatedTask struct {
	Task
	ProjectName    string `json:"project_name"`
	MilestoneTitle string `json:"milestone_title,omitempty"`
}

// handleListAllTasks 接收 w（响应写入器）与 r（任务筛选请求），无返回值。非法类型由仓储拒绝，避免误返回全部任务。
func (m *Module) handleListAllTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status == "" {
		status = "open"
	}
	f := TaskFilter{SchedulableOnly: q.Get("schedulable_only") == "1", ProjectID: q.Get("project_id"), TaskType: board.TaskType(q.Get("task_type"))}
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
	Milestone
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
	// 只读取有效项的计数。统计失败时不能把全部目标误显示为没有任务。
	counts, err := m.st.milestoneCounts(r.Context(), projectID)
	if err != nil {
		storeErr(w, err)
		return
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
			TotalTasks:  counts[mi.ID].total,
			DoneTasks:   counts[mi.ID].done,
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

// handlePlan 接收 w（响应写入器）和 r（项目读取请求），无返回值。任一集合读取失败时拒绝返回不完整的计划。
func (m *Module) handlePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ms, err := m.st.ListMilestones(id)
	if err != nil {
		storeErr(w, err)
		return
	}
	tasks, err := m.st.ListTasks(TaskFilter{ProjectID: id})
	if err != nil {
		storeErr(w, err)
		return
	}
	iterations, err := readIterations(m.st.db, id, false)
	if err != nil {
		storeErr(w, err)
		return
	}
	requirements, err := readRequirements(m.st.db, id, false)
	if err != nil {
		storeErr(w, err)
		return
	}
	layout, err := readBoard(m.st.db, id)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"columns": layout.Columns(), "milestones": ms, "tasks": tasks, "requirements": requirements, "iterations": iterations})
}

// handleCreateMilestone 从 r（在线创建请求）读取表单和可选操作号，向 w 写入已确认的里程碑，无返回值。
// 不支持加密存储的浏览器也能在当前页面安全重试。没有操作号的旧调用保持每次新建的语义。
func (m *Module) handleCreateMilestone(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Milestone
		Operation string `json:"operation_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.ProjectID = chi.URLParam(r, "id")
	var ms *Milestone
	var err error
	changed := true
	if in.Operation == "" {
		ms, err = m.st.CreateMilestone(in.Milestone)
	} else {
		var id string
		id, err = draftMilestoneID(in.ProjectID, in.Operation)
		if err == nil {
			ms, changed, err = m.st.saveMilestone(id, in.Milestone, true, true)
		}
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	if changed {
		m.planChanged("新建里程碑：" + ms.Title)
	}
	writeJSON(w, http.StatusOK, ms)
}

// handleUpdateMilestone 从 r（*http.Request）读取草稿与原版本，向 w（http.ResponseWriter）写入结果，无返回值。
// 缺少版本时拒绝提交，防止旧窗口覆盖恢复后的里程碑或跨项目提交同名记录。
func (m *Module) handleUpdateMilestone(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Milestone
		Expected time.Time `json:"expected_updated_at"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Expected.IsZero() || in.ProjectID == "" {
		writeErr(w, http.StatusPreconditionRequired, errors.New("请刷新页面后重新编辑里程碑"))
		return
	}
	in.UpdatedAt = in.Expected
	ms, err := m.st.UpdateMilestone(chi.URLParam(r, "mid"), in.Milestone)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged("修改里程碑：" + ms.Title)
	writeJSON(w, http.StatusOK, ms)
}

// handleDeleteMilestone 读取 r（删除请求）的里程碑标识，向 w（响应写入器）输出结果，无返回值。
// 保留任务及原始关联，只有日常看板暂时隐藏归属。新旧接口均不再执行物理删除。
func (m *Module) handleDeleteMilestone(w http.ResponseWriter, r *http.Request) {
	m.removePlanItem(w, r, "milestone", chi.URLParam(r, "mid"), "回收里程碑")
}

// removePlanItem 接收 w（响应写入器）、r（请求）、kind（类型）、id（标识）及 summary（刷新摘要）。
// 无返回值。旧客户端未携带确认版本时拒绝删除。业务已提交但登记失败时返回 202 并刷新，避免误导用户重复删除。
func (m *Module) removePlanItem(w http.ResponseWriter, r *http.Request, kind, id, summary string) {
	q := r.URL.Query()
	project, raw := q.Get("project_id"), q.Get("expected_updated_at")
	if project == "" || raw == "" {
		writeErr(w, http.StatusPreconditionRequired, errors.New("回收需要项目和记录版本，请刷新页面后重新确认"))
		return
	}
	updated, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || updated.IsZero() {
		writeErr(w, http.StatusBadRequest, errors.New("记录版本无效"))
		return
	}
	err = m.st.changeRecycle(r.Context(), kind, id, removalVersion{project: project, updated: updated}, "")
	m.recycleResult(w, summary, err)
}

// handleCreateTask 读取 r（*http.Request）的任务和可选操作标识，把回执写入 w（http.ResponseWriter）。
// 无返回值。相同操作只在首次提交发布刷新事件，冲突和请求格式错误返回对应客户端错误。
func (m *Module) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Task
		OperationID string `json:"operation_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.ProjectID = chi.URLParam(r, "id")
	t, created, err := m.st.createPlanTask(in.Task, in.OperationID, chi.URLParam(r, "rid"))
	if created && err != nil {
		m.planChanged("任务已写入，等待核对同步登记")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	if created {
		m.planChanged(fmt.Sprintf("新建任务 #%d", t.Number))
	}
	writeJSON(w, http.StatusOK, t)
}

// handleUpdateTask 从 r（*http.Request）读取草稿与基线版本，向 w（http.ResponseWriter）写回任务。
// 无返回值。版本不匹配时返回冲突，避免陈旧编辑器覆盖其他设备的变更。
func (m *Module) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Task
		Expected *time.Time `json:"expected_updated_at"`
	}
	if !decode(w, r, &in) {
		return
	}
	t, err := m.st.updateTask(chi.URLParam(r, "tid"), in.Task, in.Expected)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged(fmt.Sprintf("修改任务 #%d", t.Number))
	writeJSON(w, http.StatusOK, t)
}

// handleDeleteTask 读取 r（删除请求）的任务标识，向 w（响应写入器）输出结果，无返回值。
// 版本冲突由统一入口明确拒绝，不用最新版本替代用户已确认的旧内容。
func (m *Module) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	m.removePlanItem(w, r, "task", chi.URLParam(r, "tid"), "回收任务")
}

// handleMoveTasks 读取 r（*http.Request）中的旧单项状态请求，向 w（http.ResponseWriter）写入回执。
// 无返回值。多项缺少完整列与预期版本，返回 400 并要求更新客户端。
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
	m.wakeSchedule()
	m.changed(summary)
	m.publish(events.Event{Type: TypeScheduleChanged, Source: m.ID(), Summary: summary})
}

// ---------------------------------------------------------------- calendar source

// Calendar lists the project plan's dated tasks and milestones (contributed to
// schedule.calendar_items.v1, see calendar.go).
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

// CalendarItems returns dated project tasks and milestones in [from, to) for external calendar integration.
func (c *Calendar) CalendarItems(from, to time.Time) ([]PlanCalendarItem, error) {
	tasks, err := c.m.st.ListTasks(TaskFilter{Dated: true})
	if err != nil {
		return nil, err
	}
	ms, err := c.m.st.ListMilestones("")
	if err != nil {
		return nil, err
	}
	names := c.projectNames()
	loc := c.m.Loc
	out := []PlanCalendarItem{}
	add := func(it PlanCalendarItem) {
		if it.EndAt.After(from) && it.StartAt.Before(to) {
			out = append(out, it)
		}
	}
	for _, t := range tasks {
		// 已取消任务不再占用日历，也不能显示为完成交付。
		if t.EndReason != "" {
			continue
		}
		start := t.DueAt.UTC()
		end := start.Add(timedTaskLength)
		if t.AllDay {
			end = start.In(loc).AddDate(0, 0, 1).UTC()
		}
		add(PlanCalendarItem{
			ID: "task:" + t.ID, Source: "task", Ref: t.ID,
			Title: fmt.Sprintf("#%d %s", t.Number, t.Title), Description: t.Description,
			StartAt: start, EndAt: end, AllDay: t.AllDay, RemindMinutes: t.RemindMinutes,
			RemindedAt: t.RemindedAt, ProjectID: t.ProjectID, ProjectName: names[t.ProjectID],
			Done: t.Status == TaskDone,
			Tab:  t.ProjectID, LinkRef: "task:" + t.ID,
		})
	}
	for _, mi := range ms {
		if mi.DueAt == nil {
			continue
		}
		start := mi.DueAt.UTC()
		end := start.In(loc).AddDate(0, 0, 1).UTC()
		add(PlanCalendarItem{
			ID: "milestone:" + mi.ID, Source: "milestone", Ref: mi.ID,
			Title: "里程碑 · " + mi.Title, Description: mi.Description,
			StartAt: start, EndAt: end, AllDay: true, RemindMinutes: mi.RemindMinutes,
			RemindedAt: mi.RemindedAt, ProjectID: mi.ProjectID, ProjectName: names[mi.ProjectID],
			Done: mi.Done,
			Tab:  mi.ProjectID, LinkRef: "milestone:" + mi.ID,
		})
	}
	return out, nil
}

// SetItemReminded marks a project task or milestone reminder as delivered.
func (c *Calendar) SetItemReminded(source, ref string, occ time.Time) error {
	if source == "milestone" {
		return c.m.st.SetMilestoneReminded(ref, occ)
	}
	return c.m.st.SetTaskReminded(ref, occ)
}

// ---------------------------------------------------------------- commit links

// 限制一次刷新的历史读取量，分支切换不触发全仓回扫。
const maxLinkScan = 200

// linkCommits 用 ctx（context.Context）在 dir（string，工作区）扫描 prevHead 到 head（string，提交标识）。
// p（*Project）限定编号所属项目。无返回值，历史不可读则跳过，关联写入失败记录错误后继续。
// 分支切换、编号复用和重放都无法证明验收通过，因此仅记录显式引用，绝不驱动任务状态。
func (m *Module) linkCommits(ctx context.Context, p *Project, prevHead, head, dir string) {
	if prevHead == "" || head == "" || prevHead == head {
		return
	}
	commits, err := gitLogRange(ctx, dir, prevHead, head, maxLinkScan)
	if err != nil {
		// 旧基线不可达时不能把最近若干历史提交误当成新增引用。
		return
	}
	m.recordCommitLinks(p, commits)
}

// recordCommitLinks 接收 p（所属项目）和 commits（新到旧的提交切片）。无返回值，单条关联失败留日志继续。
// 排队检查在快照版本被接受后才调用，避免已改绑项目从旧目录吸收提交。
func (m *Module) recordCommitLinks(p *Project, commits []Commit) {
	linked := 0
	for i := len(commits) - 1; i >= 0; i-- {
		c := commits[i]
		for _, number := range repository.TaskNumbers(c.Subject + "\n" + c.Body) {
			t, err := m.st.GetTaskByNumber(p.ID, number)
			if err != nil || c.At.Before(t.CreatedAt.Add(-time.Minute)) {
				continue
			}
			isNew, err := m.st.linkScannedCommit(p.ID, number, t.ID, TaskCommit{SHA: c.SHA, Subject: c.Subject, Author: c.Author, At: c.At})
			if err != nil {
				log.Printf("[projects] 关联提交失败: %v", err)
				continue
			}
			if !isNew {
				continue
			}
			linked++
		}
	}
	if linked > 0 {
		m.changed(fmt.Sprintf("%s：新增 %d 条提交引用", p.Name, linked))
	}
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// ---------------------------------------------------------------- summary helpers

// overdueAlerts 接收 now（当前时刻）和 names（项目名称索引），返回按项目汇总的逾期提醒。查询失败时跳过本次推送。
func (m *Module) overdueAlerts(now time.Time, names map[string]string) []planAlert {
	tasks, err := m.st.ListTasks(TaskFilter{Dated: true, Open: true})
	if err != nil {
		return nil
	}
	count := map[string]int{}
	for _, t := range tasks {
		// 与概览共用工作区的自然日边界，避免异地设置的全天截止时间延后数小时才提醒。
		if t.DueAt != nil && attention.Overdue(*t.DueAt, t.AllDay, now.In(m.Loc)) {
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
