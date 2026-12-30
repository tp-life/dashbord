// 需求是项目计划中的独立聚合。任务引用只保存稳定标识，正文与关联版本共用一行和一个出站身份。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/requirement"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// requirementPayload 是跨设备的规范记录。本机编辑版本、登记进度与任务标题不随需求重复上传。
type requirementPayload struct {
	requirement.Content
	ProjectID string            `json:"project_id"`
	Links     requirement.Links `json:"task_links"`
	Life      *lifecycle.State  `json:"lifecycle,omitempty"`
}

// validate 无参数，返回结构、内容、关系或回收版本错误。禁止缺失整个关系集合时静默清空旧关联。
func (p requirementPayload) validate() error {
	if strings.TrimSpace(p.ProjectID) == "" || p.Links == nil {
		return errors.New("需求缺少项目或任务关联信息")
	}
	return errors.Join(p.Content.Validate(), p.Links.Validate(), p.Life.Validate())
}

// requirementRecord 在便携正文之外携带当前设备的稳定标识和乐观并发令牌。
type requirementRecord struct {
	requirementPayload
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

const requirementSelect = `SELECT id,project_id,title,background,proposal,criteria,conclusion,links_json,lifecycle_json,updated_at FROM projects_requirements`

// scanRequirement 接收 r（单行或游标），返回完整需求或读取、版本错误。损坏记录不得以空关系覆盖其他设备。
func scanRequirement(r rowScanner) (requirementRecord, error) {
	var item requirementRecord
	var links, life string
	if err := r.Scan(&item.ID, &item.ProjectID, &item.Title, &item.Background, &item.Proposal, &item.Criteria, &item.Conclusion, &links, &life, &item.UpdatedAt); err != nil {
		return item, err
	}
	if err := json.Unmarshal([]byte(links), &item.Links); err != nil {
		return item, errors.New("需求任务关系损坏")
	}
	state, err := readLifecycle(life)
	if err != nil {
		return item, err
	}
	item.Life = state
	return item, item.validate()
}

// readRequirements 接收 db（连接池或事务）、project（项目标识，空表示全部）和 all（含回收项），返回需求列表和读取错误。
// 单次查询使用同一快照。回收项仍属于同步集合，不允许被内核误判为永久删除。
func readRequirements(db projectRows, project string, all bool) ([]requirementRecord, error) {
	q := requirementSelect + " WHERE 1=1"
	var args []any
	if project != "" {
		q += " AND project_id=?"
		args = append(args, project)
	}
	if !all {
		q += " AND recycled_at IS NULL AND project_id IN (SELECT id FROM projects_live_items)"
	}
	rows, err := db.Query(q+" ORDER BY updated_at DESC,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []requirementRecord{}
	for rows.Next() {
		item, err := scanRequirement(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// putRequirement 接收 tx（调用方事务）、item（完整需求）、local（是否登记本机修改），返回归属或写入错误。
// 同一标识不得迁移到另一项目。远端到达顺序不确定，缺少父项目时交由同步器延后，不主动创建虚假父项。
func putRequirement(tx *sql.Tx, item requirementRecord, local bool) error {
	if err := item.validate(); err != nil {
		return err
	}
	links, err := json.Marshal(item.Links)
	if err != nil {
		return err
	}
	life, err := lifecycleJSON(item.Life)
	if err != nil {
		return err
	}
	var pending any
	parent := "projects_items"
	if local {
		parent = "projects_live_items"
		pending = item.UpdatedAt
	}
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM "+parent+" WHERE id=?)", item.ProjectID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	res, err := tx.Exec(`INSERT INTO projects_requirements(id,project_id,title,background,proposal,criteria,conclusion,links_json,lifecycle_json,updated_at,recycle_pending_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,background=excluded.background,
 proposal=excluded.proposal,criteria=excluded.criteria,conclusion=excluded.conclusion,links_json=excluded.links_json,
 lifecycle_json=excluded.lifecycle_json,updated_at=excluded.updated_at,recycle_pending_at=excluded.recycle_pending_at
 WHERE projects_requirements.project_id=excluded.project_id`, item.ID, item.ProjectID, item.Title, item.Background, item.Proposal, item.Criteria, item.Conclusion, string(links), life, item.UpdatedAt, pending)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errRequirementConflict
	}
	return nil
}

var errRequirementConflict = errors.New("需求或关联任务已变化，请刷新后核对")

// requirementCommand 将可编辑内容和期望关联集合与版本分开。用户不能提交关系时钟或生命周期。
type requirementCommand struct {
	requirement.Content
	ID        string     `json:"id"`
	Operation string     `json:"operation_id"`
	Expected  *time.Time `json:"expected_updated_at"`
	Tasks     []string   `json:"task_ids"`
}

// saveRequirement 接收 ctx（请求上下文）、project（所属项目）与 cmd（编辑意图），返回保存结果、是否写入和业务或存储错误。
// 本机写入与回收、清理及补登记串行。读取原版、核对新增关系和写入在同一 SQLite 事务内，提交后才访问内核账本。
func (s *Store) saveRequirement(ctx context.Context, project string, cmd requirementCommand) (requirementRecord, bool, error) {
	var zero requirementRecord
	cmd.Title = strings.TrimSpace(cmd.Title)
	if err := cmd.Content.Validate(); err != nil {
		return zero, false, err
	}
	if !validDraftTarget(cmd.Operation, project, cmd.ID, cmd.Expected) || cmd.Tasks == nil {
		return zero, false, errors.New("请提供需求操作号、原版本和关联任务列表")
	}
	id := cmd.ID
	if id == "" {
		op, _ := uuid.Parse(cmd.Operation)
		id = uuid.NewSHA1(op, []byte("projects.requirement.v1/"+project)).String()
	}
	if err := s.beginProjectWrite(); err != nil {
		return zero, false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	old, err := scanRequirement(tx.QueryRow(requirementSelect+" WHERE id=?", id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return zero, false, err
	}
	exists := err == nil
	if exists && (old.ProjectID != project || old.Life != nil && old.Life.RecycledAt != nil) || !exists && cmd.ID != "" {
		return zero, false, errRequirementConflict
	}
	links, added, err := old.Links.Select(cmd.Tasks)
	if err != nil {
		return zero, false, err
	}
	// 原任务可能暂时回收或尚未到达。只对本次新增关系查询当前快照，避免编辑正文时误删悬空引用。
	for _, task := range added {
		var valid bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM projects_live_tasks WHERE id=? AND project_id=?)", task, project).Scan(&valid); err != nil {
			return zero, false, err
		}
		if !valid {
			return zero, false, errRequirementConflict
		}
	}
	if exists && old.Content == cmd.Content && maps.Equal(old.Links, links) {
		// 相同请求可能在提交回执前断线。父项目已隐藏时禁止借重试读出正文。
		var active bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_live_items WHERE id=?)", project).Scan(&active); err != nil {
			return zero, false, err
		}
		if !active {
			return zero, false, ErrNotFound
		}
		if err = tx.Rollback(); err != nil {
			return zero, false, err
		}
		if err = s.recoverEntityReceipt("requirement", id); err != nil {
			return zero, false, errors.Join(errRecyclePending, err)
		}
		return old, false, nil
	}
	if exists && (cmd.Expected == nil || !old.UpdatedAt.Equal(*cmd.Expected)) {
		return zero, false, errRequirementConflict
	}
	item := requirementRecord{ID: id, UpdatedAt: time.Now().UTC(), requirementPayload: requirementPayload{Content: cmd.Content, ProjectID: project, Links: links, Life: old.Life}}
	if err = putRequirement(tx, item, true); err != nil {
		return zero, false, err
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	if err = s.recoverEntityReceipt("requirement", id); err != nil {
		return zero, true, errors.Join(errRecyclePending, err)
	}
	return item, true, nil
}

// handleSaveRequirement 接收 w（响应写入器）与 r（新建或编辑请求），无返回值。校验失败或版本冲突保留原表单。
func (m *Module) handleSaveRequirement(w http.ResponseWriter, r *http.Request) {
	var cmd requirementCommand
	if !decode(w, r, &cmd) {
		return
	}
	item, changed, err := m.st.saveRequirement(r.Context(), chi.URLParam(r, "id"), cmd)
	if changed {
		m.changed("保存需求")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// handleRecycleRequirement 接收 w（响应写入器）与 r（带原版本的回收请求），无返回值。冲突要求重新读取，关联任务不跟随回收。
func (m *Module) handleRecycleRequirement(w http.ResponseWriter, r *http.Request) {
	m.removePlanItem(w, r, "requirement", chi.URLParam(r, "rid"), "回收需求")
}

// handleRequirementDraft 接收 w（响应写入器）与 r（已登录工作区的手动提交），无返回值。
// 草稿正文、操作号和原版本只由用户确认后送达，服务端同时核对工作区及项目归属，失败不签发回执。
func (m *Module) handleRequirementDraft(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope     string     `json:"scope"`
		Operation string     `json:"operation_id"`
		Project   string     `json:"project_id"`
		Target    string     `json:"requirement_id"`
		Expected  *time.Time `json:"expected_updated_at"`
		Input     struct {
			requirement.Content
			Tasks []string `json:"task_ids"`
		} `json:"input"`
	}
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	item, changed, err := m.st.saveRequirement(r.Context(), req.Project, requirementCommand{
		Content: req.Input.Content, ID: req.Target, Operation: req.Operation, Expected: req.Expected, Tasks: req.Input.Tasks,
	})
	if changed {
		m.changed("保存需求")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "requirement": item})
}
