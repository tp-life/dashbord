// 路线交换使用目标自身的修订历史作为保护点。用例只依赖学习域端口，文件大小、协议解码和事务均由外层适配器负责。
package application

import (
	"dashbord/modules/practice/domain"
	"fmt"
)

// RouteExchangeRepository 所有读取和追加必须使用同一工作单元。导入失败时撤销本批目标及同步意图，不修改既有学习事实。
type RouteExchangeRepository interface {
	// StudyGoals 无参数，返回有序目标投影或读取错误。
	StudyGoals() ([]domain.Projection, error)
	// StudyHistory 无参数，返回计划、会话及停点或读取错误。
	StudyHistory() ([]domain.StudyEvent, error)
	// MaterialRevisions 接收可选资料号，返回引用历史或读取错误。
	MaterialRevisions(string) ([]domain.MaterialRevision, error)
	// EvidenceHistory 接收可选概念号，返回能力证据或读取错误。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// RelationRevisions 接收可选关系号，返回知识关系或读取错误。
	RelationRevisions(string) ([]domain.RelationRevision, error)
	// AppendRouteRevision 接收已校验的导入或撤销操作，返回保存或登记同步失败。
	AppendRouteRevision(domain.Revision) error
}

// RouteSelection 锁定用户认可的导出版本，后台同步引入的新文本必须重新展示给用户。
type RouteSelection struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// RouteResult 按请求返回预检、保护点或提交计数。重试数量单列，避免误以为又生成了一份副本。
type RouteResult struct {
	Pack     *domain.RoutePack        `json:"pack,omitempty"`
	Matches  []domain.RouteMatch      `json:"matches,omitempty"`
	History  []domain.RouteProtection `json:"history,omitempty"`
	Saved    int                      `json:"saved"`
	Repeated int                      `json:"repeated"`
}

// ShareRoutes 接收当前目标和明确选择的版本，返回只含公开结构的清单。目标被回收、出现分支或超出范围时整批拒绝。
func ShareRoutes(goals []domain.Projection, scope []RouteSelection) (domain.RoutePack, error) {
	var items []domain.PublicRoute
	if len(scope) < 1 || len(scope) > 20 {
		return domain.RoutePack{}, domain.ExchangeIssue("请勾选 1 至 20 条路线")
	}
	for _, c := range scope {
		for _, g := range goals {
			if g.ID == c.ID && g.Version == c.Version && len(g.Conflicts) == 0 && g.Goal.Status != "trashed" {
				items = append(items, domain.PublicRouteOf(g.Goal))
				break
			}
		}
	}
	if len(items) != len(scope) {
		return domain.RoutePack{}, domain.ExchangeIssue("所选目标已变化、待处理或已回收，请刷新后重选")
	}
	pack := domain.NewRoutePack(items)
	return pack, pack.CheckManifest()
}

// routeHistory 接收仓储和目标快照，返回保护点与读取错误。只在查看或撤销时读取关联事实，普通导入不遍历个人历史。
func routeHistory(repo RouteExchangeRepository, goals []domain.Projection) ([]domain.RouteProtection, error) {
	events, err := repo.StudyHistory()
	if err != nil {
		return nil, err
	}
	materials, err := repo.MaterialRevisions("")
	if err != nil {
		return nil, err
	}
	evidence, err := repo.EvidenceHistory("")
	if err != nil {
		return nil, err
	}
	relations, err := repo.RelationRevisions("")
	if err != nil {
		return nil, err
	}
	return domain.RouteProtections(goals, events, materials, evidence, relations), nil
}

// ExchangeRoutes 接收事务内仓储、动作、已校验的文件、导出范围、逐项选择与撤销定位。返回可展示结果或冲突、读写错误。
// 确认时重读所有目标。任一写入失败直接返回错误，外层工作单元回滚先前项目，避免并发造成部分提交。
func ExchangeRoutes(repo RouteExchangeRepository, action string, pack domain.RoutePack, scope []RouteSelection, choices []domain.RouteChoice, undo RouteSelection) (RouteResult, error) {
	var result RouteResult
	goals, err := repo.StudyGoals()
	if err != nil {
		return result, err
	}
	switch action {
	case "export":
		data, err := ShareRoutes(goals, scope)
		return RouteResult{Pack: &data}, err
	case "preview":
		return RouteResult{Pack: &pack, Matches: domain.InspectRoutes(pack.Items, goals)}, nil
	case "import":
		rows, repeated, err := pack.ImportRoutes(choices, goals)
		if err != nil {
			return result, err
		}
		for _, r := range rows {
			if err = repo.AppendRouteRevision(r); err != nil {
				return result, domain.ExchangeIssue(fmt.Sprintf("无法保存目标「%.120s」，请核对容量后重试，本批已回滚", r.After.Title))
			}
		}
		return RouteResult{Saved: len(rows), Repeated: repeated}, nil
	case "history", "undo":
		list, err := routeHistory(repo, goals)
		if err != nil {
			return result, err
		}
		if action == "history" {
			return RouteResult{History: list}, nil
		}
		for _, p := range list {
			if p.ID != undo.ID {
				continue
			}
			if p.Undone {
				return RouteResult{Repeated: 1}, nil
			}
			if p.Reason != "" {
				return result, domain.ExchangeIssue(p.Reason)
			}
			if p.Version != undo.Version {
				break
			}
			if err = repo.AppendRouteRevision(p.Undo); err != nil {
				return result, err
			}
			return RouteResult{Saved: 1}, nil
		}
		return result, domain.ExchangeIssue("保护点已变化，请重新核对")
	default:
		return result, domain.ExchangeIssue("未知的路线包操作")
	}
}
