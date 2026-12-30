// 同题历史对比使用本工作区的普通算法作答。目录只读摘要，选定两次后才返回对应的代码和笔记，不拉取外部题面或访问模型。
package practice

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// solutionIndex 描述一次可选作答。时间相同时通过稳定编号区分，不能凭编号推断实际完成的先后。
type solutionIndex struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Grade string    `json:"grade"`
}

// solutionHistory 接收题目标识和快照时间，返回可比较的普通作答目录或数据库错误。
// 与考试检查共享同一只读事务，无需额外锁。目录不加载代码、备注或点评，避免长历史拖慢选取和大量传输。
func (s *Store) solutionHistory(slug string, now time.Time) ([]solutionIndex, error) {
	rows, err := s.db().Query("SELECT id,finished_at,grade FROM practice_attempts WHERE slug=? AND deleted=0 AND mode!='interview' ORDER BY finished_at,id", slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []solutionIndex{}
	for rows.Next() {
		var item solutionIndex
		if err = rows.Scan(&item.ID, &item.At, &item.Grade); err != nil {
			return nil, err
		}
		if !item.At.After(now) {
			items = append(items, item)
		}
	}
	return items, rows.Err()
}

// handleSolutions 接收响应 w 与已认证的请求 r，返回目录或一对本人作答，无函数返回值。
// 选择失效、账号变动或记录不齐时整对拒绝，不能按序号自动改看其他历史版本。所有结果禁止浏览器缓存。
func (m *Module) handleSolutions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	slug := chi.URLParam(r, "slug")
	left, right := r.URL.Query().Get("left"), r.URL.Query().Get("right")
	pair := left != "" || right != ""
	if slug == "" || pair && (left == "" || right == "" || left == right) {
		writeJSON(w, 400, map[string]string{"error": "请选择同一题的两次不同作答"})
		return
	}
	// 身份核验和时区设置在事务前读取，单连接设备不能在持有快照时再从主库借第二个连接。
	access, err := m.accessFor(r)
	if err != nil || access == nil || access.Scope == "" || pair && access.Scope != r.Header.Get("X-Practice-Scope") {
		writeJSON(w, 403, map[string]string{"error": "请在原学习工作区重新选择作答"})
		return
	}
	now := m.now()
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法读取训练记录"})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	board, err := unit.DrillBoard()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法核对训练状态"})
		return
	}
	if board.CheckTopicAccess(now) != nil {
		writeJSON(w, 409, map[string]string{"error": "考试中或训练记录不完整，暂不能对比解法"})
		return
	}
	if !pair {
		rows, err := unit.solutionHistory(slug, now)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "无法读取作答目录"})
			return
		}
		writeJSON(w, 200, map[string]any{"scope": access.Scope, "items": rows})
		return
	}
	out := make([]PracticeAttempt, 0, 2)
	for _, id := range []string{left, right} {
		row, err := unit.GetPracticeAttempt(id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			writeJSON(w, 503, map[string]string{"error": "暂时无法读取解法"})
			return
		}
		if row == nil || row.Slug != slug || row.Deleted || row.Mode == "interview" || row.FinishedAt.After(now) {
			writeJSON(w, 409, map[string]string{"error": "作答已失效或不属于此题，请重新选择"})
			return
		}
		// 仅比较个人解法与当时的验证情况，第三方模型的点评不进入对照区。
		row.AIReview = ""
		out = append(out, *row)
	}
	writeJSON(w, 200, out)
}
