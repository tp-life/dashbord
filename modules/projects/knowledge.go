// 项目资料只记录项目与笔记间的有向弱引用。正文、目录、标题和继承权限始终由笔记所有者解析。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"dashbord/modules/projects/domain/relation"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
)

// knowledgeCommand 用项目当前版本约束一次新增、重选或解除。重选在同一事务修改两个端点，不要求旧目标可用。
type knowledgeCommand struct {
	Scope    string    `json:"scope,omitempty"`
	Remove   string    `json:"remove"`
	Add      string    `json:"add"`
	Expected time.Time `json:"expected"`
}

// knowledgeItem 仅返回本次获准的单篇标题。失效时保留项目自身已拥有的标识，以便单独解除或重选。
type knowledgeItem struct {
	ID     string           `json:"id"`
	Header *ProjectNoteNode `json:"header,omitempty"`
}

// decodeKnowledge 接收项目表中的 JSON 文本，返回已验证的逐笔记版本或格式错误，拒绝把损坏记录误当作清空。
func decodeKnowledge(raw string) (relation.Links, error) {
	var links relation.Links
	if json.Unmarshal([]byte(raw), &links) != nil || links == nil {
		return nil, errors.New("资料关联版本损坏")
	}
	return links, links.Validate()
}

// activeKnowledge 接收已验证的版本集合，返回稳定有序的活动笔记标识，无错误。
// 删除版本只用于跨端合并，绝不用于目录、搜索或模型候选的可见范围。
func activeKnowledge(links relation.Links) []string {
	ids := []string{}
	for id, v := range links {
		if v%2 == 1 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// changeKnowledge 接收 ctx（请求上下文）、id（项目标识）和 cmd（已核准的新目标及旧关系），返回是否已提交和写入或补登错误。
// 与回收和资料编辑共用写边界，先校验项目版本再修改当前集合。事务内不调用笔记模块，避免跨所有者锁等待。
func (s *Store) changeKnowledge(ctx context.Context, id string, cmd knowledgeCommand) (bool, error) {
	if cmd.Expected.IsZero() || cmd.Add == cmd.Remove {
		return false, errors.New("请重新核对资料选择")
	}
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var raw, life, root string
	var version time.Time
	if err = tx.QueryRowContext(ctx, "SELECT knowledge_json,lifecycle_json,note_id,updated_at FROM projects_live_items WHERE id=?", id).Scan(&raw, &life, &root, &version); err != nil {
		return false, err
	}
	if !version.Equal(cmd.Expected) {
		return false, errors.New("项目已变化，请重新选择资料")
	}
	links, err := decodeKnowledge(raw)
	if err != nil {
		return false, err
	}
	if cmd.Remove != "" {
		if links[cmd.Remove]%2 != 1 {
			return false, errors.New("原资料关联已变化")
		}
		if _, err = links.Change(cmd.Remove, false); err != nil {
			return false, err
		}
	}
	if cmd.Add != "" {
		if cmd.Add == root || links[cmd.Add]%2 == 1 {
			return false, errors.New("此资料已关联")
		}
		if _, err = links.Change(cmd.Add, true); err != nil {
			return false, err
		}
	}
	payload, err := json.Marshal(links)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if !now.After(version) {
		now = version.Add(time.Nanosecond)
	}
	// 写入项目和待登记时间同生共死。崩溃恢复沿用项目回执补登，避免引用已变化却缺少项目出站消息。
	result, err := tx.ExecContext(ctx, "UPDATE projects_items SET knowledge_json=?,updated_at=?,recycle_pending_at=? WHERE id=? AND recycled_at IS NULL AND knowledge_json=?", string(payload), now, now, id, raw)
	if err != nil {
		return false, err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return false, errors.New("资料关联已变化")
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if err = s.flushRecycle(recycleReceipt{"project", id, life, now}, nil); err != nil {
		return true, errors.Join(errRecyclePending, err)
	}
	return true, nil
}

// handleKnowledge 接收 w（HTTP 响应）与 r（项目读取或修改请求），无返回值。能力缺席时仍能解除失效引用。
// 只对新增目标做授权预检，已同步但尚未解析的其他引用不阻止本次修改。标题只在当前请求中使用。
func (m *Module) handleKnowledge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusForbidden, errors.New("无法确认当前资料访问身份"))
		return
	}
	if r.Method == http.MethodPost {
		var cmd knowledgeCommand
		if !decodeProjectRequest(w, r, &cmd) {
			return
		}
		// 新窗口同时核对登录身份和读取版本。无效请求不得先探测新资料，允许旧设备仅按项目版本写入。
		scope := projectWindowScope("knowledge-links/v1", id, owner, cmd.Expected.UTC().Format(time.RFC3339Nano))
		if owner != m.windowReader(r) || ctx.Err() != nil || cmd.Scope != "" && cmd.Scope != scope {
			writeErr(w, http.StatusConflict, errors.New("资料窗口已变化，请重新核对"))
			return
		}
		if cmd.Add != "" {
			if _, err := m.lookupNote(ctx, noteLookup{ID: cmd.Add, Header: true}); err != nil {
				writeErr(w, 409, errors.New("目标资料不可用，请重新选择"))
				return
			}
		}
		// 核对新目标可能等待笔记授权。身份切换后不能将先前的选择写给当前用户。
		if ctx.Err() != nil || owner != m.windowReader(r) {
			writeErr(w, 409, errors.New("当前身份已变化，请重新选择资料"))
			return
		}
		committed, err := m.st.changeKnowledge(ctx, id, cmd)
		if committed {
			m.changed("项目资料关联已更新")
		}
		if err != nil {
			if committed {
				writeErr(w, 503, errors.New("关联已保存，同步登记待补办"))
			} else {
				writeErr(w, 409, errors.New("无法更新关联，请刷新后核对项目与资料"))
			}
			return
		}
		writeJSON(w, 200, map[string]any{"saved": true, "scope": scope, "project_id": id})
		return
	}
	// 单次查询完成后释放连接。按页请求只读标题，不能在占用数据库游标时请求另一模块。
	var raw string
	var version time.Time
	if err := m.st.db.QueryRowContext(ctx, "SELECT knowledge_json,updated_at FROM projects_live_items WHERE id=?", id).Scan(&raw, &version); err != nil {
		writeErr(w, 404, ErrNotFound)
		return
	}
	links, err := decodeKnowledge(raw)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	ids := activeKnowledge(links)
	start := sort.SearchStrings(ids, r.URL.Query().Get("after"))
	if start < len(ids) && ids[start] == r.URL.Query().Get("after") {
		start++
	}
	end := min(start+25, len(ids))
	keys := ids[start:end]
	headers, available := m.knowledgeHeaders(ctx, keys)
	if len(keys) > 0 {
		// 总线调用期间不能持有项目连接。返回前重新读取项目自己的关联版本，覆盖重选、解除后重绑和项目回收。
		// 比对完整关系（含移除版本），不因不相关的项目资料修改而废弃结果，也不把新版本授权给旧页面做写入。
		var current string
		if err := m.st.db.QueryRowContext(ctx, "SELECT knowledge_json FROM projects_live_items WHERE id=?", id).Scan(&current); err != nil || current != raw {
			writeErr(w, http.StatusConflict, errors.New("资料关联已变化，请重新读取"))
			return
		}
	}
	if ctx.Err() != nil || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("资料访问范围已变化，请重新读取"))
		return
	}
	rows := make([]knowledgeItem, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, knowledgeItem{ID: key, Header: headers[key]})
	}
	next := ""
	if end < len(ids) {
		next = ids[end-1]
	}
	scope := projectWindowScope("knowledge-links/v1", id, owner, version.UTC().Format(time.RFC3339Nano))
	writeJSON(w, 200, map[string]any{"project_id": id, "scope": scope, "items": rows, "updated_at": version, "next": next, "headers_unavailable": !available})
}

// capKnowledgeCreate 仅委托笔记所有者在已选主树创建页面，不传任意正文或任何覆盖权限。
const capKnowledgeCreate = "notes.knowledge_create.v1"

// handleKnowledgeCreate 接收 w（HTTP 响应）及 r（模板请求），无返回值。读取项目实际根标识，禁止表单改投另一目录。
// 无跨模块事务。主树在笔记提交时变动也不能自动重试到新树，必须保留原笔记供用户手动核对。
func (m *Module) handleKnowledgeCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusForbidden, errors.New("无法确认当前资料访问身份"))
		return
	}
	var req struct {
		Scope     string         `json:"scope,omitempty"`
		Root      string         `json:"parent_id"`
		Version   time.Time      `json:"parent_version"`
		Kind      string         `json:"kind"`
		Title     string         `json:"title"`
		Operation string         `json:"operation"`
		Picks     []decisionPick `json:"tasks,omitempty"`
		Project   string         `json:"project,omitempty"`
		IDs       []string       `json:"ids,omitempty"`
	}
	if !decodeProjectRequest(w, r, &req) {
		return
	}
	// 创建仅调用一次，超时可能已落笔。由同一操作标识核对原目录，不在服务端重试。
	ctx, cancel := context.WithTimeout(r.Context(), broker.DefaultTimeout)
	defer cancel()
	project := chi.URLParam(r, "id")
	binding, err := m.st.readNoteBinding(ctx, project)
	root := binding.root
	if err != nil || root == "" || root != req.Root || m.Broker == nil {
		writeErr(w, 409, errors.New("请先核对当前主笔记"))
		return
	}
	// 身份与主树摘要仅由项目校验。不得把宿主身份、项目版本或本机确认字段发给笔记。
	scope := binding.windowScope(project, owner)
	if req.Scope != "" && req.Scope != scope {
		writeErr(w, http.StatusConflict, errors.New("主笔记或当前身份已变化，请重新核对目录"))
		return
	}
	req.Scope = ""
	// 调用方只允许提交选择。服务端重新构造项目身份和有序引用，防止绕过版本核对直接代填协议字段。
	if req.Project != "" || req.IDs != nil || req.Kind == "adr_tasks" || (len(req.Picks) > 0 && req.Kind != "adr") {
		writeErr(w, 400, errors.New("模板与关联任务不匹配"))
		return
	}
	picks := req.Picks
	if len(req.Picks) > 0 {
		req.IDs, err = m.st.decisionIDs(ctx, project, root, req.Picks)
		if err != nil {
			writeErr(w, 409, errors.New("关联任务已变化，请重新选择"))
			return
		}
		// 新模板类别使旧笔记提供者显式拒绝，避免忽略新增字段后静默创建无关联的草稿。
		req.Kind, req.Project, req.Picks = "adr_tasks", project, nil
	}
	raw, err := json.Marshal(req)
	if err != nil {
		writeErr(w, 400, errors.New("模板请求无效"))
		return
	}
	// 选任务与构造命令不持有跨模块事务，调用前必须复读主树，不能把请求送往已经解绑的旧目录。
	if current, readErr := m.st.readNoteBinding(ctx, project); readErr != nil || current != binding || ctx.Err() != nil || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("项目或身份已变化，请重新核对目录"))
		return
	}
	res, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), capKnowledgeCreate, json.RawMessage(raw))
	data, ok := res.([]byte)
	var receipt struct {
		ID     string `json:"id"`
		Parent string `json:"parent_id"`
	}
	if err != nil || !ok || !decodeProjectMessage(data, &receipt) || receipt.ID == "" || receipt.ID != strings.TrimSpace(receipt.ID) || strings.ContainsRune(receipt.ID, 0) || len(receipt.ID) > 256 || receipt.ID == root || receipt.Parent != root {
		writeErr(w, 409, errors.New("模板创建未确认，请检查笔记权限、目录版本和已有页面"))
		return
	}
	// 笔记可能已在原目录提交。只核对本模块的关联，不跨模块回滚，也不在新目录自动重建。
	if current, err := m.st.readNoteBinding(ctx, project); err != nil || current != binding {
		writeErr(w, 409, errors.New("主笔记已变化，请核对原目录，勿重复创建"))
		return
	}
	// 写入期间任务可能被回收或改名。换用原始选择版本复核，不能用新读取的任务悄悄替换用户选中的内容。
	if len(picks) > 0 {
		if _, err := m.st.decisionIDs(ctx, project, root, picks); err != nil {
			writeErr(w, 409, errors.New("关联任务已变化，请核对原目录中的草稿，勿重复创建"))
			return
		}
	}
	if ctx.Err() != nil || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("访问范围已变化，请先核对原目录"))
		return
	}
	writeJSON(w, 200, map[string]string{"id": receipt.ID, "parent_id": receipt.Parent, "scope": scope, "operation": req.Operation})
}
