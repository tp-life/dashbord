// 今日学习的 HTTP 适配器。查询不会写入建议，只有用户明确提交才改变规划时区和已采纳的任务。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
)

// studyCandidates 接收规划时区下的当前时间，返回题卡建议和读取错误。只引用通用复习入口，不能把私有卡面写入便携计划。
func (m *Module) studyCandidates(now time.Time) ([]domain.Task, error) {
	tasks, _, err := m.studyLoad(now)
	return tasks, err
}

// studyLoad 接收当前规划时间，返回候选任务、其中到期的复习项与读取错误。复用派题结果，不重复扫描历史或把新卡当作到期卡。
func (m *Module) studyLoad(now time.Time) ([]domain.Task, []domain.Task, error) {
	var review []domain.Task
	attempts, err := m.Store.ListPracticeAttempts("")
	if err != nil {
		return nil, nil, err
	}
	latest := map[string]PracticeAttempt{}
	for _, a := range attempts {
		// 其他设备的时钟可能提前。未来的辅助记录不能改变今天的任务类型和独立复测提示。
		if !a.FinishedAt.After(now) {
			latest[a.Slug] = a
		}
	}
	var tasks []domain.Task
	if queue := m.dailyCardQueue(now); len(queue) > 0 {
		reason := "到期优先 · 按评分继续复习"
		if queue[0].IsNew {
			reason = "学习新卡 · 按当日上限安排"
		}
		card := domain.Task{Kind: "cards", Title: "卡片回忆", Ref: "daily", Minutes: 5, Reason: reason}
		tasks = append(tasks, card)
		if !queue[0].IsNew {
			review = append(review, card)
		}
	}
	for _, p := range m.dailyProblems(now, attempts, nil) {
		if p.DoneToday || p.Slug == "" {
			continue
		}
		title := p.TitleCN
		if title == "" {
			title = p.Title
		}
		if title == "" {
			title = p.Slug
		}
		t := domain.Task{Kind: "problem", Ref: p.Slug, Title: title, Minutes: 25, Reason: "按当前题单练习"}
		switch p.Reason {
		case "daily":
			t.Reason = "每日一题"
		case "weak_tag":
			t.Reason = "巩固薄弱标签"
		case "review":
			t.Kind = "review"
			t.Reason = "已到复习时间 · 独立重做"
		}
		if last, ok := latest[p.Slug]; ok && (last.UsedAnswer || last.HintsUsed > 0) {
			t.Kind = "review"
			t.Reason = "上次使用了提示或答案 · 独立复测"
		}
		if p.Reason == "review" {
			review = append(review, t)
		}
		tasks = append(tasks, t)
	}
	return tasks, review, nil
}

// emptyStudySource 接收规划时刻 now（time.Time），返回空建议的来源状态码，无外部错误。
// 仅在确实没有候选或暂缓项时调用。它不改变调度权限、已采纳版本或评分，状态可重算，不参与同步与备份。
func (m *Module) emptyStudySource(now time.Time) string {
	window := m.reviewWindow(now)
	if window.Incomplete {
		return "review_pending"
	}
	if window.Paused {
		return "paused"
	}
	// 单语句只检查题库是否有公开条目，不读取题面和用户作答。并发同步至多使提示短暂过时，无需事务和锁。
	var anyProblem, free bool
	err := m.Store.db().QueryRow(`SELECT EXISTS(SELECT 1 FROM practice_problems),
		EXISTS(SELECT 1 FROM practice_problems WHERE paid_only=0)`).Scan(&anyProblem, &free)
	switch {
	case err != nil:
		return "unavailable"
	case !anyProblem:
		return "no_catalog"
	case !free:
		return "paid_only"
	default:
		return "empty"
	}
}

// handleStudyDay 接收响应写入器 w 与请求 r，无返回值。事务冲突可刷新重试，读取失败不以空计划覆盖客户端状态。
func (m *Module) handleStudyDay(w http.ResponseWriter, r *http.Request) {
	// 设备密钥只在用户打开受保护的今日视图时下发。重发先核对原工作区，再解析正文和匹配操作号，避免切换账户后串写。
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	protect := r.Method == http.MethodGet && r.URL.Query().Get("protect") == "1"
	var access *draftAccess
	if protect || scope != "" {
		var err error
		access, err = m.accessFor(r)
		if err != nil || scope != "" && (access == nil || access.Scope != scope) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请在原工作区核对学习进度"})
			return
		}
	}
	now := m.now()
	var preview *domain.Dispatch
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/study-day/preview") {
		preview = &domain.Dispatch{}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(preview) != nil || preview.Validate() != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查调度授权和权重，全自动需授权至少一个正权重目标"})
			return
		}
	} else if r.Method == http.MethodPost {
		var command domain.StudyEvent
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&command) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(command.ID) != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查操作号、任务内容和记录长度"})
			return
		}
		// 在写事务内比较基线并追加事件及意图，防止并发标签页覆盖。提交后再通知，订阅者立即读取完整状态。
		saved, err := localWrite(m.Store, func(unit *Store) (domain.StudyEvent, error) {
			return application.RecordStudy(r.Context(), unit, command, now, uuid.NewString())
		})
		if err != nil {
			var conflict application.StudyConflict
			if errors.As(err, &conflict) {
				writeJSON(w, 409, map[string]string{"error": conflict.Error()})
			} else {
				// 事务提交结果未知，保留原操作号重试。数据库内部信息不作为可编辑的失败原因落入浏览器。
				writeJSON(w, 503, map[string]string{"error": "暂时无法确认学习进度，请稍后重试"})
			}
			return
		}
		m.emitChanged()
		writeJSON(w, 200, saved)
		return
	}
	history, err := m.Store.StudyHistory()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	q := r.URL.Query()
	zone := q.Get("device_zone")
	if zone == "" {
		zone = "UTC"
	}
	goals, err := m.Store.StudyGoals()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 首个目标的预算只影响首份建议，已确认的历史日程、当日计划和显式预览按原优先级覆盖。
	budget := domain.InitialBudget(goals)
	for _, e := range history {
		if e.Plan != nil {
			zone = e.Day.Zone
			budget = e.Plan.Budget
		}
	}
	// 跨时区只预览新的一天，采纳后才成为默认。切换设备本身不会重写历史日界。
	if v := q.Get("zone"); v != "" {
		zone = v
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		writeJSON(w, 400, map[string]string{"error": "请选择有效时区"})
		return
	}
	now = now.In(loc)
	day := domain.Day{Zone: zone, Date: now.Format(time.DateOnly)}
	agenda, err := domain.ReplayStudy(day, history)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if agenda.Plan != nil {
		budget = agenda.Plan.Budget
	}
	if v := q.Get("budget"); v != "" {
		budget, err = strconv.Atoi(v)
		if err != nil || budget < 0 || budget > 1440 {
			writeJSON(w, 400, map[string]string{"error": "预算应为 0 到 1440 分钟"})
			return
		}
	}
	tasks, review, err := m.studyLoad(now)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	_, end, _ := day.Bounds()
	// 提议只使用临时副本，不修改已采纳版本，也不让目标内容、学习笔记或私有卡片进入日程能力。
	candidate := agenda
	if preview != nil {
		base := domain.Plan{}
		if agenda.Plan != nil {
			base = *agenda.Plan
		}
		base.Dispatch = preview
		candidate.Plan = &base
	}
	// 首页只公开目标级的数量、定位与专注辅导核对所需的版本号，避免重复传输修订原稿、笔记和跳过原因。
	choices := []map[string]any{}
	// 计划保留采纳时任务快照，入口按当前路线弱引用解析。仅下发今日候选、已采纳任务和跨日会话用到的编号。
	proposal := candidate.Suggest(budget, goals, tasks)
	lookup := map[[2]string]domain.GoalRecord{}

	for _, g := range goals {
		if g.ID != "" && g.Goal.Status == "active" {
			done := 0
			for _, node := range g.Goal.Nodes {
				if node.Record != nil {
					lookup[[2]string{g.ID, node.ID}] = *node.Record
				}
				if agenda.FinishedNodes[[2]string{g.ID, node.ID}] {
					done++
				}
			}
			choices = append(choices, map[string]any{"done": done, "total": len(g.Goal.Nodes), "id": g.ID, "title": g.Goal.Title, "version": g.Version, "minutes": g.Goal.Minutes, "focus_mode": g.Goal.FocusMode})
		}
	}
	refs := map[string]domain.GoalRecord{}
	// collect 接收任务快照，将仍有对应步骤的记录索引到任务号，不改变原计划或派生评分。
	collect := func(task domain.Task) {
		if ref, ok := lookup[[2]string{task.Goal, task.Ref}]; ok && task.Kind == "route" {
			refs[task.ID] = ref
		}
	}
	for _, t := range proposal.Plan.Items {
		collect(t)
	}
	if agenda.Plan != nil {
		for _, t := range agenda.Plan.Items {
			collect(t)
		}
	}
	for _, session := range agenda.Sessions {
		if !session.Done {
			collect(session.Task)
		}
	}
	first := len(history) == 0 && len(goals) == 0 && m.Store.firstVisit()
	result := map[string]any{"action": agenda.NextAction(first, budget, review, history), "agenda": agenda, "proposal": proposal, "records": refs, "goals": choices, "calendar": broker.Available(m.Broker, previewStudySlot) && broker.Available(m.Broker, reserveStudySlot), "now": now.Unix(), "end": end.Unix()}
	// 已采纳的空计划代表明确选择。只给没有可安排内容的新建议附加诊断，不能据此覆盖已有计划。
	if len(proposal.Plan.Items) == 0 && len(proposal.Deferred) == 0 && (agenda.Plan == nil || q.Has("budget")) {
		result["empty_source"] = m.emptyStudySource(now)
	}
	if protect && access != nil {
		// 只有已核对工作区的今日视图需要区间去重。普通接口和已完成任务不额外暴露行为时间线。
		for _, session := range agenda.Sessions {
			if !session.Done && !agenda.Done[session.Task.ID] {
				session.Clock = session.ResumeIntervals()
			}
		}
		result["access"] = access
	}
	writeJSON(w, 200, result)
}

// handlePlanComparison 接收响应写入器 w 和核对请求 r，无返回值。历史恢复和本机草案复用同一只读入口，不写入学习事实。
// 与已采纳计划同一身份范围。纯在线宿主没有设备密钥时沿用宿主认证；提供身份范围的宿主必须精确匹配当前页面。
func (m *Module) handlePlanComparison(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	scope := r.Header.Get("X-Practice-Scope")
	access, err := m.accessFor(r)
	if err != nil || access != nil && access.Scope != scope || access == nil && scope != "" {
		writeJSON(w, 403, map[string]string{"error": "请回到原工作区核对计划"})
		return
	}
	var q domain.PlanComparison
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || len(q.Revision) > 128 || len(q.Version) != 64 {
		writeJSON(w, 400, map[string]string{"error": "请核对规划日、修订编号和草案格式"})
		return
	}
	// 先取时钟，再开启短只读事务，防止单连接宿主在事务内另取连接等待。自动刷新和同步不能将两个查询分隔到不同版本。
	now := m.now()
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err == nil {
		defer tx.Rollback()
		result, e := application.CompareStudyPlan(r.Context(), &Store{wb: m.Store.wb, tx: tx}, q, now)
		var conflict application.StudyConflict
		if errors.As(e, &conflict) {
			writeJSON(w, 409, map[string]string{"error": conflict.Error()})
			return
		}
		if e == nil && tx.Commit() == nil {
			writeJSON(w, 200, result)
			return
		}
	}
	writeJSON(w, 503, map[string]string{"error": "暂时无法核对计划，请保留原草案后重试"})
}
