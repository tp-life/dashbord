// 书目整理共用学习资料仓储。只读取同一授权工作区的现有书目与目标，不向来源请求正文，也不改写原件。
package application

import "dashbord/modules/practice/domain"

// MatchRequest 的正向操作必须指定双方版本，撤销只接收之前的主操作号。两者均由外层请求取得明确确认。
type MatchRequest struct {
	Manual  bool                 `json:"manual,omitempty"`
	Keep    string               `json:"keep"`
	Heads   []string             `json:"heads"`
	Choice  domain.MaterialMatch `json:"choice"`
	Undo    string               `json:"undo"`
	Confirm bool                 `json:"confirm"`
}

// ApplyMaterialMatch 接收事务仓储和确认请求，返回本次写入条数或版本、引用、持久化错误。原操作重发返回零，不重复登记同步。
func ApplyMaterialMatch(repo MaterialRepository, req MatchRequest) (int, error) {
	if !req.Confirm {
		return 0, domain.ExchangeIssue("请先核对保留内容")
	}
	rows, err := repo.MaterialRevisions("")
	if err != nil {
		return 0, err
	}
	states, err := domain.MaterialHistory(rows)
	if err != nil {
		return 0, err
	}
	var changes []domain.MaterialRevision
	if req.Undo != "" {
		history, _ := domain.MaterialMatchHistory(states)
		for _, p := range history {
			if p.ID != req.Undo {
				continue
			}
			if p.Undone {
				return 0, nil
			}
			if p.Reason != "" {
				return 0, domain.ExchangeIssue(p.Reason)
			}
			changes = p.Undo
		}
		if len(changes) == 0 {
			return 0, domain.ExchangeIssue("未找到可撤销的核对记录")
		}
	} else {
		var a, b domain.MaterialState
		for _, s := range states {
			if s.Material == req.Keep {
				a = s
			}
			if s.Material == req.Choice.Source {
				b = s
			}
		}
		goals, err := repo.StudyGoals()
		if err != nil {
			return 0, err
		}
		changes, err = req.Choice.PlanConfirmed(a, req.Heads, b, goals, req.Manual)
		if err != nil {
			return 0, err
		}
	}
	for _, r := range changes {
		if err = repo.AppendMaterial(r); err != nil {
			return 0, err
		}
	}
	return len(changes), nil
}
