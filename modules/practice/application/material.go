// 资料用例只读取学习拥有的目录和引用。来源模块、原件以及授权范围不进入工作单元。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// MaterialRepository 由同一事务的存储适配器实现，避免资料关联与目标可见性来自两个不同版本。
type MaterialRepository interface {
	// MaterialRevisions 接收可选资料号，返回单份或全部资料修订及读取错误。
	MaterialRevisions(string) ([]domain.MaterialRevision, error)
	// StudyGoals 无参数，返回目标投影或查询错误。
	StudyGoals() ([]domain.Projection, error)
	// CitationCardAvailable 接收本模块卡号，返回是否允许建立普通资料引用及查询错误。
	CitationCardAvailable(string) (bool, error)
	// AppendMaterial 接收新修订，返回追加或同步登记错误。
	AppendMaterial(domain.MaterialRevision) error
}

// MaterialTarget 是选择器所需的最小可见范围。整目标的步骤号为空，回收后不返回原名称或步骤标题。
type MaterialTarget struct {
	domain.MaterialLink
	Title   string `json:"title"`
	Step    string `json:"step"`
	Subject string `json:"subject"`
}

// MaterialShelf 将可用目标和资料分开返回，找不到目标时保留资料与稳定编号，允许解除失效关联。
type MaterialShelf struct {
	Candidates  []domain.MaterialCandidates `json:"candidates,omitempty"`
	Comparisons []domain.MatchProtection    `json:"comparisons,omitempty"`
	Missing     bool                        `json:"match_missing,omitempty"`
	Items       []domain.MaterialState      `json:"items"`
	Targets     []MaterialTarget            `json:"targets"`
}

// ReadMaterials 接收只读事务仓储，返回资料及可关联的目标和步骤，查询失败时不以空列表覆盖页面内容。
func ReadMaterials(repo MaterialRepository) (MaterialShelf, error) {
	result := MaterialShelf{Targets: []MaterialTarget{}}
	rows, err := repo.MaterialRevisions("")
	if err != nil {
		return result, err
	}
	if result.Items, err = domain.MaterialHistory(rows); err != nil {
		return result, err
	}
	result.Candidates = domain.FindMaterialCandidates(result.Items)
	result.Comparisons, result.Missing = domain.MaterialMatchHistory(result.Items)
	goals, err := repo.StudyGoals()
	if err != nil {
		return result, err
	}
	for _, p := range goals {
		if p.Goal.Status == "trashed" {
			continue
		}
		target := MaterialTarget{MaterialLink: domain.MaterialLink{Goal: p.ID}, Title: p.Goal.Title, Subject: p.Goal.Subject}
		result.Targets = append(result.Targets, target)
		for _, n := range p.Goal.Nodes {
			target.Node, target.Step = n.ID, n.Title
			result.Targets = append(result.Targets, target)
		}
	}
	return result, nil
}

// ChangeMaterial 接收事务仓储、操作与当前秒数，返回已提交的修订或版本、关联及存储错误。先识别原样重试，防止再次分配序号。
func ChangeMaterial(repo MaterialRepository, c domain.MaterialCommand, at int64) (domain.MaterialRevision, error) {
	var zero domain.MaterialRevision
	if c.Citation != nil && c.Citation.CreationKey != "" {
		return zero, errors.New("普通引用不能创建制卡回执")
	}
	rows, err := repo.MaterialRevisions(c.Material)
	if err != nil {
		return zero, err
	}
	for _, r := range rows {
		if r.Matches(c) {
			return r, nil
		}
	}
	goals, err := repo.StudyGoals()
	if err != nil {
		return zero, err
	}
	next, err := domain.NextMaterial(rows, goals, c, at)
	if err != nil {
		return zero, err
	}
	// 只在新增或改定位时查卡，原卡删除和设备尚未同步均不阻止清理旧关联。原样重试已在读取历史后返回。
	if c.Citation != nil && !c.Citation.Detach {
		ok, err := repo.CitationCardAvailable(c.Citation.Card)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errors.New("卡片不可用或不允许建立资料关联")
		}
	}
	return next, repo.AppendMaterial(next)
}

// AttachGoalMaterials 接收与新目标共享事务的仓储、创建请求、秒级时间和操作号生成器，返回新关联的操作号及读取、版本或写入错误。
// 本用例不能单独提交。任一资料已失效时，外层回滚整个目标及之前写入的关联，杜绝只生成部分路线。
func AttachGoalMaterials(repo MaterialRepository, edit GoalEdit, at int64, next func() string) ([]string, error) {
	var receipts []string
	target := domain.Projection{ID: edit.ID, Goal: edit.Goal}
	// 按首次选择顺序处理各份资料，单个资料的章节汇总在同一个乐观版本检查中。
	groups := map[string][]domain.MaterialAttachment{}
	var order []string
	for _, ref := range edit.Materials {
		if len(groups[ref.Material]) == 0 {
			order = append(order, ref.Material)
		}
		groups[ref.Material] = append(groups[ref.Material], ref)
	}
	for _, material := range order {
		rows, err := repo.MaterialRevisions(material)
		if err != nil {
			return nil, err
		}
		revision, err := domain.AttachMaterial(groups[material], rows, target, next(), at)
		if err != nil {
			return nil, GoalConflict(err.Error())
		}
		if err = repo.AppendMaterial(revision); err != nil {
			return nil, err
		}
		receipts = append(receipts, revision.ID)
	}
	return receipts, nil
}

// BatchRepository 在目标写入事务内解析本模块的关联回执。只允许按首版中实际登记的编号查找资料。
type BatchRepository interface {
	MaterialRepository
	// MaterialByReceipt 接收资料修订号，返回资料编号或存储错误。尚未同步的回执返回空串。
	MaterialByReceipt(string) (string, error)
}

// WithdrawGoalMaterials 接收事务仓储、当前目标历史、撤销修订、时间与编号生成器，返回不完整、过期或写入错误。
// 撤销没有独立的删除通道，每份资料继续追加修订。任意一份无法核对时整笔回滚，已创建卡片及训练记录不参与。
func WithdrawGoalMaterials(repo BatchRepository, history []domain.Revision, change domain.Revision, at int64, next func() string) error {
	if len(history) != 1 || len(history[0].MaterialBatch) == 0 || !change.IsBatchWithdrawal() {
		return GoalConflict("仅能撤销未修改的资料目标批次，请刷新后核对")
	}
	for _, receipt := range history[0].MaterialBatch {
		material, err := repo.MaterialByReceipt(receipt)
		if err != nil {
			return err
		}
		if material == "" {
			return GoalConflict("批次尚未同步完整，请同步后重试")
		}
		rows, err := repo.MaterialRevisions(material)
		if err != nil {
			return err
		}
		rev, err := domain.WithdrawMaterial(history[0], receipt, rows, next(), at)
		if err != nil {
			return GoalConflict(err.Error())
		}
		if err = repo.AppendMaterial(rev); err != nil {
			return err
		}
	}
	return nil
}

// MaterialCardRepository 让编排层可以在同一工作单元创建普通问答卡和引用。卡片及资料分别使用自己的同步键。
type MaterialCardRepository interface {
	MaterialRepository
	// InsertMaterialCard 接收服务器分配的卡号和已验证的问答草稿，返回牌组失效、编号冲突或存储错误。
	InsertMaterialCard(string, domain.MaterialCardDraft) error
}

// CreateMaterialCard 接收事务仓储、待确认问答、服务端生成的卡号和秒级时间，返回实际卡号或错误。任何一次写入失败均交给外层回滚。
func CreateMaterialCard(repo MaterialCardRepository, draft domain.MaterialCardDraft, card string, at int64) (string, error) {
	draft, key, err := draft.Prepare()
	if err != nil {
		return "", err
	}
	rows, err := repo.MaterialRevisions(draft.Material)
	if err != nil {
		return "", err
	}
	revision, done, err := draft.PlanCitation(rows, key, card, at)
	if err != nil {
		return "", err
	}
	if done {
		return revision.Citation.Card, nil
	}
	if err = repo.InsertMaterialCard(card, draft); err != nil {
		return "", err
	}
	if err = repo.AppendMaterial(revision); err != nil {
		return "", err
	}
	return card, nil
}

// ReadingConflict 仅表示需要用户核对的永久拒绝，数据库暂时不可用应保留原操作号重试。
type ReadingConflict string

// Error 无参数，返回可显示的停点冲突原因，没有外部错误。
func (c ReadingConflict) Error() string { return string(c) }

// SaveReading 接收同一事务中的资料仓储 repo、行号操作 mark 和当前秒数 at，返回确认编号或读取、版本、写入错误。
// 复用资料修订的同步与备份入口。重复回执不再登记出站意图，不创建独立的设备进度表。
func SaveReading(repo MaterialRepository, mark domain.ReadingMark, at int64) (string, error) {
	rows, err := repo.MaterialRevisions(mark.Material)
	if err != nil {
		return "", err
	}
	next, fresh, err := domain.NextReading(rows, mark, at)
	if err != nil {
		return "", ReadingConflict(err.Error())
	}
	if fresh {
		if err := repo.AppendMaterial(next); err != nil {
			return "", err
		}
	}
	return next.ID, nil
}
