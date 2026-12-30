// 助手提交候选按当前项目和可选任务即时生成，检索仅发生在允许展示的标题和短标识内，不建立持久索引。
package projects

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// assistantCommitPage 是本机选择器的一页。截断标志只说明历史窗口有上限，不能据此推断更早提交的内容。
type assistantCommitPage struct {
	Items    []assistantCommitItem `json:"items"`
	Next     string                `json:"next,omitempty"`
	Limited  bool                  `json:"limited,omitempty"`
	Revision string                `json:"revision"`
}

// commitCandidates 接收 items（已过滤的有序摘要）、revision（授权快照）、query（关键词）和 cursor（上一页结束位置）。
// 返回至多二十条及下页游标。游标绑定检索条件和末条身份，过期时要求重新检索，不能静默退回第一页或跳过条目。
func commitCandidates(items []assistantCommitItem, revision, query, cursor string) (assistantCommitPage, error) {
	page := assistantCommitPage{Items: []assistantCommitItem{}, Revision: revision}
	query = strings.ToLower(strings.TrimSpace(query))
	start := cursor == ""
	for _, item := range items {
		if !assistantObjectID(item.ID) || item.Revision != revision {
			return assistantCommitPage{}, errAIContext
		}
		if !strings.Contains(strings.ToLower(item.Title), query) && !strings.Contains(item.ID[:10], query) {
			continue
		}
		if !start {
			start = cursor == timelineHash([]string{revision, query, item.ID})
			continue
		}
		if len(page.Items) == 20 {
			page.Next = timelineHash([]string{revision, query, page.Items[len(page.Items)-1].ID})
			break
		}
		page.Items = append(page.Items, item)
	}
	if !start {
		return assistantCommitPage{}, errAIContext
	}
	return page, nil
}

// handleAssistantCommits 接收 w（HTTP 响应）与 r（项目、任务和检索条件），无返回值。
// 未授权、仓库不可读或游标失效时不回显仓库路径、Git 诊断或旧标题，用户可从第一页重新选择。
func (m *Module) handleAssistantCommits(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Task   string `json:"task_id"`
		Query  string `json:"query"`
		Cursor string `json:"cursor"`
	}
	r, permit := m.readAssistantRequest(w, r, &in, "")
	if permit == nil {
		return
	}
	defer permit.release()
	if len(in.Query) > 512 || len(in.Task) > 512 || len(in.Cursor) > 64 || strings.ContainsRune(in.Query+in.Task, 0) {
		writeErr(w, 400, errAIContext)
		return
	}
	evidence, err := m.st.assistantGitSources(r.Context(), chi.URLParam(r, "id"), assistantInput{TaskID: in.Task}, false)
	if err != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	page, err := commitCandidates(evidence.items, evidence.revision, in.Query, in.Cursor)
	if err != nil || !permit.current(r, m) {
		writeErr(w, 409, errAIContext)
		return
	}
	page.Limited = evidence.more
	writeJSON(w, 200, page)
}
