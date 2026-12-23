package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
)

type aiSSE struct {
	w http.ResponseWriter
	f http.Flusher
}

func startAISSE(w http.ResponseWriter) *aiSSE {
	f, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &aiSSE{w: w, f: f}
}

func (e *aiSSE) Send(v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", b)
	e.f.Flush()
}

func (e *aiSSE) Delta(s string) { e.Send(map[string]string{"delta": s}) }

func (e *aiSSE) Finish(res ai.Result, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		e.Send(map[string]string{"error": err.Error()})
		return
	}
	e.Send(map[string]any{"done": true, "model": res.Model})
}

func (m *Module) mountAI(r chi.Router) {
	r.Get("/projects-hub/ai/status", m.handleAIStatus)
	r.Post("/projects-hub/{id}/ai/commit-message", m.handleAICommitMessage)
	r.Post("/projects-hub/{id}/ai/diagnose", m.handleAIDiagnose)
	r.Post("/projects-hub/{id}/ai/decompose-plan", m.handleAIDecomposePlan)
	r.Post("/projects-hub/{id}/ai/summary", m.handleAISummary)
}

func (m *Module) requireAI(w http.ResponseWriter) bool {
	if m.AI == nil || !m.AI.Configured() {
		writeErr(w, http.StatusPreconditionFailed, errors.New("尚未配置 AI 模型，请先前往面板设置 › AI 进行配置"))
		return false
	}
	return true
}

func (m *Module) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": m.AI != nil && m.AI.Configured(),
	})
}

func tailUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := s[len(s)-maxBytes:]
	// Advance past any partial UTF-8 lead/continuation rune at the front.
	for i := 0; i < len(cut) && i < 4; i++ {
		if (cut[i] & 0xC0) != 0x80 {
			return "...(前文已截断)\n" + cut[i:]
		}
	}
	return "...(前文已截断)\n" + cut
}

func (m *Module) handleAICommitMessage(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w) {
		return
	}
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Style string `json:"style"` // conventional | plain
		Lang  string `json:"lang"`  // zh | en
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	if in.Style == "" {
		in.Style = "conventional"
	}
	if in.Lang == "" {
		in.Lang = "zh"
	}

	ctx := r.Context()
	stat, _ := runGit(ctx, dir, "diff", "--cached", "--stat")
	diff, _ := runGit(ctx, dir, "diff", "--cached")
	sourceLabel := "已暂存改动（staged）"
	if strings.TrimSpace(string(diff)) == "" {
		stat, _ = runGit(ctx, dir, "diff", "--stat")
		diff, _ = runGit(ctx, dir, "diff")
		sourceLabel = "工作区未暂存改动（unstaged）"
	}
	st, _ := gitStatus(ctx, dir)
	var untracked []string
	if st != nil {
		for _, f := range st.Files {
			if f.Kind == "untracked" {
				untracked = append(untracked, f.Path)
			}
		}
	}
	if strings.TrimSpace(string(diff)) == "" && len(untracked) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("当前没有可用于生成提交说明的代码改动"))
		return
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s\n范围：%s\n", p.Name, sourceLabel)
	if len(stat) > 0 {
		fmt.Fprintf(&sb, "\n文件统计：\n%s\n", truncUTF8(string(stat), 2048))
	}
	if len(untracked) > 0 {
		fmt.Fprintf(&sb, "\n未跟踪的新文件：%s\n", strings.Join(untracked, ", "))
	}
	if len(diff) > 0 {
		fmt.Fprintf(&sb, "\nDiff：\n%s\n", truncUTF8(string(diff), 14000))
	}

	langHint := "使用简洁准确的中文"
	if in.Lang == "en" {
		langHint = "Write in concise, idiomatic English"
	}
	styleHint := "遵循 Conventional Commits 格式（如 feat(scope): ... / fix: ... / refactor: ...），第一行不超过 72 字符，必要时隔一行给出 2-4 条要点。"
	if in.Style == "plain" {
		styleHint = "不使用前缀标签，直接输出一行精炼的主题，必要时隔一行给出要点。"
	}

	sse := startAISSE(w)
	res, err := m.AI.Stream(ctx, ai.Request{
		System: fmt.Sprintf("你是一位资深工程师，负责根据 Git diff 生成高质量 Commit Message。%s。%s。直接输出 Commit Message 正文，不要包裹 Markdown 代码块，不要附加解释。", langHint, styleHint),
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 400,
	}, sse.Delta)
	sse.Finish(res, err)
}

func (m *Module) handleAIDiagnose(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w) {
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Source  string `json:"source"` // ci | script
		RunID   string `json:"run_id"`
		JobID   int64  `json:"job_id"`
		Title   string `json:"title"`
		Command string `json:"command"`
		LogTail string `json:"log_tail"`
	}
	if !decode(w, r, &in) {
		return
	}

	logText := strings.TrimSpace(in.LogTail)
	title := strings.TrimSpace(in.Title)
	command := strings.TrimSpace(in.Command)

	if logText == "" && in.Source == "script" && in.RunID != "" {
		m.runs.mu.Lock()
		run := m.runs.byID[in.RunID]
		m.runs.mu.Unlock()
		if run != nil {
			out, _, _ := run.output(0)
			logText = out
			snap := run.snapshot()
			if title == "" {
				title = snap.Name
			}
			if command == "" {
				command = snap.Command
			}
		}
	}
	if logText == "" && in.Source == "ci" && in.JobID > 0 {
		if raw, _, lerr := m.fetchCIJobLog(r.Context(), p, in.JobID); lerr == nil {
			logText = raw
		}
	}
	if strings.TrimSpace(logText) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("没有可供诊断的日志内容"))
		return
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "项目：%s（%s）\n来源：%s\n", p.Name, p.ServiceType, in.Source)
	if title != "" {
		fmt.Fprintf(&sb, "任务：%s\n", title)
	}
	if command != "" {
		fmt.Fprintf(&sb, "命令：%s\n", command)
	}
	fmt.Fprintf(&sb, "\n失败日志（尾部关键片段）：\n```\n%s\n```\n", tailUTF8(logText, 16000))

	sse := startAISSE(w)
	res, err := m.AI.Stream(r.Context(), ai.Request{
		System: "你是一位经验丰富的全栈与 DevOps 排障专家。请用中文简明扼要地分析下方构建/测试/CI 失败日志，按固定结构输出：\n1. **直接原因**：定位到具体的报错行、文件或依赖。\n2. **排查与修复建议**：给出可直接执行的 1-3 条修复步骤或命令。\n避免空泛套话。",
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 900,
	}, sse.Delta)
	sse.Finish(res, err)
}

func (m *Module) fetchCIJobLog(ctx context.Context, p *Project, jobID int64) (string, bool, error) {
	rr := m.resolveProjectRemote(ctx, p)
	if rr.Provider == GitProviderGitLab {
		return m.gitlabJobLog(ctx, rr, jobID)
	}
	if strings.TrimSpace(p.GithubRepo) != "" {
		return m.gh.jobLog(ctx, p.GithubRepo, jobID)
	}
	return "", false, errors.New("未关联 CI 仓库")
}

// DecomposedTask is one AI-suggested task returned before the user confirms creation.
type DecomposedTask struct {
	Title            string `json:"title"`
	Description      string `json:"description"`
	Priority         int    `json:"priority"`
	SuggestedDueDays int    `json:"suggested_due_days,omitempty"`
}

func (m *Module) handleAIDecomposePlan(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w) {
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Prompt      string `json:"prompt"`
		MilestoneID string `json:"milestone_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请输入需求或目标描述"))
		return
	}

	existingTasks, _ := m.st.ListTasks(TaskFilter{ProjectID: p.ID, Open: true})
	var existingTitles []string
	for _, t := range existingTasks {
		if len(existingTitles) >= 20 {
			break
		}
		existingTitles = append(existingTitles, fmt.Sprintf("#%d %s", t.Number, t.Title))
	}
	msTitle := ""
	if in.MilestoneID != "" {
		if ms, merr := m.st.ListMilestones(p.ID); merr == nil {
			for _, mi := range ms {
				if mi.ID == in.MilestoneID {
					msTitle = mi.Title
					break
				}
			}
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

	var buf strings.Builder
	_, err = m.AI.Stream(r.Context(), ai.Request{
		System: `你是资深研发项目经理。请把用户的需求拆解为 3-10 个可执行、粒度适中的看板任务，严格只输出 JSON 数组，不要输出任何额外文字或 Markdown 围栏。
每个元素结构：
{"title":"简短明确的动词开头标题","description":"验收标准或实现要点（1-2句）","priority":0|1|2|3,"suggested_due_days":正整数或0}
其中 priority：0无、1低、2中、3高；suggested_due_days 表示从今天起建议几天内完成（0 表示不设截止日）。`,
		Messages:  []ai.Message{{Role: "user", Content: sb.String()}},
		MaxTokens: 1400,
	}, func(delta string) { buf.WriteString(delta) })
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}

	tasks, perr := parseDecomposedTasks(buf.String())
	if perr != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("AI 返回格式解析失败，请重试：%w", perr))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func parseDecomposedTasks(raw string) ([]DecomposedTask, error) {
	s := strings.TrimSpace(raw)
	// Strip optional ```json ... ``` fence.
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

func (m *Module) handleAISummary(w http.ResponseWriter, r *http.Request) {
	if !m.requireAI(w) {
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Days int `json:"days"` // default 7
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	if in.Days <= 0 || in.Days > 90 {
		in.Days = 7
	}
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
				recent = append(recent, fmt.Sprintf("- %s (%s, %s)", c.Subject, c.Author, c.At.Format("01-02")))
				if len(recent) >= 40 {
					break
				}
			}
			if len(recent) > 0 {
				fmt.Fprintf(&sb, "\n区间提交记录（%d 条）：\n%s\n", len(recent), strings.Join(recent, "\n"))
			}
		}
	}

	if tasks, terr := m.st.ListTasks(TaskFilter{ProjectID: p.ID}); terr == nil {
		var doneRecent, doing, overdue []string
		now := time.Now()
		for _, t := range tasks {
			switch t.Status {
			case TaskDone:
				if t.DoneAt != nil && !t.DoneAt.Before(cutoff) {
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

	sse := startAISSE(w)
	res, err := m.AI.Stream(r.Context(), ai.Request{
		System: fmt.Sprintf("你是一位研发负责人助手。请基于下方项目的真实提交记录、任务与里程碑，生成一份结构清晰、可直接归档到项目笔记的 Markdown 进展摘要（标题包含日期范围 %s ~ %s），包含：\n- **核心进展**（合并归纳同类提交与已完成任务，不要逐条复读 commit）\n- **进行中与下步计划**\n- **风险或阻塞**（如逾期任务，若无则省略）\n语言简洁务实，使用中文。", cutoff.Format("2006-01-02"), time.Now().Format("2006-01-02")),
		Messages: []ai.Message{
			{Role: "user", Content: sb.String()},
		},
		MaxTokens: 1200,
	}, sse.Delta)
	sse.Finish(res, err)
}
