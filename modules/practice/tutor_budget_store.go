// 导师预算的 SQLite 与同步适配。规则修订跨设备保留，设备记账身份、调用明细及实际占用不复制，避免恢复后重复消费。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"time"
)

// budgetHistory 接收可选修订号 id，返回当前事务可见的修订或读取、解析错误。关闭游标后再读取本机身份以兼容单连接。
func (s *Store) budgetHistory(id string) ([]domain.BudgetRule, error) {
	rows, err := s.db().Query("SELECT body FROM practice_tutor_budgets WHERE ?='' OR id=? ORDER BY id", id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rules []domain.BudgetRule
	for rows.Next() {
		var body string
		var r domain.BudgetRule
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &r); err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}

// budgetPolicy 无参数，返回完整预算投影、设备记账标识与读取错误。未在此设备设置预算时不生成本机标识。
func (s *Store) budgetPolicy() (domain.BudgetPolicy, string, error) {
	rows, err := s.budgetHistory("")
	if err != nil {
		return domain.BudgetPolicy{}, "", err
	}
	var local string
	if err = s.db().QueryRow("SELECT coalesce(max(service),'') FROM practice_tutor_service").Scan(&local); err != nil {
		return domain.BudgetPolicy{}, "", err
	}
	policy, err := domain.ReplayBudgets(rows)
	return policy, local, err
}

// decodeBudget 接收预算同步消息 rec，返回规范修订或键名、摘要、父项和范围错误。停用使用显式版本，不接受删除。
func decodeBudget(rec syncer.ChangeRecord) (domain.BudgetRule, error) {
	var r domain.BudgetRule
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || json.Unmarshal(rec.Payload, &r) != nil || r.ID != rec.EntityID || uuid.Validate(r.ID) != nil || r.Service != "" && uuid.Validate(r.Service) != nil || makeRec("tutor_budget", r.ID, r).Hash != rec.Hash {
		return r, errors.New("导师预算标识或摘要无效")
	}
	for _, id := range r.Parents {
		if uuid.Validate(id) != nil {
			return r, errors.New("预算父版本标识无效")
		}
	}
	return r, r.Validate()
}

// applyBudget 接收一条本地或远端规则，返回是否新增和规范摘要或存储错误。事务由调用方持有，远端合入不登记出站。
func (s *Store) applyBudget(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	r, err := decodeBudget(rec)
	if err != nil {
		return zero, err
	}
	old, err := s.budgetHistory(r.ID)
	if err != nil {
		return zero, err
	}
	if len(old) > 0 {
		if makeRec("tutor_budget", r.ID, old[0]).Hash != rec.Hash {
			return zero, application.BudgetRejected("预算修订号已被使用")
		}
	} else {
		if _, err = s.db().Exec("INSERT INTO practice_tutor_budgets(id,body) VALUES(?,?)", r.ID, string(rec.Payload)); err != nil {
			return zero, err
		}
		if _, _, err = s.budgetPolicy(); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NotifyChange: len(old) == 0, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

// saveBudget 接收操作号、预览分支、用户额度和服务端确认的计价路由，返回过期、校验或提交错误。同号重试不能生成另一份预算。
func (s *Store) saveBudget(id string, parents []string, limits domain.TutorLimits, route string) error {
	// 事务回调接收当前工作单元 u，返回写入错误。首次创建记账身份、核对父项、追加规则和同步意图原子提交。
	return s.write(func(u *Store) error {
		if _, err := u.db().Exec("INSERT OR IGNORE INTO practice_tutor_service(id,service) VALUES(1,?)", uuid.NewString()); err != nil {
			return err
		}
		policy, local, err := u.budgetPolicy()
		if err != nil {
			return err
		}
		old, err := u.budgetHistory(id)
		if err != nil {
			return err
		}
		if len(old) > 0 {
			r := old[0]
			r.TutorLimits, r.Parents, r.PriceRoute = limits, parents, route
			_, err = u.applyBudget(makeRec("tutor_budget", id, r))
			return err
		}
		r, err := policy.Revise(id, parents, limits, local, route)
		if err != nil {
			return application.BudgetRejected(err.Error())
		}
		result, err := u.applyBudget(makeRec("tutor_budget", id, r))
		if err == nil && result.NotifyChange {
			u.recordSyncChange("tutor_budget", id, false)
		}
		return err
	})
}

// budgetMeters 接收服务端时间 now，返回本服务全部身份今日及本月占用和读取错误。单次查询覆盖两个周期，预留时与写入共用事务。
func (s *Store) budgetMeters(now time.Time) (day, month domain.TutorMeter, err error) {
	y, m, d := now.Date()
	first := time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	// 跳过明确未发送和人工确认免费的调用。部分回执仍计入已知用量，并保留预留差额；已结算时按回执计量，迟到的真实超额计入下次检查。
	// 对时钟回拨保持保守，未来时间的流水也纳入本期，不能通过回拨时钟重复领取限额。
	err = s.db().QueryRow(`WITH meter AS (
 SELECT started>=? AS current_day,CASE WHEN input_tokens>0 AND output_tokens>0 THEN input_tokens+output_tokens ELSE max(reserved,input_tokens+output_tokens) END AS tokens,
 CASE WHEN input_tokens>0 AND output_tokens>0 THEN 0 ELSE max(0,reserved-input_tokens-output_tokens) END AS held, cost_micros AS cost
 FROM practice_tutor_calls WHERE started>=? AND state NOT IN ('skipped','discarded_free','unknown_free','done_free','invalid_free'))
 SELECT count(*),coalesce(sum(tokens),0),coalesce(sum(held),0),coalesce(sum(cost),0),coalesce(sum(cost=0),0),
 coalesce(sum(current_day),0),coalesce(sum(current_day*tokens),0),coalesce(sum(current_day*held),0),coalesce(sum(current_day*cost),0),coalesce(sum(current_day*(cost=0)),0)
 FROM meter`, today.Unix(), first.Unix()).Scan(&month.Calls, &month.Tokens, &month.Held, &month.Micros, &month.Unpriced, &day.Calls, &day.Tokens, &day.Held, &day.Micros, &day.Unpriced)
	return
}

// CurrentBudget 无参数，返回本机允许使用的规则或禁用、冲突和读取错误。用于发送前及回执交付前再次核验权限。
func (s *Store) CurrentBudget() (domain.BudgetRule, error) {
	policy, local, err := s.budgetPolicy()
	if err != nil {
		return domain.BudgetRule{}, errors.New("无法核对导师预算")
	}
	return policy.Current(local)
}

// PreviewBudget 接收实际提示 prompt 和计价路由 route，返回预估或超限错误。只读查询不占名额，正式调用在写事务内重复核验。
func (s *Store) PreviewBudget(prompt domain.TutorPrompt, route string) (domain.TutorQuote, error) {
	r, err := s.CurrentBudget()
	if err != nil {
		return domain.TutorQuote{}, err
	}
	q := r.Quote(prompt, route)
	day, month, err := s.budgetMeters(time.Now())
	if err != nil {
		return q, errors.New("无法读取预算用量")
	}
	return q, r.Check(q, day, month)
}
