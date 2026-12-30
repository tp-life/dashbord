// 学习首页趋势由已有同步记录实时重算，不新建表、缓存或偏好。网络失败不覆盖上一次成功读取的统计。
package practice

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// WeekPractice 无参数，返回普通算法作答、未撤销普通卡片评分的时间与读取错误。
// 由外层只读事务保证算法作答、训练复核和卡片撤销属于同一快照。只查评分时刻，避免装入卡片正反面，不需要写锁。
func (s *Store) WeekPractice() ([]domain.AttemptFact, []int64, error) {
	attempts, err := s.attemptFacts(true)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db().Query(`SELECT r.reviewed_at FROM practice_card_reviews r
 JOIN practice_cards c ON c.id=r.card_id WHERE c.source_kind!='interview'
 AND NOT EXISTS (SELECT 1 FROM practice_review_voids v WHERE v.id=r.id)`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var reviews []int64
	for rows.Next() {
		var at time.Time
		if err = rows.Scan(&at); err != nil {
			return nil, nil, err
		}
		reviews = append(reviews, at.Unix())
	}
	return attempts, reviews, rows.Err()
}

// studyWeek 接收请求上下文 ctx 和首次访问的备用时区 zone，返回同一快照内的双周数据或读取错误。
// 在事务内读取已确认时区，避免另一端恰好修改规划日时统计窗口与来源发生错位。只读事务在响应编码前释放。
func (m *Module) studyWeek(ctx context.Context, zone string) (domain.WeekView, error) {
	var zero domain.WeekView
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	tx, err := m.Store.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	s := &Store{wb: m.Store.wb, tx: tx}
	now, err = s.reportClock(now, zone)
	if err != nil {
		return zero, err
	}
	return application.ReadWeek(s, now)
}

// handleStudyWeek 接收响应流 w 和查询请求 r，无返回值。拒绝浏览器缓存，读取失败只提供可重试提示，不泄露数据库信息。
func (m *Module) handleStudyWeek(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	view, err := m.studyWeek(r.Context(), r.URL.Query().Get("device_zone"))
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "本周学习记录暂时无法读取，请稍后重试。"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}
