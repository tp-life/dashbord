// 日程时间块编辑入口。普通表单不能授予外部来源身份或变更已经核实的来源版本。
package schedule

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/schedule/domain"
)

// ---------------------------------------------------------------- Phase 4: Time Blocks CRUD & Operations (Q3 / Q10–Q12)

func (m *Module) handleListTimeBlocks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if date := strings.TrimSpace(q.Get("date")); date != "" {
		if date == "today" {
			date = m.localDateString(m.now())
		}
		list, err := m.st.ListTimeBlocksByDate(date)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"time_blocks": list})
		return
	}
	if todoID := strings.TrimSpace(q.Get("todo_id")); todoID != "" {
		list, err := m.st.ListTimeBlocksForTodo(todoID)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"time_blocks": list})
		return
	}
	from, err := parseTime(q.Get("from"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	to, err := parseTime(q.Get("to"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	list, err := m.st.ListTimeBlocksInRange(from, to)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"time_blocks": list})
}

// handleCreateTimeBlock 接收 w（响应流）与 r（新建时间块），无返回值。外部身份只能通过授权协议登记，禁止手工覆盖原块。
func (m *Module) handleCreateTimeBlock(w http.ResponseWriter, r *http.Request) {
	var in TimeBlock
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.ExternalSource != "" || in.ExternalRef != "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("外部任务请从来源模块安排"))
		return
	}
	// 手工新建只能领取新身份，避免客户端指定已存在的标识而覆盖其他来源的块。
	in.ID = ""
	// 如果关联了待办且未填标题，自动沿用待办标题；绝不改写原待办的截止时间（Q7/Q10）。
	if in.Title == "" && in.TodoID != "" {
		if td, err := m.st.GetScheduleTodo(in.TodoID); err == nil {
			in.Title = td.Title
		}
	}
	if in.PlanDate == "" && !in.StartAt.IsZero() {
		in.PlanDate = in.StartAt.In(m.effectivePlanningLocation()).Format("2006-01-02")
	}
	in.Busy = true
	saved, err := m.st.CreateTimeBlock(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新增执行时间块：" + saved.Title)
	httpx.WriteJSON(w, http.StatusOK, saved)
}

// handleUpdateTimeBlock 接收 w（响应流）与 r（时间块更新），无返回值。外部引用不可替换，时间调整冲突时保留原块。
func (m *Module) handleUpdateTimeBlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	old, err := m.st.GetTimeBlock(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	in := *old
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.PlanDate == "" && !in.StartAt.IsZero() {
		in.PlanDate = in.StartAt.In(m.effectivePlanningLocation()).Format("2006-01-02")
	}
	if in.ExternalSource != old.ExternalSource || in.ExternalRef != old.ExternalRef {
		httpx.WriteErr(w, http.StatusConflict, errors.New("不能修改时间块来源"))
		return
	}
	if old.ExternalSource != "" {
		saved, err := m.updateReferenceBlock(r.Context(), *old, in)
		if err != nil {
			httpx.WriteErr(w, http.StatusConflict, err)
			return
		}
		m.changed("调整关联执行时间块")
		httpx.WriteJSON(w, http.StatusOK, saved)
		return
	}
	saved, err := m.st.UpdateTimeBlock(id, in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("调整执行时间块：" + saved.Title)
	httpx.WriteJSON(w, http.StatusOK, saved)
}

// handleDeleteTimeBlock 接收 w（http.ResponseWriter，响应流）与 r（*http.Request，块标识与所见版本）。
// 无返回值。版本格式错误返回 400，关联块版本缺失或过期返回 409，只有真正删除才通知其他窗口刷新。
func (m *Module) handleDeleteTimeBlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var expected *time.Time
	if values, ok := r.URL.Query()["expected_updated_at"]; ok {
		at, err := parseTime(values[0])
		if len(values) != 1 || err != nil || at.IsZero() {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请核对时间块版本"))
			return
		}
		expected = &at
	}
	removed, err := m.st.deleteDisplayedTimeBlock(id, expected)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	if !removed {
		httpx.WriteErr(w, http.StatusConflict, errors.New("时间块已变化，请刷新后重新移除"))
		return
	}
	m.changed("移除执行时间块")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// handleSplitTimeBlock 接收 w（响应流）与 r（拆分点和间隔请求），无返回值。锁定、时长不足或写入失败时返回错误。
// 两段仍属于同一次安排，第二段沿用原来源版本，不能用拆分时刻替代确认依据。
func (m *Module) handleSplitTimeBlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	blk, err := m.st.GetTimeBlock(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	if blk.Locked {
		httpx.WriteErr(w, http.StatusConflict, errors.New("已锁定的时间块不可拆分，请先解锁"))
		return
	}
	var in struct {
		SplitAt    *time.Time `json:"split_at,omitempty"`
		GapMinutes int        `json:"gap_minutes,omitempty"`
		Expected   *time.Time `json:"expected_updated_at,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(w, r, &in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	dur := blk.EndAt.Sub(blk.StartAt)
	if dur < 30*time.Minute {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("时间块短于 30 分钟，无法拆分"))
		return
	}
	splitAt := blk.StartAt.Add(dur / 2)
	if blk.ExternalSource != "" {
		// 新页面携带展示版本，避免对已移动的块执行旧窗口中的拆分。旧端仍须经过事务内的原块核对。
		if in.Expected != nil && !in.Expected.Equal(blk.UpdatedAt) {
			httpx.WriteErr(w, http.StatusConflict, errors.New("时间块已变化，请刷新后重新拆分"))
			return
		}
		// 奇数分钟的默认中点向下对齐，避免半分钟的时刻无法通过预约校验。显式输入不能偷偷退回默认值。
		splitAt = splitAt.Truncate(time.Minute)
		if in.SplitAt != nil {
			splitAt = in.SplitAt.UTC()
		}
		if !splitAt.After(blk.StartAt) || !splitAt.Before(blk.EndAt) || in.GapMinutes < 0 || in.GapMinutes > 1440 {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请核对拆分时刻与间隔"))
			return
		}
		slot := domain.Interval{Start: splitAt.Add(time.Duration(in.GapMinutes) * time.Minute), End: blk.EndAt}
		first, second, err := m.deriveReferenceBlock(r.Context(), *blk, splitAt, slot)
		if err != nil {
			httpx.WriteErr(w, http.StatusConflict, err)
			return
		}
		m.changed("已拆分关联执行时间块")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"first": first, "second": second})
		return
	}
	if in.SplitAt != nil && in.SplitAt.After(blk.StartAt) && in.SplitAt.Before(blk.EndAt) {
		splitAt = in.SplitAt.UTC()
	}
	gap := time.Duration(max(in.GapMinutes, 0)) * time.Minute
	secondStart := splitAt.Add(gap)
	if !blk.EndAt.After(secondStart) {
		secondStart = splitAt
	}

	origEnd := blk.EndAt
	blk.EndAt = splitAt
	first, err := m.st.UpdateTimeBlock(blk.ID, *blk)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	second, err := m.st.CreateTimeBlock(TimeBlock{
		TodoID:      blk.TodoID,
		SubtaskID:   blk.SubtaskID,
		PlanDate:    blk.PlanDate,
		Title:       blk.Title,
		StartAt:     secondStart,
		EndAt:       origEnd,
		Locked:      false,
		ManagedMode: "manual",
		Busy:        blk.Busy,
		Status:      "planned",
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("已拆分时间块：" + blk.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"first": first, "second": second})
}

// handleDuplicateTimeBlock 接收 w（响应流）与 r（新起点请求），无返回值。读取或保存失败时返回错误。
// 副本使用新块标识，但没有重新读取来源任务，仍沿用原安排的弱引用与来源版本。
func (m *Module) handleDuplicateTimeBlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	blk, err := m.st.GetTimeBlock(id)
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	var in struct {
		StartAt  *time.Time `json:"start_at,omitempty"`
		EndAt    *time.Time `json:"end_at,omitempty"`
		Expected *time.Time `json:"expected_updated_at,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(w, r, &in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	dur := blk.EndAt.Sub(blk.StartAt)
	start := blk.EndAt.Add(10 * time.Minute)
	if in.StartAt != nil && !in.StartAt.IsZero() {
		start = in.StartAt.UTC()
	}
	end := start.Add(dur)
	if blk.ExternalSource != "" {
		// 默认复制位置取决于原块的结束时间，用户看到的版本过期后应先刷新，不能静默改用新位置。
		if in.Expected != nil && !in.Expected.Equal(blk.UpdatedAt) {
			httpx.WriteErr(w, http.StatusConflict, errors.New("时间块已变化，请刷新后重新复制"))
			return
		}
		// 副本也占用当天预算。保留原块参与冲突校验，过期窗口不能从已释放的块重新产生占用。
		if in.EndAt != nil {
			end = in.EndAt.UTC()
		}
		_, copied, err := m.deriveReferenceBlock(r.Context(), *blk, time.Time{}, domain.Interval{Start: start, End: end})
		if err != nil {
			httpx.WriteErr(w, http.StatusConflict, err)
			return
		}
		m.changed("已复制关联执行时间块")
		httpx.WriteJSON(w, http.StatusOK, copied)
		return
	}
	if in.EndAt != nil && in.EndAt.After(start) {
		end = in.EndAt.UTC()
	}
	copied, err := m.st.CreateTimeBlock(TimeBlock{
		TodoID:      blk.TodoID,
		SubtaskID:   blk.SubtaskID,
		PlanDate:    start.In(m.effectivePlanningLocation()).Format("2006-01-02"),
		Title:       blk.Title,
		StartAt:     start,
		EndAt:       end,
		Locked:      false,
		ManagedMode: "manual",
		Busy:        blk.Busy,
		Status:      "planned",
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("已复制时间块：" + copied.Title)
	httpx.WriteJSON(w, http.StatusOK, copied)
}

// handleMergeTimeBlocks 仅允许合并同一任务相邻且未锁定的两个时间块（Q11）。
func (m *Module) handleMergeTimeBlocks(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.BlockIDs) != 2 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择两个时间块进行合并"))
		return
	}
	b1, err := m.st.GetTimeBlock(in.BlockIDs[0])
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	b2, err := m.st.GetTimeBlock(in.BlockIDs[1])
	if err != nil {
		writeTodoStoreErr(w, err)
		return
	}
	if b1.Locked || b2.Locked {
		httpx.WriteErr(w, http.StatusConflict, errors.New("锁定时间块不允许合并，请先解锁"))
		return
	}
	if b1.TodoID == "" || b1.TodoID != b2.TodoID {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("仅支持合并同一任务的相邻时间块"))
		return
	}
	if b2.StartAt.Before(b1.StartAt) {
		b1, b2 = b2, b1
	}
	if b2.StartAt.Sub(b1.EndAt) > 30*time.Minute {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("两个时间块间隔超过 30 分钟，不视为相邻块"))
		return
	}
	b1.EndAt = b2.EndAt
	merged, err := m.st.UpdateTimeBlock(b1.ID, *b1)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	_ = m.st.DeleteTimeBlock(b2.ID)
	m.changed("已合并时间块：" + merged.Title)
	httpx.WriteJSON(w, http.StatusOK, merged)
}

// ---------------------------------------------------------------- Phase 4: Scheduling Engine (Availability, Plan Preview/Apply, Conflict Diff)

// buildDayScheduleInputs 接收规划日期，返回日界、可用窗口、忙碌区间、已安排任务、策略或读取错误。
// 保持原日计划按规划日期筛选时间块的语义。外部预约另用事务按实际重叠时间重新检查。
func (m *Module) buildDayScheduleInputs(planDate string) (dayStart, dayEnd time.Time, windows, fixedBusy []domain.Interval, existingBlocks []domain.ExistingBlock, policy domain.SchedulePolicy, err error) {
	dayStart, dayEnd, windows, policy, err = m.dayWindowPolicy(planDate)
	if err != nil {
		return
	}
	evs, lerr := m.st.ListScheduleEvents()
	if lerr != nil {
		err = fmt.Errorf("读取日程忙闲失败: %w", lerr)
		return
	}
	fixedBusy = eventBusyIntervals(evs, dayStart, dayEnd)
	// 3. 收集本日已有执行时间块。
	blocks, berr := m.st.ListTimeBlocksByDate(planDate)
	if berr != nil {
		err = fmt.Errorf("读取执行时间块失败: %w", berr)
		return
	}
	for _, b := range blocks {
		if b.Status == "released" {
			continue
		}
		existingBlocks = append(existingBlocks, domain.ExistingBlock{
			ID: b.ID, TodoID: b.TodoID, Title: b.Title,
			Start: b.StartAt, End: b.EndAt, Locked: b.Locked, ManagedMode: b.ManagedMode,
		})
	}

	return
}

// eventBusyIntervals 接收日程列表与当地日界，返回当天实际忙碌区间，无错误。全天和重复事件与手动安排共用相同避让规则。
func eventBusyIntervals(evs []ScheduleEvent, dayStart, dayEnd time.Time) (fixedBusy []domain.Interval) {
	loc := dayStart.Location()
	for i := range evs {
		if !evs[i].IsBusy() {
			continue
		}
		dur := evs[i].EndAt.Sub(evs[i].StartAt)
		for _, st := range Overlapping(&evs[i], dayStart, dayEnd, loc) {
			if evs[i].AllDay {
				fixedBusy = append(fixedBusy, domain.Interval{Start: dayStart, End: dayEnd})
			} else {
				fixedBusy = append(fixedBusy, domain.Interval{Start: st, End: st.Add(dur)})
			}
		}
	}

	return
}

// dayWindowPolicy 接收日程所属日期，返回本地日界、工作窗口、排程策略或日期及设置错误。
// 在占用时间块的写事务前读取宿主设置，避免单连接数据库内嵌套打开查询。
func (m *Module) dayWindowPolicy(planDate string) (dayStart, dayEnd time.Time, windows []domain.Interval, policy domain.SchedulePolicy, err error) {
	loc := m.effectivePlanningLocation()
	dayStart, err = time.ParseInLocation("2006-01-02", planDate, loc)
	if err != nil {
		return
	}
	dayEnd = dayStart.AddDate(0, 0, 1)

	scfg, err := m.st.GetScheduleSettings()
	if err != nil {
		return
	}
	pcfg, err := m.st.GetPlannerSettings()
	if err != nil {
		return
	}

	// 1. 决定本日类型（单日覆盖 > 法定调休工作日 > 每周模板）。
	isWork := IsWorkday(dayStart)
	budgetMin := int(pcfg.WorkdayHours * 60)
	if !isWork {
		budgetMin = int(pcfg.WeekendHours * 60)
	}
	var rawWins []WeeklyWindow
	if ov, ok := scfg.DayOverrides[planDate]; ok {
		switch ov.DayType {
		case "off":
			rawWins = nil
			budgetMin = 0
		case "workday":
			budgetMin = int(pcfg.WorkdayHours * 60)
		}
		if len(ov.Windows) > 0 {
			rawWins = ov.Windows
		}
		if ov.BudgetMinutes != nil {
			budgetMin = max(*ov.BudgetMinutes, 0)
		}
	} else {
		wdKey := strconv.Itoa(int(dayStart.Weekday()))
		if wList, ok := scfg.WeeklyWindows[wdKey]; ok && len(wList) > 0 {
			rawWins = wList
		} else {
			// 默认窗口 09:00-12:00 与 14:00-18:00（兼顾午休区）。
			rawWins = []WeeklyWindow{
				{StartMinute: 9 * 60, EndMinute: 12 * 60},
				{StartMinute: 14 * 60, EndMinute: 18 * 60},
			}
		}
	}
	for _, w := range rawWins {
		if w.EndMinute > w.StartMinute && w.StartMinute >= 0 && w.EndMinute <= 1440 {
			windows = append(windows, domain.Interval{
				Start: dayStart.Add(time.Duration(w.StartMinute) * time.Minute),
				End:   dayStart.Add(time.Duration(w.EndMinute) * time.Minute),
			})
		}
	}

	utilPct, bufMin, maxBlk, minBlk, _, defEst, snapMin, _ := scfg.EffectiveSchedulePolicy(budgetMin)
	policy = domain.SchedulePolicy{
		UtilizationPct:  utilPct,
		BufferMinutes:   bufMin,
		MaxBlockMinutes: maxBlk,
		MinBlockMinutes: minBlk,
		DefaultEstMin:   defEst,
		DailyBudgetMin:  budgetMin,
		SnapMinutes:     snapMin,
	}
	return
}

func (m *Module) handleSchedulingAvailability(w http.ResponseWriter, r *http.Request) {
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date == "" || date == "today" {
		date = m.localDateString(m.now())
	}
	dayStart, dayEnd, windows, fixedBusy, existing, policy, err := m.buildDayScheduleInputs(date)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	avail := domain.ComputeAvailability(dayStart, dayEnd, m.now(), windows, fixedBusy, existing, policy)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"date":         date,
		"is_workday":   IsWorkday(dayStart),
		"windows":      windows,
		"policy":       policy,
		"availability": avail,
	})
}

func (m *Module) handleSchedulingPlanPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date       string   `json:"date"`
		TodoIDs    []string `json:"todo_ids,omitempty"`
		AllowSplit bool     `json:"allow_split"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Date == "" || in.Date == "today" {
		in.Date = m.localDateString(m.now())
	}
	dayStart, dayEnd, windows, fixedBusy, existing, policy, err := m.buildDayScheduleInputs(in.Date)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	plannedByTodo := map[string]int{}
	for _, b := range existing {
		if b.TodoID != "" {
			plannedByTodo[b.TodoID] += int(b.End.Sub(b.Start).Minutes())
		}
	}

	var candidates []domain.CandidateTask
	if len(in.TodoIDs) > 0 {
		for idx, tid := range in.TodoIDs {
			td, gerr := m.st.GetScheduleTodo(tid)
			if gerr != nil || td.Done || td.EffectiveStatus() == TodoStatusWaiting || td.EffectiveStatus() == TodoStatusAbandoned {
				continue
			}
			candidates = append(candidates, domain.CandidateTask{
				ID: td.ID, Title: td.Title, Priority: td.Priority, HasGoal: td.GoalID != "",
				EstMinutes: td.EstMinutes, AlreadyPlannedMin: plannedByTodo[td.ID],
				DueAt: td.DueAt, AllowSplit: in.AllowSplit, UserOrder: idx,
			})
		}
	} else {
		todos, _ := m.st.ListScheduleTodos(TodoFilter{View: "today", Now: m.now(), Loc: m.effectivePlanningLocation()})
		for idx, td := range todos {
			if td.Done || td.EffectiveStatus() == TodoStatusWaiting || td.EffectiveStatus() == TodoStatusAbandoned {
				continue
			}
			candidates = append(candidates, domain.CandidateTask{
				ID: td.ID, Title: td.Title, Priority: td.Priority, HasGoal: td.GoalID != "",
				EstMinutes: td.EstMinutes, AlreadyPlannedMin: plannedByTodo[td.ID],
				DueAt: td.DueAt, AllowSplit: in.AllowSplit, UserOrder: idx,
			})
		}
	}

	planRes := domain.PlanTasks(dayStart, dayEnd, m.now(), windows, fixedBusy, existing, candidates, policy)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"date":   in.Date,
		"result": planRes,
	})
}

func (m *Module) handleSchedulingPlanApply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date   string                 `json:"date"`
		OpID   string                 `json:"op_id,omitempty"`
		Mode   string                 `json:"mode,omitempty"` // suggested | auto
		Blocks []domain.ProposedBlock `json:"blocks"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Date == "" || in.Date == "today" {
		in.Date = m.localDateString(m.now())
	}
	if in.Mode == "" {
		in.Mode = "suggested"
	}
	// 提交前再次核对当前忙闲与日界，防止并发插入会议导致旧预览覆盖新日程（Q15/Q16）。
	dayStart, dayEnd, _, fixedBusy, existing, _, err := m.buildDayScheduleInputs(in.Date)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var created []TimeBlock
	var rejected []map[string]any
	for idx, pb := range in.Blocks {
		iv := domain.Interval{Start: pb.Start, End: pb.End}
		if !iv.End.After(iv.Start) || iv.Start.Before(dayStart) || iv.End.After(dayEnd) {
			rejected = append(rejected, map[string]any{"task_id": pb.TaskID, "reason": "时段超出当日边界"})
			continue
		}
		conflict := false
		for _, fb := range fixedBusy {
			if iv.Overlaps(fb) {
				conflict = true
				break
			}
		}
		if !conflict {
			for _, ex := range existing {
				if iv.Overlaps(domain.Interval{Start: ex.Start, End: ex.End}) {
					conflict = true
					break
				}
			}
		}
		if conflict {
			rejected = append(rejected, map[string]any{"task_id": pb.TaskID, "reason": "提交前复核发现与新日程或已有时间块冲突"})
			continue
		}
		detID := ""
		if strings.TrimSpace(in.OpID) != "" {
			detID = syncUUID5("sched-apply", in.OpID, pb.TaskID, strconv.Itoa(idx))
		}
		saved, cerr := m.st.CreateTimeBlock(TimeBlock{
			ID:          detID,
			TodoID:      pb.TaskID,
			PlanDate:    in.Date,
			Title:       pb.Title,
			StartAt:     pb.Start.UTC(),
			EndAt:       pb.End.UTC(),
			Locked:      false,
			ManagedMode: in.Mode,
			Busy:        true,
			Status:      "planned",
		})
		if cerr != nil {
			rejected = append(rejected, map[string]any{"task_id": pb.TaskID, "reason": cerr.Error()})
			continue
		}
		created = append(created, *saved)
		existing = append(existing, domain.ExistingBlock{ID: saved.ID, TodoID: saved.TodoID, Start: saved.StartAt, End: saved.EndAt})
	}
	if len(created) > 0 {
		m.changed(fmt.Sprintf("已采纳并写入 %d 个执行时间块", len(created)))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"created":  created,
		"rejected": rejected,
	})
}

func (m *Module) handleSchedulingConflictDiff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date    string    `json:"date"`
		StartAt time.Time `json:"start_at"`
		EndAt   time.Time `json:"end_at"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Date == "" && !in.StartAt.IsZero() {
		in.Date = in.StartAt.In(m.effectivePlanningLocation()).Format("2006-01-02")
	}
	dayStart, dayEnd, windows, fixedBusy, existing, policy, err := m.buildDayScheduleInputs(in.Date)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	diffs := domain.ResolveConflictDiff(dayStart, dayEnd, m.now(), windows, fixedBusy, domain.Interval{Start: in.StartAt, End: in.EndAt}, existing, policy)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"date": in.Date, "diffs": diffs})
}

// handleSchedulingConflictApply 接收 w（http.ResponseWriter，响应流）与 r（*http.Request，选定的移动清单），无返回值。
// 请求格式错误返回 400。逐块独立核对和提交，冲突或读取失败随原标识列入跳过清单，不自动覆盖新安排。
func (m *Module) handleSchedulingConflictApply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Moves []struct {
			BlockID  string    `json:"block_id"`
			NewStart time.Time `json:"new_start"`
			NewEnd   time.Time `json:"new_end"`
		} `json:"moves"`
	}
	if err := decodeBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var moved []TimeBlock
	var skipped []map[string]any
	for _, mv := range in.Moves {
		blk, err := m.st.GetTimeBlock(mv.BlockID)
		if err != nil {
			skipped = append(skipped, map[string]any{"block_id": mv.BlockID, "reason": "时间块不存在"})
			continue
		}
		if blk.Locked {
			skipped = append(skipped, map[string]any{"block_id": mv.BlockID, "reason": "已锁定块受保护，不可自动移动"})
			continue
		}
		// 冲突预览可能已过期。关联块与手动移动共用事务复查，拒绝改变时长、覆盖固定日程或恢复已释放块。
		if blk.ExternalSource != "" {
			next := *blk
			next.StartAt, next.EndAt = mv.NewStart.UTC(), mv.NewEnd.UTC()
			saved, err := m.updateReferenceBlock(r.Context(), *blk, next)
			if err != nil {
				skipped = append(skipped, map[string]any{"block_id": mv.BlockID, "reason": err.Error()})
				continue
			}
			moved = append(moved, saved)
			continue
		}
		blk.StartAt = mv.NewStart.UTC()
		blk.EndAt = mv.NewEnd.UTC()
		blk.PlanDate = mv.NewStart.In(m.effectivePlanningLocation()).Format("2006-01-02")
		updated, err := m.st.UpdateTimeBlock(blk.ID, *blk)
		if err != nil {
			skipped = append(skipped, map[string]any{"block_id": mv.BlockID, "reason": err.Error()})
			continue
		}
		moved = append(moved, *updated)
	}
	if len(moved) > 0 {
		m.changed(fmt.Sprintf("已采纳并调整 %d 个受冲突时间块", len(moved)))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"moved": moved, "skipped": skipped})
}

// ---------------------------------------------------------------- Unified Quick-Add Parser (Q43 / A12)

// QuickParseRequest 表示统一快捷录入解析请求（支持携带当前清单与离线录入时的参考日期/时区）。
type QuickParseRequest struct {
	Text          string `json:"text"`
	ReferenceDate string `json:"reference_date,omitempty"` // YYYY-MM-DD（离线重试不重解释「明天」）
	Timezone      string `json:"timezone,omitempty"`
	CurrentListID string `json:"current_list_id,omitempty"`
}

// QuickParseResult 返回可修改预览结构，模块页、工作台、快速捕手、命令面板共用此语义。
type QuickParseResult struct {
	Kind          string     `json:"kind"` // todo | event
	Title         string     `json:"title"`
	PlannedDate   string     `json:"planned_date,omitempty"`
	DueAt         *time.Time `json:"due_at,omitempty"`
	AllDay        bool       `json:"all_day"`
	StartAt       *time.Time `json:"start_at,omitempty"`
	EndAt         *time.Time `json:"end_at,omitempty"`
	EstMinutes    int        `json:"est_minutes,omitempty"`
	Priority      int        `json:"priority,omitempty"`
	ListID        string     `json:"list_id,omitempty"`
	ListName      string     `json:"list_name,omitempty"`
	Tags          []string   `json:"tags,omitempty"`
	Repeat        string     `json:"repeat,omitempty"`
	RemindMinutes int        `json:"remind_minutes"`
	AmbiguousTag  string     `json:"ambiguous_tag,omitempty"`
}

var (
	reQuickEstMin  = regexp.MustCompile(`预计\s*(\d+)\s*(小时|h|H|分钟|分|m|M)`)
	reQuickDur     = regexp.MustCompile(`(\d+)\s*(小时|分钟)`)
	reQuickTimeCN  = regexp.MustCompile(`(上午|早上|下午|晚上)?\s*([0-9一二三四五六七八九十两]{1,3})\s*(?:点|:|：)\s*(\d{1,2}|半)?`)
	reQuickHashTag = regexp.MustCompile(`#([^\s#]+)`)
	reQuickRemindD = regexp.MustCompile(`提前\s*(\d+)\s*(天|小时|分钟)提醒`)
)

// ParseQuickEntry 执行确定性的本地快捷录入解析，确保自建清单上下文、优先级、估时、提醒与计划日/截止分离。
func (m *Module) ParseQuickEntry(req QuickParseRequest) QuickParseResult {
	loc := m.effectivePlanningLocation()
	if strings.TrimSpace(req.Timezone) != "" {
		if l, err := time.LoadLocation(strings.TrimSpace(req.Timezone)); err == nil {
			loc = l
		}
	}
	ref := m.now().In(loc)
	if strings.TrimSpace(req.ReferenceDate) != "" {
		if d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.ReferenceDate), loc); err == nil {
			ref = time.Date(d.Year(), d.Month(), d.Day(), 9, 0, 0, 0, loc)
		}
	}
	refDay := time.Date(ref.Year(), ref.Month(), ref.Day(), 0, 0, 0, 0, loc)

	res := QuickParseResult{
		Kind:          "todo",
		AllDay:        true,
		RemindMinutes: NoReminder,
		ListID:        strings.TrimSpace(req.CurrentListID),
	}
	raw := strings.TrimSpace(req.Text)
	work := raw

	// 1. 优先级（!高 / !中 / !低）
	switch {
	case strings.Contains(work, "!高") || strings.Contains(work, "！高"):
		res.Priority = TodoPriorityHigh
		work = strings.ReplaceAll(strings.ReplaceAll(work, "!高", ""), "！高", "")
	case strings.Contains(work, "!中") || strings.Contains(work, "！中"):
		res.Priority = TodoPriorityMedium
		work = strings.ReplaceAll(strings.ReplaceAll(work, "!中", ""), "！中", "")
	case strings.Contains(work, "!低") || strings.Contains(work, "！低"):
		res.Priority = TodoPriorityLow
		work = strings.ReplaceAll(strings.ReplaceAll(work, "!低", ""), "！低", "")
	}

	// 2. 预计耗时（预计2小时 / 预计45分钟）
	if sm := reQuickEstMin.FindStringSubmatch(work); len(sm) == 3 {
		n, _ := strconv.Atoi(sm[1])
		if sm[2] == "小时" || strings.EqualFold(sm[2], "h") {
			res.EstMinutes = n * 60
		} else {
			res.EstMinutes = n
		}
		work = strings.Replace(work, sm[0], "", 1)
	}

	// 3. 提前提醒（提前1天提醒 / 提前15分钟提醒）
	if sm := reQuickRemindD.FindStringSubmatch(work); len(sm) == 3 {
		n, _ := strconv.Atoi(sm[1])
		switch sm[2] {
		case "天":
			res.RemindMinutes = n * 1440
		case "小时":
			res.RemindMinutes = n * 60
		default:
			res.RemindMinutes = n
		}
		work = strings.Replace(work, sm[0], "", 1)
	}

	// 4. 重复规则（每个工作日 / 每天 / 每周）
	switch {
	case strings.Contains(work, "每个工作日"):
		res.Repeat = RepeatWorkdays
		work = strings.Replace(work, "每个工作日", "", 1)
	case strings.Contains(work, "每天"):
		res.Repeat = RepeatDaily
		work = strings.Replace(work, "每天", "", 1)
	case strings.Contains(work, "每周"):
		res.Repeat = RepeatWeekly
		work = strings.Replace(work, "每周", "", 1)
	}

	// 5. #清单 或 #标签（匹配自建清单名时优先填入 ListID 并标记同名歧义可切回标签）
	lists, _ := m.st.ListTodoLists()
	listByName := map[string]TodoList{}
	listByID := map[string]TodoList{}
	for _, l := range lists {
		listByName[l.Name] = l
		listByID[l.ID] = l
	}
	if res.ListID != "" {
		if curL, ok := listByID[res.ListID]; ok {
			res.ListName = curL.Name
		}
	}
	if matches := reQuickHashTag.FindAllStringSubmatch(work, -1); len(matches) > 0 {
		for _, mm := range matches {
			tok := strings.TrimSpace(mm[1])
			if l, ok := listByName[tok]; ok {
				res.ListID = l.ID
				res.ListName = l.Name
				res.AmbiguousTag = tok
			} else if tok != "" {
				res.Tags = append(res.Tags, tok)
			}
			work = strings.Replace(work, mm[0], "", 1)
		}
	}

	// 6. 日期解析（区分「周五前」截止 vs 「明天」计划日）
	var targetDay *time.Time
	isDeadline := false
	switch {
	case strings.Contains(work, "今天"):
		d := refDay
		targetDay = &d
		work = strings.Replace(work, "今天", "", 1)
	case strings.Contains(work, "明天"):
		d := refDay.AddDate(0, 0, 1)
		targetDay = &d
		work = strings.Replace(work, "明天", "", 1)
	case strings.Contains(work, "后天"):
		d := refDay.AddDate(0, 0, 2)
		targetDay = &d
		work = strings.Replace(work, "后天", "", 1)
	default:
		// 解析「(下)?周[一二三四五六日天](前)?」
		reWD := regexp.MustCompile(`(下)?周([一二三四五六日天])(前)?`)
		if sm := reWD.FindStringSubmatch(work); len(sm) == 4 {
			nextWeek := sm[1] == "下"
			wantWD := cnWeekday(sm[2])
			isDeadline = sm[3] == "前"
			curWD := domain.ISOWeekday(refDay)
			delta := wantWD - curWD
			if nextWeek {
				delta += 7
			} else if delta < 0 {
				delta += 7
			}
			d := refDay.AddDate(0, 0, delta)
			targetDay = &d
			work = strings.Replace(work, sm[0], "", 1)
		}
	}

	// 7. 时刻与日程时长解析（如「下午三点开会 1小时」-> 定时日程）
	if sm := reQuickTimeCN.FindStringSubmatch(work); len(sm) == 4 {
		hour := parseCNHour(sm[2])
		if hour >= 0 {
			if (sm[1] == "下午" || sm[1] == "晚上") && hour < 12 {
				hour += 12
			}
			minute := 0
			if sm[3] == "半" {
				minute = 30
			} else if sm[3] != "" {
				minute, _ = strconv.Atoi(sm[3])
			}
			baseDay := refDay
			if targetDay != nil {
				baseDay = *targetDay
			}
			st := time.Date(baseDay.Year(), baseDay.Month(), baseDay.Day(), hour, minute, 0, 0, loc)
			durMin := 60
			work = strings.Replace(work, sm[0], "", 1)
			if dm := reQuickDur.FindStringSubmatch(work); len(dm) == 3 {
				n, _ := strconv.Atoi(dm[1])
				if dm[2] == "小时" {
					durMin = n * 60
				} else {
					durMin = n
				}
				work = strings.Replace(work, dm[0], "", 1)
			}
			if res.Repeat == "" && res.EstMinutes == 0 && !isDeadline {
				res.Kind = "event"
				res.AllDay = false
				stUTC := st.UTC()
				enUTC := st.Add(time.Duration(durMin) * time.Minute).UTC()
				res.StartAt = &stUTC
				res.EndAt = &enUTC
			} else {
				stUTC := st.UTC()
				res.DueAt = &stUTC
				res.AllDay = false
			}
		}
	} else if targetDay != nil {
		if isDeadline || res.RemindMinutes >= 0 {
			dueUTC := targetDay.UTC()
			res.DueAt = &dueUTC
			res.AllDay = true
		} else {
			// Q7/Q43: 「明天处理报销」写入计划日期，截止保持为空！
			res.PlannedDate = targetDay.Format("2006-01-02")
		}
	}

	res.Title = strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(work, " "))
	if res.Title == "" {
		res.Title = raw
	}
	return res
}

func (m *Module) handleQuickParse(w http.ResponseWriter, r *http.Request) {
	var req QuickParseRequest
	if err := decodeBody(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.ParseQuickEntry(req))
}

func cnWeekday(s string) int {
	switch s {
	case "一":
		return 1
	case "二":
		return 2
	case "三":
		return 3
	case "四":
		return 4
	case "五":
		return 5
	case "六":
		return 6
	default:
		return 7
	}
}

func parseCNHour(s string) int {
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 23 {
		return n
	}
	m := map[string]int{
		"零": 0, "一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5, "六": 6,
		"七": 7, "八": 8, "九": 9, "十": 10, "十一": 11, "十二": 12,
	}
	if v, ok := m[s]; ok {
		return v
	}
	return -1
}
