// 面试复盘的出题适配器仅查询状态和薄弱标签。面试原文、评分与消息不参与出题，定位只在请求期间存在。
package practice

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
)

// InterviewWeaknesses 接收面试号 id，返回已完成复盘的标签投影、缺失时的空值或读取错误。
// 同一请求共用训练的事务快照，无需额外锁。跨端写入可能发生在同一秒，需把有序标签一起纳入版本核对。
func (s *Store) InterviewWeaknesses(id string) (*domain.InterviewWeaknesses, error) {
	var raw string
	var at int64
	err := s.db().QueryRow("SELECT weak_tags, updated_at FROM practice_interviews WHERE id=? AND status='finished'", id).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out domain.InterviewWeaknesses
	if err = json.Unmarshal([]byte(raw), &out.Tags); err != nil {
		return nil, err
	}
	out.Head = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", id, at, raw))))
	return &out, nil
}

// handleInterviewWeaknesses 接收响应流 w 和已认证请求 r，无返回值。点击出题后才获取工作区标识与最新弱项，绝不返回密钥。
// 授权失败、训练不完整或处于考试时不提供选项。这里只提供选择，真正的发送和发布均须再次核对。
func (m *Module) handleInterviewWeaknesses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	access, err := m.accessFor(r)
	if err != nil || access == nil || access.Scope == "" {
		writeJSON(w, 403, map[string]string{"error": "请重新核对学习工作区身份"})
		return
	}
	// 工作区时间会读取复习时区，须在占用只读事务连接前取得，避免单连接主库等待自己释放连接。
	now := m.now()
	// 限时考试和面试投影在同一只读快照内查询，结束后只回滚，无业务写入。
	tx, err := m.Store.wb.DB().Begin()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法读取训练记录"})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	board, err := unit.DrillBoard()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法读取训练记录"})
		return
	}
	if err = board.CheckTopicAccess(now); err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	points, err := unit.InterviewWeaknesses(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "无法读取复盘薄弱项"})
		return
	}
	if points == nil {
		writeJSON(w, 409, map[string]string{"error": "面试已删除或尚未结束，请核对记录"})
		return
	}
	// 无模型时复盘可以没有标签，仍允许本人手填考察点。统一空数组，避免浏览器把空值当作加载中。
	if points.Tags == nil {
		points.Tags = []string{}
	}
	writeJSON(w, 200, map[string]any{"scope": access.Scope, "points": points})
}
