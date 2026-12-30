// 决策只通过本机能力解析任务。任务摘要、核对版本及失败信息均为当前页面临时数据，不写入修订或备份。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/notes/domain/knowledge"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
)

const decisionTasksV1 = "projects.decision_tasks.v1"

var errDecisionTask = errors.New("请核对决策版本、主笔记权限和关联任务")

// decisionTask 是笔记侧独立的只读消息。版本、编号和标题绑定用户实际看到的确认，避免同一标识重命名后误采纳。
type decisionTask struct {
	ID     string    `json:"id"`
	Number int       `json:"number"`
	Title  string    `json:"title"`
	At     time.Time `json:"at"`
}

// decisionLookup 接收 ctx（请求上下文）、parent（草稿目录）和 refs（正文引用），返回有序摘要或不可用错误。
type decisionLookup func(ctx context.Context, parent string, refs knowledge.TaskRefs) ([]decisionTask, error)

// taskLookup 接收 b（宿主总线），返回内置笔记专用适配器。装配本身无错误，停用、拒绝和不完整回执统一降级。
func taskLookup(b *broker.Broker) decisionLookup {
	// 每次仅提交当前笔记目录、项目和有序标识，禁止发送标题、正文或其他目录。返回值以标识逐项核对。
	return func(ctx context.Context, parent string, refs knowledge.TaskRefs) ([]decisionTask, error) {
		raw, err := json.Marshal(map[string]any{"project": refs.Project, "parent_id": parent, "ids": refs.IDs})
		if err != nil {
			return nil, errDecisionTask
		}
		result, err := b.CallLocal(ctx, broker.BuiltinCaller("notes"), decisionTasksV1, json.RawMessage(raw))
		data, ok := result.([]byte)
		var rows []decisionTask
		if err != nil || !ok || json.Unmarshal(data, &rows) != nil || len(rows) != len(refs.IDs) {
			return nil, errDecisionTask
		}
		for i, row := range rows {
			if row.ID != refs.IDs[i] || row.At.IsZero() {
				return nil, errDecisionTask
			}
		}
		return rows, ctx.Err()
	}
}

// decisionSource 接收 ctx（请求上下文）、id（笔记标识）及 at（已保存版本），返回可见的草稿或决策页面及错误。
// 在只读事务内同步核对正文、父目录和继承保护，释放连接后才调用外部能力，避免单连接宿主互相等待。
func (m *Module) decisionSource(ctx context.Context, id string, at time.Time) (*Note, error) {
	if at.IsZero() || m.IsEnabled != nil && !m.IsEnabled() {
		return nil, errDecisionTask
	}
	tx, err := m.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if visibleKnowledge(ctx, tx, id) != nil {
		return nil, errDecisionTask
	}
	n, err := scanNote(tx.QueryRowContext(ctx, "SELECT "+noteCols+" FROM notes_pages WHERE id=?", id))
	if err != nil || n.ParentID == "" || !n.UpdatedAt.Equal(at) || !knowledge.IsDecision(n.Content) {
		return nil, errDecisionTask
	}
	return &n, nil
}

// resolveTasks 接收 ctx（请求上下文）和 n（已经核对访问权限的页面），返回当前项目、同序任务及错误。
// 原先人工填写的普通文本无结构化关系，无需项目模块。有关联时不允许以离线缓存或历史标题替代当前授权。
func (m *Module) resolveTasks(ctx context.Context, n *Note) (string, []decisionTask, error) {
	refs, err := knowledge.DecisionTasks(n.Content)
	if err != nil {
		return "", nil, errDecisionTask
	}
	if len(refs.IDs) == 0 {
		return "", nil, nil
	}
	if m.lookupDecision == nil {
		return "", nil, errDecisionTask
	}
	rows, err := m.lookupDecision(ctx, n.ParentID, refs)
	if err != nil || len(rows) != len(refs.IDs) {
		return "", nil, errDecisionTask
	}
	return refs.Project, rows, nil
}

// approvedTaskParent 接收 ctx（请求上下文）、id（草稿标识）和 req（人工复核的页面与任务），返回需在写事务复查的目录或错误。
// 不信任客户端省略的任务数组。旧模板不新增依赖，结构化任务必须先核对保存正文，再比对每个当前版本。
func (m *Module) approvedTaskParent(ctx context.Context, id string, req decisionApproval) (string, error) {
	refs, err := knowledge.DecisionTasks(req.Content)
	if err != nil || len(refs.IDs) != len(req.Tasks) {
		return "", errDecisionTask
	}
	if len(refs.IDs) == 0 {
		return "", nil
	}
	n, err := m.decisionSource(ctx, id, req.Version)
	if err != nil || n.Content != req.Content || n.Title != req.Title {
		return "", errDecisionTask
	}
	_, rows, err := m.resolveTasks(ctx, n)
	if err != nil {
		return "", errDecisionTask
	}
	for i, row := range rows {
		seen := req.Tasks[i]
		if row.ID != seen.ID || row.Title != seen.Title || row.Number != seen.Number || !row.At.Equal(seen.At) {
			return "", errDecisionTask
		}
	}
	return n.ParentID, nil
}

// handleDecisionTasks 接收 w（响应）和 r（页面标识与版本），无返回值。禁止按任意任务标识查标题。
// 外部读取期间页面可能被锁定或移动，因此返回前复查页面。失败统一拒绝，不暴露具体失效任务。
func (m *Module) handleDecisionTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Version time.Time `json:"updated_at"`
	}
	if decode(w, r, &req) != nil {
		httpx.WriteErr(w, 400, errDecisionTask)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	n, err := m.decisionSource(ctx, id, req.Version)
	if err != nil {
		httpx.WriteErr(w, 409, errDecisionTask)
		return
	}
	project, rows, err := m.resolveTasks(ctx, n)
	if err != nil {
		httpx.WriteErr(w, 409, errDecisionTask)
		return
	}
	current, err := m.decisionSource(ctx, id, req.Version)
	if err != nil || current.ParentID != n.ParentID || current.Content != n.Content {
		httpx.WriteErr(w, 409, errDecisionTask)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"project": project, "tasks": rows})
}
