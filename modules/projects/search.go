// 项目检索在数据所有者内执行，宿主仅通过版本化能力取得导航所需的短摘要。
package projects

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/modules/hostkit/safetext"
	"github.com/tp-life/workbench/broker"
)

// projectQuery 限定一次检索的文本、标签和条数。助手检索在匹配之前去除敏感字段。
type projectQuery struct {
	Query string   `json:"query"`
	Tags  []string `json:"tags"`
	Limit int      `json:"limit"`
	ForAI bool     `json:"for_ai"`
}

// projectHit 只传实体和项目标识，不携带本机配置、地址、凭据、全文或提交记录。
type projectHit struct {
	ID        string   `json:"id"`
	ProjectID string   `json:"project_id"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Snippet   string   `json:"snippet"`
	Tags      []string `json:"tags,omitempty"`
	Updated   string   `json:"updated_at"`
}

// searchProjects 接收调用上下文、总线调用者和 JSON 查询，返回结果列表或解码、数据库错误。
// 即便宿主使用内部身份转发，标记为助手请求时仍在来源侧过滤，避免以命中与否推断原始敏感内容。
func (m *Module) searchProjects(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	var q projectQuery
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	q.ForAI = q.ForAI || !caller.Internal
	q.Query = strings.ToLower(strings.TrimSpace(q.Query))
	if q.Limit <= 0 || q.Limit > 25 {
		q.Limit = 25
	}
	return m.st.searchProjects(ctx, q)
}

// matches 检查标题、描述（string）和标签是否符合查询，返回布尔值，无异常。
// 客户端的百分号和下划线按普通字符匹配，不能借通配符命中已过滤文本。
func (q projectQuery) matches(title, description string, tags []string) bool {
	for _, wanted := range q.Tags {
		found := false
		for _, tag := range tags {
			if strings.EqualFold(strings.TrimSpace(wanted), strings.TrimSpace(tag)) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return strings.Contains(strings.ToLower(title+"\n"+description+"\n"+strings.Join(tags, "\n")), q.Query)
}

// searchProjects 接受可取消上下文和已限制条数的查询，返回按项目、任务顺序排列的结果，读取或扫描失败返回错误。
// 两次只读查询允许反映不同瞬间的状态，不需要写事务或锁。每次完整释放游标后再发起下一次查询，兼容单连接库。
func (s *Store) searchProjects(ctx context.Context, q projectQuery) ([]projectHit, error) {
	hits := make([]projectHit, 0, q.Limit)
	pattern := "%" + q.Query + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,description,tags_json,archived,updated_at FROM projects_live_items
 WHERE (?=0 OR ai_policy IN ('','review')) AND (lower(name) LIKE ? OR lower(description) LIKE ? OR lower(tags_json) LIKE ?)
 ORDER BY archived, pinned DESC, updated_at DESC, id`, q.ForAI, pattern, pattern, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		h := projectHit{Kind: "project"}
		var rawTags, desc string
		var archived bool
		if err = rows.Scan(&h.ID, &h.Title, &desc, &rawTags, &archived, &h.Updated); err != nil {
			return nil, err
		}
		h.ProjectID = h.ID
		if rawTags != "" {
			if err = json.Unmarshal([]byte(rawTags), &h.Tags); err != nil {
				return nil, err
			}
		}
		if q.ForAI {
			h.Title = safetext.Clean(h.Title)
			desc = safetext.Clean(desc)
			for i, tag := range h.Tags {
				h.Tags[i] = safetext.Clean(tag)
			}
		}
		if !q.matches(h.Title, desc, h.Tags) {
			continue
		}
		h.Snippet = truncUTF8(desc, 400)
		if archived {
			h.Snippet = "已归档 · " + h.Snippet
		}
		hits = append(hits, h)
		if len(hits) == q.Limit {
			return hits, nil
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(q.Tags) > 0 {
		return hits, nil
	}
	// 任务与项目为同一所有者。只保留仍能解析到父项目的任务，不把任务描述返回给宿主。
	tasks, err := s.db.QueryContext(ctx, `SELECT t.id,t.project_id,t.title,t.description,t.status,p.name,t.updated_at
 FROM projects_live_tasks t JOIN projects_items p ON p.id=t.project_id
 WHERE (?=0 OR p.ai_policy IN ('','review')) AND (lower(t.title) LIKE ? OR lower(t.description) LIKE ?) ORDER BY t.updated_at DESC,t.id`, q.ForAI, pattern, pattern)
	if err != nil {
		return nil, err
	}
	defer tasks.Close()
	for tasks.Next() {
		h := projectHit{Kind: "task"}
		var desc, status, name string
		if err = tasks.Scan(&h.ID, &h.ProjectID, &h.Title, &desc, &status, &name, &h.Updated); err != nil {
			return nil, err
		}
		if q.ForAI {
			h.Title = safetext.Clean(h.Title)
			desc = safetext.Clean(desc)
			name = safetext.Clean(name)
		}
		if !q.matches(h.Title, desc, nil) {
			continue
		}
		h.Snippet = name + " · " + status
		hits = append(hits, h)
		if len(hits) == q.Limit {
			break
		}
	}
	return hits, tasks.Err()
}

// projectReference 只为宿主的反向引用索引提供导航标题与关联笔记的稳定标识，不包含正文或目录。
type projectReference struct {
	Knowledge []string `json:"knowledge,omitempty"`
	AIAllowed bool     `json:"ai_allowed"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	NoteID    string   `json:"note_id"`
}

// projectReferences 接收调用上下文、受限调用者和空 JSON 参数，返回当前项目引用快照或读取错误。
// 只读单条查询自带一致视图，不持有跨能力事务或锁。笔记是否可见由笔记所有者单独判定。
func (m *Module) projectReferences(ctx context.Context, caller broker.Caller, _ json.RawMessage) (any, error) {
	rows, err := m.st.db.QueryContext(ctx, `SELECT id,name,note_id,ai_policy IN ('','review'),knowledge_json FROM projects_live_items`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []projectReference{}
	for rows.Next() {
		var item projectReference
		var raw string
		if err = rows.Scan(&item.ID, &item.Name, &item.NoteID, &item.AIAllowed, &raw); err != nil {
			return nil, err
		}
		// 人工反查仍可解析完整关系。外部调用只允许使用当前明确开放的项目。
		if !caller.Internal && !item.AIAllowed {
			continue
		}
		links, err := decodeKnowledge(raw)
		if err != nil {
			return nil, err
		}
		item.Knowledge = activeKnowledge(links)
		out = append(out, item)
	}
	return out, rows.Err()
}
