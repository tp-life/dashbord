// 阶段变更是项目聚合上的独立命令，与归档、回收和服务控制分离。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/profile"
	"github.com/go-chi/chi/v5"
)

var errStageStale = errors.New("项目已变化或不可用，请刷新后重新选择阶段")

// changeStage 接收 ctx（请求上下文）、id（项目标识）、action（阶段命令）、expected（原编辑时间）。
// 返回版本、阶段、存储或同步登记错误。事务内核对用户看到的版本，不允许把过期暂停或恢复应用到另一阶段。
func (s *Store) changeStage(ctx context.Context, id, action string, expected time.Time) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var at time.Time
	var current, raw string
	var archived bool
	err = tx.QueryRowContext(ctx, "SELECT stage,archived,updated_at,lifecycle_json FROM projects_live_items WHERE id=? AND recycle_pending_at IS NULL", id).Scan(&current, &archived, &at, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errStageStale
	}
	if err != nil {
		return err
	}
	if !expected.Equal(at) || archived {
		return errStageStale
	}
	next, err := profile.ChangeStage(current, action, archived)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !now.After(at) {
		now = at.Add(time.Nanosecond)
	}
	// SQLite 同一快照内条件写入。其他连接已经改变目标时拒绝过期请求，不自动重试。
	result, err := tx.ExecContext(ctx, `UPDATE projects_items SET stage=?,updated_at=?,recycle_pending_at=?
		WHERE id=? AND stage=? AND archived=0 AND recycled_at IS NULL AND recycle_pending_at IS NULL`, next, now, now, id, current)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errStageStale
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 与项目资料共享可恢复回执。必须释放事务后再调用内核，失败时原项目保留待登记标记。
	if err = s.flushRecycle(recycleReceipt{"project", id, raw, now}, nil); err != nil {
		return errors.Join(errRecyclePending, err)
	}
	return nil
}

// handleStage 接收 w（HTTP 响应）和 r（带项目标识与原版本的请求），写回成功回执或可操作的错误，无返回值。
// 只接受一个显式命令。同步刷新不携带项目正文，避免事件泄漏本机路径和配置。
func (m *Module) handleStage(w http.ResponseWriter, r *http.Request) {
	var cmd struct {
		Action   string    `json:"action"`
		Expected time.Time `json:"expected_updated_at"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || cmd.Expected.IsZero() {
		writeErr(w, http.StatusBadRequest, profile.ErrStage)
		return
	}
	id := chi.URLParam(r, "id")
	err := m.st.changeStage(r.Context(), id, cmd.Action, cmd.Expected)
	if err == nil || errors.Is(err, errRecyclePending) {
		m.changed("项目阶段已更新")
	}
	switch {
	case errors.Is(err, errStageStale):
		writeErr(w, http.StatusConflict, errStageStale)
	case errors.Is(err, profile.ErrStage):
		writeErr(w, http.StatusBadRequest, profile.ErrStage)
	case errors.Is(err, errRecyclePending):
		storeErr(w, err)
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, errors.New("未确认项目阶段，请刷新后核对"))
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
