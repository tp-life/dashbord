// 项目助手只在用户核对来源和文本后才启动模型流。预览与发送共用同一组来源读取器。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
)

// aiSSE 封装已通过授权的流式响应。
type aiSSE struct {
	w http.ResponseWriter
	f http.Flusher
}

// startAISSE 接受 HTTP 响应，返回已启动的事件流。不支持刷新时写入错误并返回 nil。
func startAISSE(w http.ResponseWriter) *aiSSE {
	f, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &aiSSE{w: w, f: f}
}

// Send 将可编码的事件值 v（any）写入流，无返回值。断开连接后由请求上下文终止上游调用。
func (e *aiSSE) Send(v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", b)
	e.f.Flush()
}

// Delta 接收模型增量文本（string）并写入流，无返回值，写入失败不重放。
func (e *aiSSE) Delta(s string) { e.Send(map[string]string{"delta": s}) }

// Finish 接收模型结果与可空错误，发送完成状态，无返回值。取消时静默结束，禁止回显上游错误正文。
func (e *aiSSE) Finish(res ai.Result, err error) {
	if err != nil {
		if errors.Is(err, errAIContext) {
			e.Send(map[string]string{"error": "授权或资料已变化，本次生成已停止，请重新预览"})
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		e.Send(map[string]string{"error": "模型请求失败，请检查配置或稍后重试"})
		return
	}
	e.Send(map[string]any{"done": true, "model": res.Model})
}

// mountAI 接收 chi 路由器并注册项目助手，无返回值。独立预览路由避免旧服务器忽略参数后直接发送。
func (m *Module) mountAI(r chi.Router) {
	r.Get("/projects-hub/{id}/handoff-templates", m.handleBriefTemplates)
	r.Post("/projects-hub/{id}/handoff-templates", m.handleBriefTemplates)
	r.Get("/projects-hub/ai/status", m.handleAIStatus)
	r.Post("/projects-hub/{id}/tasks/{tid}/handoff/materials", m.handleAssistantCandidates)
	r.Post("/projects-hub/{id}/tasks/{tid}/handoff/{operation}", m.handleHandoff)
	r.Get("/projects-hub/{id}/ai/policy", m.handleAIPolicy)
	r.Post("/projects-hub/{id}/ai/stop", m.handleAIStop)
	r.Post("/projects-hub/{id}/ai/policy", m.handleAIPolicy)
	r.Get("/projects-hub/{id}/ai/context", m.handleAIContext)
	r.Post("/projects-hub/{id}/ai/materials", m.handleAssistantCandidates)
	r.Post("/projects-hub/{id}/ai/commits", m.handleAssistantCommits)
	r.Post("/projects-hub/{id}/ai/commit-files", m.handleAssistantFiles)
	r.Post("/projects-hub/{id}/ai/ask/preview", m.handleAIAsk)
	r.Post("/projects-hub/{id}/ai/ask", m.handleAIAsk)
	r.Post("/projects-hub/{id}/ai/report-polish/preview", m.handleReportPolish)
	r.Post("/projects-hub/{id}/ai/report-polish", m.handleReportPolish)
	r.Post("/projects-hub/{id}/ai/commit-message", m.handleAICommitMessage)
	r.Post("/projects-hub/{id}/ai/commit-message/preview", m.handleAICommitMessage)
	r.Post("/projects-hub/{id}/ai/diagnose", m.handleAIDiagnose)
	r.Post("/projects-hub/{id}/ai/diagnose/preview", m.handleAIDiagnose)
	r.Post("/projects-hub/{id}/ai/decompose-plan", m.handleAIDecomposePlan)
	r.Post("/projects-hub/{id}/ai/decompose-plan/preview", m.handleAIDecomposePlan)
	r.Post("/projects-hub/{id}/ai/summary", m.handleAISummary)
	r.Post("/projects-hub/{id}/ai/summary/preview", m.handleAISummary)
}

// requireAI 接收 HTTP 响应与请求，返回是否允许采集上下文。先检查身份与项目限制，失败时不读取仓库或远端日志。
func (m *Module) requireAI(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if m.aiOwner(r) == "" || !m.st.allowsAI(r.Context(), chi.URLParam(r, "id")) {
		writeErr(w, 403, errors.New("项目不可用或已禁止 AI 使用"))
		return false
	}
	if m.AI == nil || !m.AI.Configured() {
		writeErr(w, http.StatusPreconditionFailed, errors.New("尚未配置 AI 模型，请先前往面板设置 › AI 进行配置"))
		return false
	}
	return true
}

// handleAIStatus 接收 HTTP 响应与请求，仅写出配置状态，无返回值或凭据，读取失败视作不可用。
func (m *Module) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": m.AI != nil && m.AI.Configured(),
	})
}

// tailUTF8 接收合法文本和正数字节预算，返回保留完整字符的尾部片段及截断标记，无异常。
func tailUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := s[len(s)-maxBytes:]
	// 避开被截断的多字节字符，确保预览与实际 JSON 编码一致。
	for i := 0; i < len(cut) && i < 4; i++ {
		if (cut[i] & 0xC0) != 0x80 {
			return "...(前文已截断)\n" + cut[i:]
		}
	}
	return "...(前文已截断)\n" + cut
}

// handleAICommitMessage 接收 HTTP 响应与请求，读取本项目允许的文件并预览或生成提交说明。无返回值，来源无效时写出错误。
func (m *Module) handleAICommitMessage(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w, r) {
		return
	}
	var in struct {
		Confirmation string   `json:"confirmation"`
		Files        []string `json:"files"`
		Style        string   `json:"style"` // conventional | plain
		Lang         string   `json:"lang"`  // zh | en
	}
	if !decode(w, r, &in) {
		return
	}
	r, permit := m.beginAIRead(w, r, "commit-message", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	if in.Style == "" {
		in.Style = "conventional"
	}
	if in.Lang == "" {
		in.Lang = "zh"
	}

	changes, files, err := aiChanges(r.Context(), dir, in.Files)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	scope := aiScope{aiReadPermit: permit, source: dir, files: files, selected: in.Files}
	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s\n%s", p.Name, changes)

	langHint := "使用简洁准确的中文"
	if in.Lang == "en" {
		langHint = "Write in concise, idiomatic English"
	}
	styleHint := "遵循 Conventional Commits 格式（如 feat(scope): ... / fix: ... / refactor: ...），第一行不超过 72 字符，必要时隔一行给出 2-4 条要点。"
	if in.Style == "plain" {
		styleHint = "不使用前缀标签，直接输出一行精炼的主题，必要时隔一行给出要点。"
	}

	m.streamAI(w, r, p.ID, scope, ai.Request{
		System: fmt.Sprintf("你是一位资深工程师，负责根据 Git diff 生成高质量 Commit Message。%s。%s。直接输出 Commit Message 正文，不要包裹 Markdown 代码块，不要附加解释。", langHint, styleHint),
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 400,
	})
}

// handleAIDiagnose 接收 HTTP 响应与请求，按项目和运行标识重新取日志。无返回值，缺失、跨项目或不完整的来源直接拒绝。
func (m *Module) handleAIDiagnose(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w, r) {
		return
	}
	var in struct {
		Confirmation string `json:"confirmation"`
		Source       string `json:"source"`
		// 选段使用独立来源值，旧服务不认识时必须拒绝，不能静默退回整个日志尾部。
		LogSource   string                 `json:"log_source,omitempty"`
		LogRevision string                 `json:"log_revision,omitempty"`
		Lines       *disclosure.CILogRange `json:"lines,omitempty"`
		RunID       string                 `json:"run_id"`
		JobID       int64                  `json:"job_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	r, permit := m.beginAIRead(w, r, "diagnose", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	// 请求只标识来源，命令、标题和客户端缓存的日志均不可信。先校验归属，再读运行缓冲区。
	var logText, source string
	var truncated bool
	scope := aiScope{aiReadPermit: permit}
	if in.Source != "ci-lines" && (in.Lines != nil || in.LogSource != "" || in.LogRevision != "") {
		writeErr(w, 400, errors.New("日志选段必须单独核对"))
		return
	}
	switch {
	case in.Source == "script" && in.RunID != "":
		m.runs.mu.Lock()
		run := m.runs.byID[in.RunID]
		m.runs.mu.Unlock()
		if run == nil || run.snapshot().ProjectID != p.ID || run.binding != "" && run.binding != p.LocalDir {
			writeErr(w, 404, errors.New("找不到本项目运行记录"))
			return
		}
		// 新运行只允许诊断和界面相同的脱敏流。旧记录保留原有的全量过滤与截断拒绝规则。
		if run.directory != nil {
			state, safe, _, cut := run.consoleOutput(0)
			if state.Status == "running" {
				writeErr(w, 409, errors.New("请等待任务结束再诊断"))
				return
			}
			logText, truncated = safe, cut
		} else {
			logText, _, truncated = run.output(0)
		}
		source = "script/" + in.RunID
	case in.Source == "ci-lines" && in.JobID > 0 && in.RunID == "":
		if in.Lines == nil || !in.Lines.Valid() || len(in.LogRevision) != 64 || len(in.LogSource) != 64 {
			writeErr(w, 400, errors.New("请重新选择日志与连续行范围"))
			return
		}
		snapshot, remote, readErr := m.readJobSnapshot(r.Context(), p, in.LogSource, in.JobID)
		if readErr != nil || snapshot.Revision != in.LogRevision {
			writeErr(w, 409, errCILogChanged)
			return
		}
		logText, err = in.Lines.Excerpt(snapshot.Log, snapshot.Truncated)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		source = fmt.Sprintf("ci/%d · 第 %d–%d 行", in.JobID, in.Lines.From, in.Lines.To)
		// recheck 接收 ctx（已登记停止的模型上下文），返回身份及平台授权是否保持一致。
		// 发送阶段已经重新下载并核对整份日志。配置读取期间只再核对本机授权，避免替换已展示的选段。
		scope.recheck = func(ctx context.Context) bool {
			return m.currentLogSource(ctx, p.ID, in.LogSource, remote) && permit.valid(ctx, m, m.aiOwner(r), p.ID, permit.policy)
		}
	case in.Source == "ci":
		// 旧客户端没有提供快照和行号。保留明确的升级提示，防止凭同号作业读取另一份日志。
		writeErr(w, 409, errors.New("请刷新页面并选择需要诊断的日志行"))
		return
	default:
		writeErr(w, 400, errors.New("请选择本项目的脚本或 CI 作业"))
		return
	}
	// 缓冲区或上游丢失开头时无法判断片段是否属于多行密钥，禁止从中间截取再外发。
	if err != nil || truncated || strings.TrimSpace(logText) == "" {
		writeErr(w, 400, errors.New("日志缺失或已截断，无法安全诊断"))
		return
	}
	scope.source = fmt.Sprintf("%s/%s/%x", source, in.LogRevision, sha256.Sum256([]byte(logText)))
	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s\n来源：%s\n失败日志：\n%s", p.Name, source, boundedAIText(logText, 16000, true))

	m.streamAI(w, r, p.ID, scope, ai.Request{
		System: "你是一位经验丰富的全栈与 DevOps 排障专家。请用中文简明扼要地分析下方构建/测试/CI 失败日志，按固定结构输出：\n1. **直接原因**：定位到具体的报错行、文件或依赖。\n2. **排查与修复建议**：给出可直接执行的 1-3 条修复步骤或命令。\n避免空泛套话。",
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 900,
	})
}

// DecomposedTask 是尚未经过用户确认的任务草稿。
type DecomposedTask struct {
	Title            string `json:"title"`
	Description      string `json:"description"`
	Priority         int    `json:"priority"`
	SuggestedDueDays int    `json:"suggested_due_days,omitempty"`
}

// handleAIDecomposePlan 接收 HTTP 响应与请求，预览或输出待人工审核的任务，绝不直接写库。无返回值，模型或解析失败写出错误。
func (m *Module) handleAIDecomposePlan(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w, r) {
		return
	}
	var in struct {
		Confirmation string `json:"confirmation"`
		Prompt       string `json:"prompt"`
		MilestoneID  string `json:"milestone_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	r, permit := m.beginAIRead(w, r, "decompose-plan", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请输入需求或目标描述"))
		return
	}

	// 列表查询本身不接收请求上下文，上一项取材被停止时不得再开始下一项。
	if r.Context().Err() != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	existingTasks, err := m.st.ListTasks(TaskFilter{ProjectID: p.ID, Open: true})
	if err != nil {
		writeErr(w, http.StatusConflict, errAIContext)
		return
	}
	var existingTitles []string
	for _, t := range existingTasks {
		if len(existingTitles) >= 20 {
			break
		}
		existingTitles = append(existingTitles, fmt.Sprintf("#%d %s", t.Number, t.Title))
	}
	scope := aiScope{aiReadPermit: permit, source: in.MilestoneID}
	msTitle := ""
	if in.MilestoneID != "" {
		// 指定的里程碑不可见时不能擅自改为项目级拆解。仅读取当前项目的目标标题与版本，避免遍历无关里程碑。
		title, version, err := m.st.aiMilestone(r.Context(), p.ID, in.MilestoneID)
		if err != nil {
			writeErr(w, http.StatusConflict, errAIContext)
			return
		}
		msTitle = title
		scope.source = timelineHash([]string{in.MilestoneID, version.UTC().Format(time.RFC3339Nano)})
		// recheck 接收 ctx（context.Context，模型请求），返回目标是否仍可用。回收、重建和读取失败都使候选失效。
		scope.recheck = func(ctx context.Context) bool {
			current, at, err := m.st.aiMilestone(ctx, p.ID, in.MilestoneID)
			return err == nil && current == title && at.Equal(version)
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s\n", p.Name)
	if p.Description != "" {
		fmt.Fprintf(&sb, "简介：%s\n", p.Description)
	}
	if msTitle != "" {
		fmt.Fprintf(&sb, "目标里程碑：%s\n", msTitle)
	}
	if len(existingTitles) > 0 {
		fmt.Fprintf(&sb, "已有未完成任务（避免重复）：\n- %s\n", strings.Join(existingTitles, "\n- "))
	}
	fmt.Fprintf(&sb, "\n需求描述：\n%s\n", prompt)

	req := ai.Request{
		System: `你是资深研发项目经理。请把用户的需求拆解为 3-10 个可执行、粒度适中的看板任务，严格只输出 JSON 数组，不要输出任何额外文字或 Markdown 围栏。
每个元素结构：
{"title":"简短明确的动词开头标题","description":"验收标准或实现要点（1-2句）","priority":0|1|2|3,"suggested_due_days":正整数或0}
其中 priority：0无、1低、2中、3高；suggested_due_days 表示从今天起建议几天内完成（0 表示不设截止日）。`,
		Messages:  []ai.Message{{Role: "user", Content: sb.String()}},
		MaxTokens: 1400,
	}
	client := m.reviewAI(w, r, p.ID, scope, &req)
	if client == nil {
		return
	}
	// 使用与问答相同的本机等待和字节上限。模型可能忽略取消，只有原身份与项目版本仍然有效时才能交付候选。
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	result, err := completedAIText(ctx, client, req, 64000)
	if (scope.recheck != nil && !scope.recheck(ctx)) || !permit.current(r, m) {
		writeErr(w, http.StatusConflict, errAIContext)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, errors.New("模型请求失败，请稍后重试"))
		return
	}

	tasks, perr := parseDecomposedTasks(result)
	if perr != nil {
		writeErr(w, http.StatusBadGateway, errors.New("AI 返回格式解析失败，请重试"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// aiMilestone 按 ctx（context.Context，取材请求）、project 和 id（string，项目与里程碑标识）读取标题及版本。
// 单次主键查询使用当前可见视图，不跨模型请求持锁。缺失、跨项目、回收、取消或数据库不可读均返回错误。
func (s *Store) aiMilestone(ctx context.Context, project, id string) (string, time.Time, error) {
	var title string
	var updated time.Time
	err := s.db.QueryRowContext(ctx, "SELECT title,updated_at FROM projects_live_milestones WHERE project_id=? AND id=?", project, id).Scan(&title, &updated)
	return title, updated, err
}

// parseDecomposedTasks 接收模型原文（string），返回整理后的建议任务切片。格式错误或无可用任务时返回错误。
func parseDecomposedTasks(raw string) ([]DecomposedTask, error) {
	s := strings.TrimSpace(raw)
	// 容忍模型添加代码围栏，只解析任务数组。
	if idx := strings.Index(s, "["); idx >= 0 {
		if end := strings.LastIndex(s, "]"); end > idx {
			s = s[idx : end+1]
		}
	}
	var out []DecomposedTask
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	clean := make([]DecomposedTask, 0, len(out))
	for _, t := range out {
		t.Title = strings.TrimSpace(t.Title)
		if t.Title == "" {
			continue
		}
		if t.Priority < 0 {
			t.Priority = 0
		}
		if t.Priority > 3 {
			t.Priority = 3
		}
		if t.SuggestedDueDays < 0 {
			t.SuggestedDueDays = 0
		}
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		return nil, errors.New("未拆解出有效任务")
	}
	return clean, nil
}

// handleAISummary 接收 HTTP 响应与请求，从当前项目读取区间内的提交与计划。无返回值，模型或授权错误经 HTTP 返回。
func (m *Module) handleAISummary(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w, r) {
		return
	}
	var in struct {
		Confirmation string `json:"confirmation"`
		Days         int    `json:"days"` // 默认最近七天
	}
	if !decode(w, r, &in) {
		return
	}
	r, permit := m.beginAIRead(w, r, "summary", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if in.Days <= 0 || in.Days > 90 {
		in.Days = 7
	}
	scope := aiScope{aiReadPermit: permit, source: fmt.Sprint(in.Days)}
	cutoff := time.Now().AddDate(0, 0, -in.Days)

	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s\n统计区间：最近 %d 天（%s ~ %s）\n", p.Name, in.Days, cutoff.Format("2006-01-02"), time.Now().Format("2006-01-02"))
	if p.Description != "" {
		fmt.Fprintf(&sb, "简介：%s\n", p.Description)
	}

	if dir := expandHome(p.LocalDir); dir != "" {
		if commits, cerr := gitLog(r.Context(), dir, "HEAD", 0, 80); cerr == nil {
			var recent []string
			for _, c := range commits {
				if c.At.Before(cutoff) {
					continue
				}
				recent = append(recent, fmt.Sprintf("- %s (%s)", c.Subject, c.At.Format("01-02")))
				if len(recent) >= 40 {
					break
				}
			}
			if len(recent) > 0 {
				fmt.Fprintf(&sb, "\n区间提交记录（%d 条）：\n%s\n", len(recent), strings.Join(recent, "\n"))
			}
		}
	}

	// 列表查询本身不接收请求上下文，上一项取材被停止时不得再开始下一项。
	if r.Context().Err() != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	if tasks, terr := m.st.ListTasks(TaskFilter{ProjectID: p.ID}); terr == nil {
		var doneRecent, doing, overdue []string
		now := time.Now()
		for _, t := range tasks {
			switch t.Status {
			case TaskDone:
				if t.EndReason == "" && t.DoneAt != nil && !t.DoneAt.Before(cutoff) {
					doneRecent = append(doneRecent, fmt.Sprintf("- #%d %s", t.Number, t.Title))
				}
			case TaskDoing:
				doing = append(doing, fmt.Sprintf("- #%d %s", t.Number, t.Title))
			case TaskTodo:
				if t.DueAt != nil && t.DueAt.Before(now) {
					overdue = append(overdue, fmt.Sprintf("- #%d %s（截止 %s）", t.Number, t.Title, t.DueAt.Format("01-02")))
				}
			}
		}
		if len(doneRecent) > 0 {
			fmt.Fprintf(&sb, "\n区间已完成任务：\n%s\n", strings.Join(doneRecent, "\n"))
		}
		if len(doing) > 0 {
			fmt.Fprintf(&sb, "\n当前进行中任务：\n%s\n", strings.Join(doing, "\n"))
		}
		if len(overdue) > 0 {
			fmt.Fprintf(&sb, "\n逾期未完成任务：\n%s\n", strings.Join(overdue, "\n"))
		}
	}

	// 列表查询本身不接收请求上下文，上一项取材被停止时不得再开始下一项。
	if r.Context().Err() != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	if ms, merr := m.st.ListMilestones(p.ID); merr == nil && len(ms) > 0 {
		var msLines []string
		for _, mi := range ms {
			state := "进行中"
			if mi.Done {
				state = "已完成"
			}
			due := "未定日期"
			if mi.DueAt != nil {
				due = mi.DueAt.Format("2006-01-02")
			}
			msLines = append(msLines, fmt.Sprintf("- %s（%s · 截止 %s）", mi.Title, state, due))
		}
		fmt.Fprintf(&sb, "\n里程碑：\n%s\n", strings.Join(msLines, "\n"))
	}

	m.streamAI(w, r, p.ID, scope, ai.Request{
		System: fmt.Sprintf("你是一位研发负责人助手。请基于下方项目的真实提交记录、任务与里程碑，生成一份结构清晰、可直接归档到项目笔记的 Markdown 进展摘要（标题包含日期范围 %s ~ %s），包含：\n- **核心进展**（合并归纳同类提交与已完成任务，不要逐条复读 commit）\n- **进行中与下步计划**\n- **风险或阻塞**（如逾期任务，若无则省略）\n语言简洁务实，使用中文。", cutoff.Format("2006-01-02"), time.Now().Format("2006-01-02")),
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 1200,
	})
}
