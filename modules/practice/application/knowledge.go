// 知识图谱用例在同一学习快照内读取路线和评估材料，不调用来源模块、AI 或其他外部服务。
package application

import (
	"dashbord/modules/practice/domain"
	"time"
)

// KnowledgeRepository 为只读端口，限定调用者可读取的学习数据，不提供任何写操作。
type KnowledgeRepository interface {
	// RelationRevisions 接收可选操作号，返回手动知识关系历史或读取错误。
	RelationRevisions(string) ([]domain.RelationRevision, error)
	// StudyGoals 无参数，返回目标投影及读取错误。
	StudyGoals() ([]domain.Projection, error)
	// StudyHistory 无参数，返回学习事实及读取错误。
	StudyHistory() ([]domain.StudyEvent, error)
	// EvidenceHistory 接收知识点号，空串表示不限，返回证据修订及读取错误。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// Training 无参数，返回验证证据所需的事实及读取错误。
	Training() (domain.TrainingFacts, error)
}

// ReadKnowledge 接收只读仓储和评估时刻，返回知识图谱或读取错误。证据为空时无需扫描题目和卡片，查询失败时不展示虚假的零等级。
func ReadKnowledge(repo KnowledgeRepository, now time.Time) (domain.KnowledgeMap, error) {
	var zero domain.KnowledgeMap
	goals, err := repo.StudyGoals()
	if err != nil {
		return zero, err
	}
	return knowledgeForGoals(repo, goals, now)
}

// ReadHomeKnowledge 接收只读仓储和当前时刻，返回工作台的场景回顾或读取错误。与图谱读取共享同一批目标，防止版本漂移。
func ReadHomeKnowledge(repo KnowledgeRepository, now time.Time) ([]domain.HomeConcept, error) {
	goals, err := repo.StudyGoals()
	if err != nil {
		return nil, err
	}
	graph, err := knowledgeForGoals(repo, goals, now)
	if err != nil {
		return nil, err
	}
	return graph.HomeConcepts(goals), nil
}

// knowledgeForGoals 接收同一快照内的仓储、目标投影和评估时刻，返回知识图谱。任一依赖不可读时不使用不完整的证据。
func knowledgeForGoals(repo KnowledgeRepository, goals []domain.Projection, now time.Time) (domain.KnowledgeMap, error) {
	var zero domain.KnowledgeMap
	history, err := repo.StudyHistory()
	if err != nil {
		return zero, err
	}
	events, err := repo.EvidenceHistory("")
	if err != nil {
		return zero, err
	}
	var facts domain.TrainingFacts
	if len(events) > 0 {
		facts, err = repo.Training()
		if err != nil {
			return zero, err
		}
	}
	rows, err := repo.RelationRevisions("")
	if err != nil {
		return zero, err
	}
	result := domain.BuildKnowledge(goals, history, events, facts, now)
	result.Relations, err = domain.ProjectRelations(goals, rows)
	result.Redirects = domain.ConceptRedirects(result.Relations)
	return result, err
}

// PreviewMaterials 接收学习仓储、已选步骤引用和标识生成器，返回按当前版本构造的路线草案或读取与校验错误。
// 草案不写操作记录。用户确认后，沿用学习目标的独立创建、重复提交保护和同步流程。
func PreviewMaterials(repo KnowledgeRepository, selection []domain.MaterialSelection, next func() string) (domain.MaterialPreview, error) {
	goals, err := repo.StudyGoals()
	if err != nil {
		return domain.MaterialPreview{}, err
	}
	return domain.DraftFromMaterials(goals, selection, next)
}
