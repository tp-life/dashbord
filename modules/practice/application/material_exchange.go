// 资料交换用例只处理本模块拥有的书目和不可变保护点。文件编解码由传输适配器完成，导入、撤销共用调用者的事务。
package application

import (
	"dashbord/modules/practice/domain"
	"fmt"
	"slices"
)

// MaterialExchangeRepository 的查询和写入必须在同一工作单元。先写保护点，再写资料，失败时两者同时回滚。
type MaterialExchangeRepository interface {
	MaterialRepository
	// MaterialBatches 接收可选批次号，返回已确认保护点和存储错误。
	MaterialBatches(string) ([]domain.MaterialBatch, error)
	// AppendMaterialBatch 接收保护点，返回持久化或同步意图失败。
	AppendMaterialBatch(domain.MaterialBatch) error
}

// ShareMaterial 固定导出选择时的完整版本。只有逐份勾选才携带链接、具体章节、路径等定位。
type ShareMaterial struct {
	Material string   `json:"material"`
	Heads    []string `json:"heads"`
	Position bool     `json:"position"`
}

// ShareMaterials 接收只读仓储与逐项范围，返回经过脱敏的完整清单或选择失效错误。任何一项已变化都不生成半包。
func ShareMaterials(repo MaterialRepository, scope []ShareMaterial) (domain.MaterialPack, error) {
	var zero domain.MaterialPack
	if len(scope) == 0 || len(scope) > 200 {
		return zero, domain.ExchangeIssue("请先选择 1 至 200 份资料")
	}
	var entries []domain.PublicMaterial
	seen := map[string]bool{}
	for _, c := range scope {
		if len(c.Material) != 36 || seen[c.Material] {
			return zero, domain.ExchangeIssue("请核对导出范围，不能重复选择")
		}
		seen[c.Material] = true
		rows, err := repo.MaterialRevisions(c.Material)
		if err != nil {
			return zero, err
		}
		states, err := domain.MaterialHistory(rows)
		if err != nil {
			return zero, err
		}
		if len(states) != 1 || states[0].Status != "active" || !slices.Equal(states[0].Heads, c.Heads) {
			return zero, domain.ExchangeIssue("所选资料已变化，请重新选择后导出")
		}
		entries = append(entries, states[0].PublicEntry(c.Position))
	}
	return domain.NewMaterialPack(entries), nil
}

// ExchangeResult 分开表示临时预览、已保存的批次号与可撤销范围。撤销操作不接收客户端提交的反向值。
type ExchangeResult struct {
	// 操作号仅供导入后定位本批修订，页面不能用它替换保护点或提交其他撤销范围。
	Operations []string                    `json:"operations,omitempty"`
	Preview    *domain.MaterialPackPreview `json:"preview,omitempty"`
	Batches    []domain.MaterialProtection `json:"batches,omitempty"`
	Incomplete bool                        `json:"incomplete,omitempty"`
	ID         string                      `json:"id,omitempty"`
	Replayed   bool                        `json:"replayed,omitempty"`
}

// ExchangeMaterials 接收同一事务的仓储、动作、书目、映射错误、选择、已核对摘要和批次号，返回预览或提交结果。
// 按行失败只回报行号，避免把驱动错误中的私密数据返回给页面。重复的创建及撤销只读回执，不产生第二次同步写入。
func ExchangeMaterials(repo MaterialExchangeRepository, action string, items []domain.PublicMaterial, issues map[int]string, choices []domain.MaterialChoice, digest, batch string) (ExchangeResult, error) {
	var result ExchangeResult
	rows, err := repo.MaterialRevisions("")
	if err != nil {
		return result, err
	}
	states, err := domain.MaterialHistory(rows)
	if err != nil {
		return result, err
	}
	if action == "preview" {
		view, err := domain.InspectMaterials(items, issues, states)
		result.Preview = &view
		return result, err
	}
	batches, err := repo.MaterialBatches("")
	if err != nil {
		return result, err
	}
	if action == "history" || action == "undo" {
		list, pending := domain.MaterialProtections(batches, states)
		if action == "history" {
			return ExchangeResult{Batches: list, Incomplete: pending}, nil
		}
		for _, p := range list {
			if p.ID != batch {
				continue
			}
			if p.Undone {
				return ExchangeResult{ID: batch, Replayed: true}, nil
			}
			if p.Reason != "" {
				return result, domain.ExchangeIssue(p.Reason)
			}
			for i, r := range p.Undo {
				if err = repo.AppendMaterial(r); err != nil {
					return result, domain.ExchangeIssue(fmt.Sprintf("撤销第 %d 项失败，整批未改动", i+1))
				}
			}
			return ExchangeResult{ID: batch}, nil
		}
		return result, domain.ExchangeIssue("保护点尚未到达，请同步后重试")
	}
	if action != "import" || digest == "" {
		return result, domain.ExchangeIssue("请先预览资料包")
	}
	if prior := domain.PriorImport(items, choices, batches, states); prior.ID != "" {
		return ExchangeResult{ID: prior.ID, Operations: prior.Operations, Replayed: true}, nil
	}
	view, err := domain.InspectMaterials(items, issues, states)
	if err != nil {
		return result, err
	}
	updates, err := view.ImportMaterials(digest, choices, states)
	if err != nil {
		return result, err
	}
	protection := domain.NewMaterialBatch(updates)
	if err = repo.AppendMaterialBatch(protection); err != nil {
		return result, domain.ExchangeIssue("无法保存导入保护点，未写入资料")
	}
	for i, r := range updates {
		if err = repo.AppendMaterial(r); err != nil {
			return result, domain.ExchangeIssue(fmt.Sprintf("第 %d 项写入失败，已回滚整批资料", choices[i].Index+1))
		}
	}
	return ExchangeResult{ID: protection.ID, Operations: protection.Operations}, nil
}
