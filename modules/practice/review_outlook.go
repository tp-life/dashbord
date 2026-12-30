// 复习日历只在展开时读取。按现有 practice 评分、策略和日界即时重建，风险和建议量属于可再生投影，不进入同步、离线副本或备份。
package practice

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
)

// outlookSnapshot 接收请求上下文 ctx 与服务端时间 now，返回同一快照中的策略、待同步标志、排期时间和有效评分组。
// 设置存取可能借用宿主的独立连接，先在事务外获取旧档案判定，再用同一只读事务核对实际策略、日界、暂停状态和评分。
// 读取失败时返回原始错误，不拼接不同版本。查询完成后立即释放事务，模型重放不阻塞并发写入。
func (s *Store) outlookSnapshot(ctx context.Context, now time.Time) (domain.ReviewPolicy, bool, time.Time, []reviewUnit, error) {
	var empty domain.ReviewPolicy
	env, err := s.reviewEnv()
	if err != nil {
		return empty, false, now, nil, err
	}
	tx, err := s.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, false, now, nil, err
	}
	defer tx.Rollback()
	view := &Store{wb: s.wb, tx: tx}
	head, waiting, err := view.reviewHead(env)
	if err != nil {
		return empty, false, now, nil, err
	}
	now, err = view.reviewTime(now)
	if err != nil {
		return empty, false, now, nil, err
	}
	units, err := view.reviewInputs()
	if err != nil {
		return empty, false, now, nil, err
	}
	return head.Policy, waiting, now, units, tx.Commit()
}

// handleReviewOutlook 接收响应写入器 w 和请求 r，返回九十个规划日的汇总，无函数返回值。缺少完整数据时明确报错，取消时停止继续重放。
// 与策略模拟共用有效单元筛选，但不下发卡面、题目标识、面试原文、提示或评分详情。休假和额度只影响实际派发。
func (m *Module) handleReviewOutlook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	policy, waiting, now, units, err := m.Store.outlookSnapshot(r.Context(), m.now())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法读取完整复习记录，请稍后重试"})
		return
	}
	states := make([]domain.OutlookUnit, 0, len(units))
	for _, u := range units {
		if r.Context().Err() != nil {
			return
		}
		if !u.Active {
			continue
		}
		states = append(states, domain.OutlookUnit{State: replayUnit(policy, u.Events, now), Problem: strings.HasPrefix(u.Key, "problem:")})
	}
	writeJSON(w, http.StatusOK, struct {
		domain.ReviewOutlook
		Waiting bool `json:"waiting"`
	}{domain.BuildReviewOutlook(policy, states, now), waiting})
}

// handleRetentionAdvice 接收响应流 w 和请求 r，返回保持率校准汇总，无函数返回值。参数错误或历史不可用时拒绝推断。
// 复用日历的只读事务取得同一时点的可见范围。模型在事务释放后独立重放，私密面试卡和停用单元不参与统计。
func (m *Module) handleRetentionAdvice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	target, err := strconv.Atoi(r.URL.Query().Get("target"))
	policy := domain.DefaultPolicy(true)
	policy.Retention = float64(target) / 100
	if err != nil || policy.Validate() != nil {
		writeJSON(w, 400, map[string]string{"error": "请填写 70 到 97 的整数目标保持率"})
		return
	}
	_, waiting, now, units, err := m.Store.outlookSnapshot(r.Context(), m.now())
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法读取复习记录，请稍后重试"})
		return
	}
	if waiting {
		writeJSON(w, 409, map[string]string{"error": errWaitingPolicy.Error()})
		return
	}
	calibration := domain.NewRetentionCalibration(target)
	for _, unit := range units {
		if r.Context().Err() != nil {
			return
		}
		if unit.Active && !unit.Private && len(unit.Events) > 1 {
			calibration.Observe(unit.Events, now, infrastructure.NewMemoryModel(policy))
		}
	}
	writeJSON(w, 200, calibration.Advice())
}
