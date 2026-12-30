// 看板位置草稿仅保留一次拖动意图。列顺序和连带移动的任务列表始终由项目在本机事务中计算。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dashbord/modules/projects/domain/board"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

var errPositionPending = errors.New("任务已移动，部分同步登记尚未完成，请稍后核对")

// positionDraftRequest 以位置请求中的目标和时间为唯一基线。协议没有任务正文、完整列或其他动作。
type positionDraftRequest struct {
	Scope     string              `json:"scope"`
	Operation string              `json:"operation_id"`
	Project   string              `json:"project_id"`
	Position  taskPositionRequest `json:"position"`
}

// positionReceipt 只保存本机防重所需摘要与提交范围。每张卡片独立覆盖旧回执，失效版本仍由任务事务拒绝。
type positionReceipt struct {
	operation, request [sha256.Size]byte
	changed            int
	first, last        int64
}

// handlePositionDraft 从 r（鉴权请求）读取拖动意图，向 w 写回原操作与变更数量，无返回值。
// 保留原始日期精度。身份、卡片或锚点已变化时返回冲突，提交后登记失败时保留草稿供用户补办。
func (m *Module) handlePositionDraft(w http.ResponseWriter, r *http.Request) {
	var req positionDraftRequest
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	in := req.Position
	if !in.valid() || !validDraftTarget(req.Operation, req.Project, in.ID, &in.UpdatedAt) {
		writeErr(w, http.StatusBadRequest, errors.New("看板草稿缺少任务、原版本或目标位置"))
		return
	}
	raw, err := json.Marshal(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("位置草稿无法解析"))
		return
	}
	receipt := positionReceipt{operation: sha256.Sum256([]byte(req.Scope + "/" + req.Operation)), request: sha256.Sum256(raw)}
	changed, err := m.st.applyPosition(r.Context(), req.Project, in, &receipt)
	if changed > 0 {
		m.planChanged("调整任务位置")
	}
	if err != nil {
		switch {
		case errors.Is(err, errTaskConflict), errors.Is(err, board.ErrUnfinished) || errors.Is(err, board.ErrBlocked) || errors.Is(err, board.ErrUnresolved):
			storeErr(w, err)
		case errors.Is(err, errPositionPending):
			writeErr(w, http.StatusServiceUnavailable, errPositionPending)
		default:
			writeErr(w, http.StatusInternalServerError, errors.New("无法确认看板移动，请稍后重试"))
		}
		return
	}
	writeJSON(w, 200, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "project_id": req.Project, "task_id": in.ID, "changed": receipt.changed})
}

// lookup 在 ctx 和 tx 指定的业务快照中验证 project、id（项目和卡片），返回是否已处理与冲突或查询错误。
// 相同操作号不能改变目标。任务被移除、回收或再次修改时只提示核对，不把历史版本写回当前看板。
func (p *positionReceipt) lookup(ctx context.Context, tx *sql.Tx, project, id string) (bool, error) {
	var digest []byte
	var version time.Time
	err := tx.QueryRowContext(ctx, `SELECT request_hash,result_version,changed,first_seq,last_seq
 FROM projects_local_position_receipts WHERE operation_hash=?`, p.operation[:]).Scan(&digest, &version, &p.changed, &p.first, &p.last)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(digest, p.request[:]) {
		return false, errTaskConflict
	}
	var current time.Time
	err = tx.QueryRowContext(ctx, "SELECT updated_at FROM projects_live_tasks WHERE id=? AND project_id=?", id, project).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !current.Equal(version)) {
		return false, errTaskConflict
	}
	return err == nil, err
}

// save 接收 ctx、tx（写事务）、id（移动目标）、version（结果版本）和 pending（本次全部变更），返回写入错误。
// SQLite 同时只有一个写事务，连续登记期间其他事务无法插入序号。无变化的移动保留空范围，不得触发全量恢复。
func (p *positionReceipt) save(ctx context.Context, tx *sql.Tx, id string, version time.Time, pending []removalChange) error {
	p.changed = len(pending)
	if p.changed > 0 {
		p.first, p.last = pending[0].seq, pending[p.changed-1].seq
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO projects_local_position_receipts(task_id,operation_hash,request_hash,result_version,changed,first_seq,last_seq)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(task_id) DO UPDATE SET operation_hash=excluded.operation_hash,request_hash=excluded.request_hash,
 result_version=excluded.result_version,changed=excluded.changed,first_seq=excluded.first_seq,last_seq=excluded.last_seq`,
		id, p.operation[:], p.request[:], version, p.changed, p.first, p.last)
	return err
}
