// 同义知识点合并用例。预览不写入，确认在同一事务核对目标、卡片、证据及关系版本，最终只追加一条可同步修订。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"slices"
)

// MergeRepository 在关系仓储上增加本模块的证据读取和普通卡片解析端口，禁止按卡片标题猜测关联。
type MergeRepository interface {
	RelationRepository
	// EvidenceHistory 接收可选概念号，返回证据历史或读取错误。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// MergeCards 接收评分号集合，返回去重的普通卡片或数据库错误。
	MergeCards([]string) ([]domain.MergeCard, error)
}

// ConceptMerge 接收事务仓储、选择、已见摘要、当前时间和摘要函数，返回影响范围、确认摘要或错误。
// 空摘要仅预览。回执丢失后按操作号、分支及方向识别重试，不因后续编辑而重复合并。
func ConceptMerge(repo MergeRepository, c domain.MergeChoice, confirm string, at int64, digest func(any) (string, error)) (domain.MergeImpact, string, error) {
	var zero domain.MergeImpact
	rows, err := repo.RelationRevisions("")
	if err != nil {
		return zero, "", err
	}
	for _, r := range rows {
		if r.ID != c.ID {
			continue
		}
		if confirm != "" && r.Edge == c.Edge && slices.Equal(r.Parents, c.Parents) && r.Merged == c.Merged && r.Value.Kind == "synonym" && !r.Removed && len(r.Parents) > 0 {
			return zero, confirm, nil
		}
		return zero, "", errors.New("操作号已用于其他关系修改")
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return zero, "", err
	}
	events, err := repo.EvidenceHistory("")
	if err != nil {
		return zero, "", err
	}
	plan, next, err := domain.PlanMerge(c, goals, rows, events, at)
	if err != nil {
		return zero, "", err
	}
	plan.Cards, err = repo.MergeCards(plan.Reviews)
	if err != nil {
		return zero, "", err
	}
	tag, err := digest(plan)
	if err != nil {
		return zero, "", err
	}
	if confirm == "" {
		return plan, tag, nil
	}
	if tag != confirm {
		return zero, "", errors.New("目标、资料、卡片、关系或证据已变化，请重新预览")
	}
	return plan, tag, repo.AppendRelation(next)
}
