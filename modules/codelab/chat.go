package codelab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
)

func (m *Module) handleListChatSessions(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "id")
	if _, err := m.Store.GetCodelabRepo(repoID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	items, err := m.Store.ListCodelabChatSessions(repoID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleCreateChatSession(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	_ = decodeJSON(r, &body)
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "新对话"
	}
	sess, err := m.Store.SaveCodelabChatSession(CodelabChatSession{
		RepoID: rp.ID,
		Commit: rp.Commit,
		Subdir: cleanSubdir(rp.Subdir),
		Title:  truncateRunes(title, 60),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, sess)
}

func (m *Module) handleRenameChatSession(w http.ResponseWriter, r *http.Request) {
	sess, err := m.Store.GetCodelabChatSession(chi.URLParam(r, "sessionId"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "会话不存在"})
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "标题不能为空"})
		return
	}
	sess.Title = truncateRunes(strings.TrimSpace(body.Title), 60)
	saved, err := m.Store.SaveCodelabChatSession(*sess)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteChatSession(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "sessionId")
	if err := m.Store.DeleteCodelabChatSession(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleListChatMessages(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	if _, err := m.Store.GetCodelabChatSession(sessionID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "会话不存在"})
		return
	}
	items, err := m.Store.ListCodelabChatMessages(sessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleSendChatMessage(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	sess, err := m.Store.GetCodelabChatSession(chi.URLParam(r, "sessionId"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "会话不存在"})
		return
	}
	rp, err := m.Store.GetCodelabRepo(sess.RepoID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	if rp.LocalDir == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仓库尚未克隆到本机"})
		return
	}

	var body struct {
		Content string     `json:"content"`
		Scope   *ChatScope `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Content) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息内容不能为空"})
		return
	}
	question := strings.TrimSpace(body.Content)
	scope := normalizeChatScope(body.Scope)

	var sse *sseWriter
	if wantsSSE(r) {
		sse = newSSEWriter(w)
	}
	fail := func(status int, msg string) {
		if sse != nil {
			sse.send("error", map[string]string{"error": msg})
			return
		}
		writeJSON(w, status, map[string]string{"error": msg})
	}
	emit := func(event string, data any) {
		if sse != nil {
			sse.send(event, data)
		}
	}

	// Load prior history before adding the new user turn.
	history, _ := m.Store.ListCodelabChatMessages(sess.ID)

	// Persist user message immediately so it survives disconnects.
	userMsg, err := m.Store.AddCodelabChatMessage(CodelabChatMessage{
		SessionID: sess.ID,
		RepoID:    rp.ID,
		Role:      "user",
		Content:   question,
		Scope:     scope,
	})
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	if sess.Title == "" || sess.Title == "新对话" {
		sess.Title = truncateRunes(question, 36)
	}
	if updated, err := m.Store.SaveCodelabChatSession(*sess); err == nil {
		sess = updated
	}
	m.emitChanged()

	emit("status", map[string]any{"phase": "profiling", "message": "正在载入仓库上下文..."})
	prof, err := m.getOrBuildProfile(rp, false)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	var goRes *AnalysisResult
	if prof.HasGoAnalysis {
		goRes, _ = m.getOrRunAnalysis(rp, false)
	}

	// Build scoped code snippet when the user attached a file/selection/route step.
	scopeCtx := m.buildChatScopeContext(rp, goRes, scope)

	// Run bounded multi-step repository exploration so the AI can read cross-file code.
	rounds := 4
	if scope != nil && scope.Mode != "" && scope.Mode != "repo" {
		rounds = 2
	}
	exploreTask := fmt.Sprintf("回答读者关于仓库的提问：%s", question)
	if scopeCtx != "" {
		exploreTask += "\n当前附带上下文：\n" + truncateRunes(scopeCtx, 2500)
	}
	exp, expErr := m.exploreRepo(r.Context(), rp, prof, goRes, exploreTask, defaultExploreBudget(rounds), emit)
	if expErr != nil && r.Context().Err() != nil {
		return
	}
	exploredCtx := ""
	var traces []ExploreTrace
	if exp != nil {
		exploredCtx = exp.Context
		traces = exp.Traces
	}

	emit("status", map[string]any{"phase": "generating", "message": "正在结合源码生成解答..."})

	// Assemble multi-turn messages (sliding window of last 10 historical messages).
	var aiMsgs []ai.Message
	startHist := max(0, len(history)-10)
	for _, h := range history[startHist:] {
		if h.Role != "user" && h.Role != "assistant" {
			continue
		}
		aiMsgs = append(aiMsgs, ai.Message{
			Role:    h.Role,
			Content: truncateRunes(h.Content, 3000),
		})
	}

	var curPrompt strings.Builder
	fmt.Fprintf(&curPrompt, "仓库：%s\n", rp.DisplayName)
	if scopeCtx != "" {
		fmt.Fprintf(&curPrompt, "\n当前聚焦代码上下文：\n%s\n", scopeCtx)
	}
	if exploredCtx != "" {
		fmt.Fprintf(&curPrompt, "\n本轮查阅到的仓库源码片段：\n%s\n", exploredCtx)
	}
	fmt.Fprintf(&curPrompt, "\n读者问题：%s\n\n请用清晰、严谨的中文 Markdown 解答。引用仓库文件时务必使用反引号包裹 `相对路径:行号` 或 `相对路径:起始行-结束行`（如 `cmd/main.go:42`），以便读者一键跳转源码。", question)
	aiMsgs = append(aiMsgs, ai.Message{Role: "user", Content: curPrompt.String()})

	sysPrompt := "你是全仓源码领读导师。严格依据提供的仓库画像、上下文和查阅到的真实源码回答问题，严禁编造不存在的文件或符号。" +
		"\n仓库概览：\n" + truncateRunes(formatProfileSummary(prof, goRes), 4500)

	res, err := m.AI.Stream(r.Context(), ai.Request{
		System:   sysPrompt,
		Messages: aiMsgs,
	}, func(delta string) {
		if delta != "" {
			emit("delta", map[string]string{"text": delta})
		}
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		fail(http.StatusBadGateway, err.Error())
		return
	}

	citations := extractValidatedCitations(res.Text, rp.LocalDir, rp.Subdir)
	assistantMsg, err := m.Store.AddCodelabChatMessage(CodelabChatMessage{
		SessionID:    sess.ID,
		RepoID:       rp.ID,
		Role:         "assistant",
		Content:      strings.TrimSpace(res.Text),
		Citations:    citations,
		TraceSummary: traces,
	})
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	if updated, err := m.Store.SaveCodelabChatSession(*sess); err == nil {
		sess = updated
	}
	m.emitChanged()

	donePayload := map[string]any{
		"session":           sess,
		"user_message":      userMsg,
		"assistant_message": assistantMsg,
	}
	if sse != nil {
		sse.send("done", donePayload)
		return
	}
	writeJSON(w, http.StatusOK, donePayload)
}

func normalizeChatScope(sc *ChatScope) *ChatScope {
	if sc == nil {
		return &ChatScope{Mode: "repo"}
	}
	out := *sc
	out.Mode = strings.TrimSpace(out.Mode)
	if out.Mode == "" {
		if out.File != "" && out.StartLine > 0 {
			out.Mode = "selection"
		} else if out.File != "" {
			out.Mode = "file"
		} else {
			out.Mode = "repo"
		}
	}
	out.File = normalizeRelPath(out.File)
	return &out
}

func (m *Module) buildChatScopeContext(rp *CodelabRepo, goRes *AnalysisResult, sc *ChatScope) string {
	if sc == nil || sc.Mode == "repo" || sc.File == "" {
		return ""
	}
	var sb strings.Builder
	if sc.Mode == "route_step" && sc.RouteGoal != "" {
		fmt.Fprintf(&sb, "当前导读路线：%s（第 %d 步：%s）\n", sc.RouteGoal, sc.StepIndex+1, sc.StepTitle)
	}
	if sc.StartLine >= 1 {
		end := max(sc.EndLine, sc.StartLine)
		fmt.Fprintf(&sb, "位置：%s:%d-%d\n", sc.File, sc.StartLine, end)
		if goRes != nil && strings.HasSuffix(strings.ToLower(sc.File), ".go") {
			sb.WriteString(BuildPrunedContext(goRes, rp.LocalDir, sc.File, sc.StartLine, end))
		} else {
			txt, _, _ := execReadFileRange(rp.LocalDir, sc.File, max(1, sc.StartLine-15), end+35)
			sb.WriteString(txt)
		}
	} else {
		fmt.Fprintf(&sb, "文件：%s\n", sc.File)
		sb.WriteString(BuildFileContext(goRes, rp.LocalDir, sc.File, 8000))
	}
	return sb.String()
}

var citationPattern = regexp.MustCompile("`?([A-Za-z0-9_./-]+\\.[A-Za-z0-9]{1,8}):(\\d+)(?:-(\\d+))?`?")

// extractValidatedCitations finds path:line references in an AI reply and keeps only those that
// exist in the repository tree.
func extractValidatedCitations(text, repoDir, subdir string) []ChatCitation {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	allFiles, _ := repoTree(repoDir)
	scoped := filterTreeBySubdir(allFiles, cleanSubdir(subdir))
	if len(scoped) == 0 {
		scoped = allFiles
	}
	exists := map[string]bool{}
	byBase := map[string][]string{}
	for _, f := range scoped {
		exists[f.Path] = true
		byBase[path.Base(f.Path)] = append(byBase[path.Base(f.Path)], f.Path)
	}
	// Also allow referencing any valid file in the repo if outside subdir.
	for _, f := range allFiles {
		if !exists[f.Path] {
			exists[f.Path] = true
		}
	}

	matches := citationPattern.FindAllStringSubmatch(text, -1)
	seen := map[string]bool{}
	var out []ChatCitation
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		rawPath := normalizeRelPath(m[1])
		resolved := ""
		if exists[rawPath] {
			resolved = rawPath
		} else if same := byBase[path.Base(rawPath)]; len(same) == 1 {
			resolved = same[0]
		}
		if resolved == "" {
			continue
		}
		startLn, _ := strconv.Atoi(m[2])
		endLn := 0
		if len(m) >= 4 && m[3] != "" {
			endLn, _ = strconv.Atoi(m[3])
		}
		if startLn < 1 {
			startLn = 1
		}
		if endLn < startLn {
			endLn = 0
		}
		key := fmt.Sprintf("%s:%d-%d", resolved, startLn, endLn)
		if seen[key] {
			continue
		}
		seen[key] = true
		label := fmt.Sprintf("%s:%d", resolved, startLn)
		if endLn > startLn {
			label = fmt.Sprintf("%s:%d-%d", resolved, startLn, endLn)
		}
		out = append(out, ChatCitation{
			Path:      resolved,
			StartLine: startLn,
			EndLine:   endLn,
			Label:     label,
		})
		if len(out) >= 16 {
			break
		}
	}
	return out
}
