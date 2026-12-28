// Package copilot implements F5's Workbench-wide Personal Knowledge Copilot:
// a provider-agnostic bounded JSON tool-exploration loop over ToolRegistry (default read-only),
// SSE streaming with validated UiLink entity citations, interactive write-action approval lists,
// and local-only conversation history in cache.db (never synced).
package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	wbai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
)

const (
	DefaultMaxRounds       = 4
	DefaultMaxCallsPerTurn = 3
	DefaultMaxContextRunes = 32000
)

type Session struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	ModelOverride string    `json:"model_override,omitempty"`
	Pinned        bool      `json:"pinned,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type Trace struct {
	Tool         string `json:"tool"`
	Module       string `json:"module,omitempty"`
	Summary      string `json:"summary"`
	DurationMs   int64  `json:"duration_ms"`
	DeniedReason string `json:"denied_reason,omitempty"`
}

type Citation struct {
	Entity search.EntityRef `json:"entity"`
	Label  string           `json:"label"`
	Link   search.UiLink    `json:"link"`
}

type ProposedAction struct {
	ID      string          `json:"id"`
	Tool    string          `json:"tool"`
	Title   string          `json:"title"`
	Args    json.RawMessage `json:"args"`
	Status  string          `json:"status"` // "pending" | "executed" | "failed"
	Error   string          `json:"error,omitempty"`
	Result  any             `json:"result,omitempty"`
}

type PageContext struct {
	Module string `json:"module,omitempty"`
	Type   string `json:"type,omitempty"`
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
}

type Message struct {
	ID              string           `json:"id"`
	SessionID       string           `json:"session_id"`
	Role            string           `json:"role"`
	Content         string           `json:"content"`
	Context         *PageContext     `json:"context,omitempty"`
	Traces          []Trace          `json:"traces,omitempty"`
	Citations       []Citation       `json:"citations,omitempty"`
	ProposedActions []ProposedAction `json:"proposed_actions,omitempty"`
	CreatedAt       time.Time        `json:"created_at"`
}

type Module struct {
	st    *store.Store
	aiSvc *wbai.Service
	reg   *toolregistry.Registry
}

func New(st *store.Store, aiSvc *wbai.Service, reg *toolregistry.Registry) *Module {
	return &Module{st: st, aiSvc: aiSvc, reg: reg}
}

func (m *Module) ID() string   { return "copilot" }
func (m *Module) Close() error { return nil }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "全域知识副驾驶",
		Description:     "基于受控多步探索循环的全工作台 AI 副驾驶（对话仅存本机，写操作需用户显式确认）",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/copilot/sessions", m.handleListSessions)
	r.Post("/copilot/sessions", m.handleCreateSession)
	r.Delete("/copilot/sessions/{id}", m.handleDeleteSession)
	r.Get("/copilot/sessions/{id}/messages", m.handleListMessages)
	r.Post("/copilot/sessions/{id}/chat", m.handleChat)
	r.Post("/copilot/messages/{id}/actions/execute", m.handleExecuteActions)
}

func (m *Module) ListSessions() ([]Session, error) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return []Session{}, nil
	}
	rows, err := cdb.Query(`SELECT id, title, model_override, pinned, created_at, updated_at FROM copilot_sessions ORDER BY pinned DESC, updated_at DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var s Session
		var pinned int
		var ca, ua string
		if rows.Scan(&s.ID, &s.Title, &s.ModelOverride, &pinned, &ca, &ua) == nil {
			s.Pinned = pinned != 0
			s.CreatedAt, _ = time.Parse(time.RFC3339Nano, ca)
			s.UpdatedAt, _ = time.Parse(time.RFC3339Nano, ua)
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *Module) CreateSession(title string) (Session, error) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return Session{}, errors.New("cache db unavailable")
	}
	now := time.Now().UTC()
	s := Session{ID: uuid.NewString(), Title: strings.TrimSpace(title), CreatedAt: now, UpdatedAt: now}
	if s.Title == "" {
		s.Title = "新对话"
	}
	_, err := cdb.Exec(`INSERT INTO copilot_sessions (id, title, model_override, pinned, created_at, updated_at) VALUES (?, ?, '', 0, ?, ?)`,
		s.ID, s.Title, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	return s, err
}

func (m *Module) ListMessages(sessionID string) ([]Message, error) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return []Message{}, nil
	}
	rows, err := cdb.Query(`SELECT id, session_id, role, content, context_json, traces_json, citations_json, actions_json, created_at FROM copilot_messages WHERE session_id = ? ORDER BY created_at ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var msg Message
		var ctxJ, trJ, citJ, actJ, ca string
		if rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Content, &ctxJ, &trJ, &citJ, &actJ, &ca) == nil {
			if ctxJ != "" {
				var pc PageContext
				if json.Unmarshal([]byte(ctxJ), &pc) == nil {
					msg.Context = &pc
				}
			}
			_ = json.Unmarshal([]byte(trJ), &msg.Traces)
			_ = json.Unmarshal([]byte(citJ), &msg.Citations)
			_ = json.Unmarshal([]byte(actJ), &msg.ProposedActions)
			msg.CreatedAt, _ = time.Parse(time.RFC3339Nano, ca)
			out = append(out, msg)
		}
	}
	return out, nil
}

func (m *Module) saveMessage(msg Message) error {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return nil
	}
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	ctxJ := ""
	if msg.Context != nil {
		b, _ := json.Marshal(msg.Context)
		ctxJ = string(b)
	}
	trJ, _ := json.Marshal(nonNilSlice(msg.Traces))
	citJ, _ := json.Marshal(nonNilSlice(msg.Citations))
	actJ, _ := json.Marshal(nonNilSlice(msg.ProposedActions))
	_, err := cdb.Exec(`
		INSERT OR REPLACE INTO copilot_messages
			(id, session_id, role, content, context_json, traces_json, citations_json, actions_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ID, msg.SessionID, msg.Role, msg.Content, ctxJ, string(trJ), string(citJ), string(actJ), msg.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err == nil {
		_, _ = cdb.Exec(`UPDATE copilot_sessions SET updated_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339Nano), msg.SessionID)
	}
	return err
}

func (m *Module) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	list, err := m.ListSessions()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sessions": list, "ai_configured": m.aiSvc != nil && m.aiSvc.Configured()})
}

func (m *Module) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s, err := m.CreateSession(in.Title)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, s)
}

func (m *Module) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if cdb := m.st.CacheDB(); cdb != nil {
		_, _ = cdb.Exec(`DELETE FROM copilot_sessions WHERE id = ?`, chi.URLParam(r, "id"))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleListMessages(w http.ResponseWriter, r *http.Request) {
	list, err := m.ListMessages(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"messages": list})
}

func (m *Module) handleChat(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	var in struct {
		Message string       `json:"message"`
		Context *PageContext `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Message) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请输入提问内容"))
		return
	}
	if m.aiSvc == nil || !m.aiSvc.Configured() {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("尚未配置 AI 模型，请先在「设置 › AI 模型」中完成配置"))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	sendSSE := func(ev string, payload any) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, string(b))
		if flusher != nil {
			flusher.Flush()
		}
	}

	userMsg := Message{
		ID:        uuid.NewString(),
		SessionID: sessionID,
		Role:      "user",
		Content:   strings.TrimSpace(in.Message),
		Context:   in.Context,
		CreatedAt: time.Now().UTC(),
	}
	_ = m.saveMessage(userMsg)
	// Update default session title from first prompt.
	if cdb := m.st.CacheDB(); cdb != nil {
		shortTitle := trimRunes(userMsg.Content, 28)
		_, _ = cdb.Exec(`UPDATE copilot_sessions SET title = ? WHERE id = ? AND (title = '' OR title = '新对话')`, shortTitle, sessionID)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	// Phase 1: Bounded read-only tool exploration loop (never executes write tools).
	traces, verified, gathered := m.runExplorationLoop(ctx, userMsg.Content, in.Context, sendSSE)

	// Phase 2: Stream final answer + parse validated citations & optional write action proposals.
	sendSSE("status", map[string]any{"phase": "generating", "message": "正在综合整理回答…"})
	history, _ := m.ListMessages(sessionID)
	msgs := buildFinalMessages(history, gathered, in.Context)

	var answer strings.Builder
	_, err := m.aiSvc.Stream(ctx, wbai.Request{
		System:    m.finalSystemPrompt(),
		Messages:  msgs,
		MaxTokens: 2048,
	}, func(delta string) {
		answer.WriteString(delta)
		sendSSE("delta", map[string]string{"text": delta})
	})
	if err != nil {
		sendSSE("error", map[string]string{"message": err.Error()})
		return
	}

	rawAnswer := answer.String()
	cleanAnswer, citations := ExtractValidatedCitations(rawAnswer, verified)
	cleanAnswer, proposed := m.ExtractProposedActions(cleanAnswer)

	assistantMsg := Message{
		ID:              uuid.NewString(),
		SessionID:       sessionID,
		Role:            "assistant",
		Content:         cleanAnswer,
		Traces:          traces,
		Citations:       citations,
		ProposedActions: proposed,
		CreatedAt:       time.Now().UTC(),
	}
	_ = m.saveMessage(assistantMsg)
	sendSSE("done", map[string]any{
		"user_message":      userMsg,
		"assistant_message": assistantMsg,
		"citations":         citations,
		"proposed_actions":  proposed,
	})
}

func (m *Module) runExplorationLoop(
	ctx context.Context,
	prompt string,
	pageCtx *PageContext,
	sendSSE func(string, any),
) ([]Trace, map[string]Citation, string) {
	readTools := m.readOnlyToolSummaries()
	verified := map[string]Citation{}
	var traces []Trace
	var gathered strings.Builder
	usedRunes := 0

	for round := 1; round <= DefaultMaxRounds; round++ {
		if ctx.Err() != nil || usedRunes >= DefaultMaxContextRunes {
			break
		}
		sendSSE("status", map[string]any{
			"phase":   "exploring",
			"round":   round,
			"message": fmt.Sprintf("第 %d 轮：规划跨模块只读检索…", round),
		})
		planPrompt := fmt.Sprintf("用户问题：%s\n当前页面上下文：%s\n已收集片段（%d 字符）：\n%s\n\n可用只读工具：\n%s\n\n请只输出一个 JSON 对象：{\"done\": bool, \"actions\": [{\"tool\": \"...\", \"args\": {...}}]}（每轮最多 %d 个只读动作；若信息已足够请设 done=true）。",
			prompt, formatPageContext(pageCtx), usedRunes, gathered.String(), readTools, DefaultMaxCallsPerTurn)

		var planText strings.Builder
		_, err := m.aiSvc.Stream(ctx, wbai.Request{
			System:    "你是工作台只读检索规划器。只输出合法 JSON，不输出任何多余文字，绝不调用写工具。",
			Messages:  []wbai.Message{{Role: "user", Content: planPrompt}},
			MaxTokens: 700,
		}, func(d string) { planText.WriteString(d) })
		if err != nil {
			break
		}
		var plan struct {
			Done    bool `json:"done"`
			Actions []struct {
				Tool string          `json:"tool"`
				Args json.RawMessage `json:"args"`
			} `json:"actions"`
		}
		if jsonObj := extractFirstJSONObject(planText.String()); jsonObj == "" || json.Unmarshal([]byte(jsonObj), &plan) != nil {
			break
		}
		if plan.Done || len(plan.Actions) == 0 {
			break
		}
		if len(plan.Actions) > DefaultMaxCallsPerTurn {
			plan.Actions = plan.Actions[:DefaultMaxCallsPerTurn]
		}

		for _, act := range plan.Actions {
			spec, ok := m.reg.Lookup(act.Tool)
			if !ok || !spec.CopilotRead || spec.Risk != toolregistry.RiskRead {
				tr := Trace{Tool: act.Tool, Summary: "探索阶段禁止非只读工具", DeniedReason: "read_only_phase"}
				traces = append(traces, tr)
				sendSSE("trace", tr)
				continue
			}
			t0 := time.Now()
			res, err := m.reg.Execute(ctx, toolregistry.CallContext{Channel: "copilot"}, act.Tool, act.Args)
			dur := time.Since(t0).Milliseconds()
			if err != nil {
				tr := Trace{Tool: act.Tool, Module: spec.Module, Summary: err.Error(), DurationMs: dur, DeniedReason: err.Error()}
				traces = append(traces, tr)
				sendSSE("trace", tr)
				continue
			}
			collectVerifiedEntities(res, verified)
			b, _ := json.Marshal(res)
			snippet := trimRunes(string(b), 4000)
			usedRunes += len([]rune(snippet))
			gathered.WriteString(fmt.Sprintf("\n[%s] %s\n", act.Tool, snippet))
			tr := Trace{Tool: act.Tool, Module: spec.Module, Summary: fmt.Sprintf("返回 %d 字节", len(b)), DurationMs: dur}
			traces = append(traces, tr)
			sendSSE("trace", tr)
			if usedRunes >= DefaultMaxContextRunes {
				break
			}
		}
	}
	return traces, verified, gathered.String()
}

func (m *Module) handleExecuteActions(w http.ResponseWriter, r *http.Request) {
	msgID := chi.URLParam(r, "id")
	var in struct {
		Actions []struct {
			ID   string          `json:"id"`
			Args json.RawMessage `json:"args,omitempty"`
		} `json:"actions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Actions) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择要执行的操作"))
		return
	}
	cdb := m.st.CacheDB()
	if cdb == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("cache db unavailable"))
		return
	}
	var actionsJSON string
	if err := cdb.QueryRow(`SELECT actions_json FROM copilot_messages WHERE id = ?`, msgID).Scan(&actionsJSON); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("消息不存在"))
		return
	}
	var stored []ProposedAction
	_ = json.Unmarshal([]byte(actionsJSON), &stored)
	reqByID := map[string]json.RawMessage{}
	for _, a := range in.Actions {
		reqByID[a.ID] = a.Args
	}

	for i := range stored {
		overrideArgs, selected := reqByID[stored[i].ID]
		if !selected {
			continue
		}
		// Idempotent guard: already executed action cannot run twice.
		if stored[i].Status == "executed" {
			continue
		}
		spec, ok := m.reg.Lookup(stored[i].Tool)
		if !ok || spec.Risk != toolregistry.RiskWrite {
			stored[i].Status = "failed"
			stored[i].Error = "工具不在允许的受控写操作白名单内"
			continue
		}
		args := stored[i].Args
		if len(overrideArgs) > 0 {
			args = overrideArgs
			stored[i].Args = overrideArgs
		}
		res, err := m.reg.Execute(r.Context(), toolregistry.CallContext{Channel: "copilot"}, stored[i].Tool, args)
		if err != nil {
			stored[i].Status = "failed"
			stored[i].Error = err.Error()
		} else {
			stored[i].Status = "executed"
			stored[i].Error = ""
			stored[i].Result = res
		}
	}

	updated, _ := json.Marshal(stored)
	_, _ = cdb.Exec(`UPDATE copilot_messages SET actions_json = ? WHERE id = ?`, string(updated), msgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"actions": stored})
}

var citationRe = regexp.MustCompile(`\[\[entity:([a-z0-9_-]+):([a-z0-9_-]+):([^|\]]+)\|([^\]]+)\]\]`)

// ExtractValidatedCitations keeps only citations whose entity key appeared in real tool results;
// hallucinated entity references are downgraded to plain text.
func ExtractValidatedCitations(text string, verified map[string]Citation) (string, []Citation) {
	seen := map[string]bool{}
	var out []Citation
	cleaned := citationRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := citationRe.FindStringSubmatch(match)
		if len(parts) != 5 {
			return match
		}
		key := parts[1] + ":" + parts[2] + ":" + parts[3]
		label := strings.TrimSpace(parts[4])
		if cit, ok := verified[key]; ok {
			if !seen[key] {
				seen[key] = true
				if label != "" {
					cit.Label = label
				}
				out = append(out, cit)
			}
			return label
		}
		return label
	})
	return cleaned, out
}

var actionsBlockRe = regexp.MustCompile("(?s)```copilot-actions\\s*(\\[.*?\\])\\s*```")

// ExtractProposedActions parses and validates optional write action suggestions from model output.
func (m *Module) ExtractProposedActions(text string) (string, []ProposedAction) {
	match := actionsBlockRe.FindStringSubmatch(text)
	if len(match) < 2 {
		return text, nil
	}
	var raw []struct {
		Tool  string          `json:"tool"`
		Title string          `json:"title"`
		Args  json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal([]byte(match[1]), &raw); err != nil {
		return text, nil
	}
	var out []ProposedAction
	for _, r := range raw {
		spec, ok := m.reg.Lookup(r.Tool)
		if !ok || spec.Risk != toolregistry.RiskWrite {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = spec.Title
		}
		out = append(out, ProposedAction{
			ID:     uuid.NewString(),
			Tool:   r.Tool,
			Title:  title,
			Args:   r.Args,
			Status: "pending",
		})
	}
	cleaned := strings.TrimSpace(actionsBlockRe.ReplaceAllString(text, ""))
	return cleaned, out
}

func (m *Module) readOnlyToolSummaries() string {
	var b strings.Builder
	for _, t := range m.reg.ListAll() {
		if t.CopilotRead && t.Risk == toolregistry.RiskRead {
			b.WriteString(fmt.Sprintf("- %s: %s (schema: %s)\n", t.Name, t.Description, string(t.InputSchema)))
		}
	}
	return b.String()
}

func (m *Module) finalSystemPrompt() string {
	var writes []string
	for _, t := range m.reg.ListAll() {
		if t.Risk == toolregistry.RiskWrite {
			writes = append(writes, fmt.Sprintf("%s(%s)", t.Name, t.Title))
		}
	}
	return "你是 Dashbord 个人工作台全域知识副驾驶。请严格基于检索到的真实数据用中文作答；绝不编造未检索到的实体。引用真实实体时请使用 [[entity:<module>:<type>:<id>|<标题>]] 格式。若用户希望创建/追加内容，请在回答末尾附加一个 ```copilot-actions``` JSON 数组（元素含 tool/title/args，可用写工具：" + strings.Join(writes, ", ") + "），等待用户点击确认执行。"
}

func collectVerifiedEntities(res any, dst map[string]Citation) {
	b, err := json.Marshal(res)
	if err != nil {
		return
	}
	var searchRes search.SearchResponse
	if json.Unmarshal(b, &searchRes) == nil && len(searchRes.Hits) > 0 {
		for _, h := range searchRes.Hits {
			key := h.Entity.Module + ":" + h.Entity.Type + ":" + h.Entity.ID
			dst[key] = Citation{Entity: h.Entity, Label: h.Title, Link: h.Link}
		}
	}
}

func buildFinalMessages(history []Message, gathered string, pageCtx *PageContext) []wbai.Message {
	if len(history) > 10 {
		history = history[len(history)-10:]
	}
	out := make([]wbai.Message, 0, len(history)+1)
	for i, h := range history {
		content := h.Content
		if i == len(history)-1 && h.Role == "user" && (gathered != "" || pageCtx != nil) {
			content = fmt.Sprintf("【当前页面上下文】%s\n【检索结果】\n%s\n【用户问题】\n%s", formatPageContext(pageCtx), gathered, h.Content)
		}
		out = append(out, wbai.Message{Role: h.Role, Content: content})
	}
	return out
}

func formatPageContext(pc *PageContext) string {
	if pc == nil || pc.Module == "" {
		return "无"
	}
	return fmt.Sprintf("module=%s type=%s id=%s title=%s", pc.Module, pc.Type, pc.ID, pc.Title)
}

func extractFirstJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

func trimRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
