// 项目助手只从本项目主树和当前直接引用选择笔记。协议对象属于项目侧，不引用笔记实现或访问其数据库。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
)

const capKnowledgeSelection = "notes.knowledge_selection.v1"

// assistantChoice 只接受界面所见的页面身份和原始版本。授权根由项目重建，不能由浏览器指定。
type assistantChoice struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// assistantPage 保存核对过的本轮原文。只交给内存中的摘要与脱敏流程，不直接作为接口返回值。
type assistantPage struct {
	assistantChoice
	Title   string  `json:"title"`
	Content *string `json:"content"`
}

// handleAssistantCandidates 接收 w（HTTP 响应）和 r（检索词及游标请求），无返回值。
// 限制在当前项目，复用笔记的授权查询和独立游标。请求前后均核实项目策略，失败不返回旧标题或命中数量。
func (m *Module) handleAssistantCandidates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, task := chi.URLParam(r, "id"), chi.URLParam(r, "tid")
	owner := m.aiOwner(r)
	generation := m.st.aiRuns.generation(id)
	if task == "" {
		if !m.requireAI(w, r) {
			return
		}
	} else if owner == "" || !m.st.canReadHandoffNotes(r.Context(), id, task) {
		// 手工简报不调用模型，允许未配置模型的设备选材，仍检查项目限制和已保存任务归属。
		writeErr(w, 403, errAIContext)
		return
	}
	var in struct {
		Query  string `json:"query"`
		Cursor string `json:"cursor"`
	}
	if !decode(w, r, &in) {
		return
	}
	query := strings.TrimSpace(in.Query)
	if len(query) > 512 || strings.ContainsRune(query, 0) {
		writeErr(w, 400, errAIContext)
		return
	}
	// 与发送共用停止通道。登记之前若已经停止，不能以新代次重新发起旧页面的查询。
	reading, release := m.st.aiRuns.register(r.Context(), id)
	defer release()
	if owner == "" || owner != m.aiOwner(r) || generation != m.st.aiRuns.generation(id) || reading.Err() != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	ctx, cancel := context.WithTimeout(reading, 3*time.Second)
	defer cancel()
	req := activityRequest{Source: "note", Scope: "project", Query: query, Cursor: in.Cursor}
	hits, err := m.noteActivity(ctx, id, req)
	if err != nil || generation != m.st.aiRuns.generation(id) || owner != m.aiOwner(r) || !m.st.allowsAI(ctx, id) || task != "" && !m.st.canReadHandoffNotes(ctx, id, task) {
		writeErr(w, 409, errAIContext)
		return
	}
	for i := range hits {
		hits[i].Title = boundedAIText(hits[i].Title, 256, false)
	}
	page, err := req.page(id, hits)
	if err != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	writeJSON(w, 200, page)
}

// assistantPages 接收 ctx（请求上下文）、id（项目）、in（本次勾选）与 version（最初项目快照版本）。
// 返回按选择顺序核对的正文或统一拒绝错误。每轮最多三篇，跨能力调用前释放项目数据库连接，返回后重新核对关联及版本。
func (m *Module) assistantPages(ctx context.Context, id string, in assistantInput, version time.Time) ([]assistantPage, error) {
	if m.Broker == nil || len(in.Pages) == 0 || len(in.Pages) > 3 {
		return nil, errAIContext
	}
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req := activityRequest{Source: "note", Scope: "project"}
	scope, err := m.st.noteScope(limited, id, req)
	if err != nil || len(scope.Roots) > 1 {
		return nil, errAIContext
	}
	var root string
	if len(scope.Roots) == 1 {
		root = scope.Roots[0]
	}
	// 没有直接授权的条目必须能追溯到当前主树。用户传入的其他页面标识不能自行成为授权根。
	type grant struct {
		assistantChoice
		Root string `json:"root"`
	}
	grants := make([]grant, 0, len(in.Pages))
	seen := map[string]bool{}
	for _, choice := range in.Pages {
		if choice.ID == "" || choice.ID != strings.TrimSpace(choice.ID) || len(choice.ID) > 1024 || choice.At.IsZero() || seen[choice.ID] {
			return nil, errAIContext
		}
		seen[choice.ID] = true
		required := root
		if slices.Contains(scope.Pages, choice.ID) {
			required = choice.ID
		}
		if required == "" {
			return nil, errAIContext
		}
		grants = append(grants, grant{choice, required})
	}
	raw, err := json.Marshal(grants)
	if err != nil {
		return nil, errAIContext
	}
	value, err := m.Broker.CallLocal(limited, broker.BuiltinCaller(m.ID()), capKnowledgeSelection, json.RawMessage(raw))
	data, ok := value.([]byte)
	var docs []assistantPage
	if err != nil || !ok || len(data) > 2<<20 || json.Unmarshal(data, &docs) != nil || len(docs) != len(in.Pages) {
		return nil, errAIContext
	}
	for i, doc := range docs {
		choice := in.Pages[i]
		if doc.ID != choice.ID || !doc.At.Equal(choice.At) || doc.Content == nil || len(*doc.Content) > 65536 || len(doc.Title) > 4096 {
			return nil, errAIContext
		}
	}
	current, err := m.st.noteScope(limited, id, req)
	if err != nil || !slices.Equal(scope.Roots, current.Roots) || !slices.Equal(scope.Pages, current.Pages) {
		return nil, errAIContext
	}
	policy, err := m.st.aiPolicy(limited, id)
	if err != nil || !policy.Updated.Equal(version) || !disclosure.Reviewable(policy.Policy) {
		return nil, errAIContext
	}
	return docs, nil
}
