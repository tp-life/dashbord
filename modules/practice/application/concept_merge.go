// 同义知识点合并用例。预览不写入，确认在同一事务核对目标、卡片、证据及关系版本，确认后将关系与改派目标修订一起提交。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"slices"
)

// MergeRepository 在关系仓储上增加本模块的证据读取和普通卡片解析端口，禁止按卡片标题猜测关联。
type MergeRepository interface {
	RelationRepository
	// AppendSplitGoal 接收拆分操作号 string 和目标修订 domain.Revision，返回本事务的写入或同步登记错误。
	AppendSplitGoal(string, domain.Revision) error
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
	// 同号重试必须有完全相同的步骤选择。回执不依赖重试时已变化的路线内容。
	splitKey := ""
	if len(c.Moves) > 0 {
		splitKey, err = digest(c.Moves)
		if err != nil {
			return zero, "", err
		}
	}
	for _, r := range rows {
		if r.ID != c.ID {
			continue
		}
		if confirm != "" && r.SplitKey == splitKey && r.Edge == c.Edge && slices.Equal(r.Parents, c.Parents) && r.Merged == c.Merged && r.Value.Kind == "synonym" && !r.Removed && len(r.Parents) > 0 {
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
	// 写入阶段与版本核对持有同一工作单元。任一目标失败时外层回滚，不留下部分拆分的路线。
	for _, change := range plan.Changes {
		if err = repo.AppendSplitGoal(c.ID, change); err != nil {
			return zero, "", err
		}
	}
	next.SplitKey = splitKey
	return plan, tag, repo.AppendRelation(next)
}
