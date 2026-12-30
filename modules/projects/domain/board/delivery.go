// 交付请求以用户主动关联的完整提交为依据。检查目标分支可达性由仓库适配器负责，任务聚合决定能否推进。
package board

import (
	"errors"
	"maps"
	"strings"
)

// Delivery 是已经人工采纳的请求。目标分支是当时核实的项目配置，不保存本机目录或扫描快照。
type Delivery struct {
	Intent string `json:"intent"`
	Branch string `json:"branch"`
}

// Deliveries 以完整提交为键，只追加。删除研发关联、任务重开及普通快照回滚都不能重新消费旧提交。
type Deliveries map[string]Delivery

// Validate 无参数，返回历史中无效动作、完整提交或目标分支的错误。远端历史不触发任何工作流动作。
func (d Deliveries) Validate() error {
	for sha, row := range d {
		if !objectName.MatchString(sha) || (row.Intent != "fixes" && row.Intent != "closes") || strings.Contains(row.Branch, ":") || ValidateDevelopmentRef("branch:"+row.Branch) != nil {
			return errors.New("交付确认记录无效")
		}
	}
	return nil
}

// Merge 接收 other（另一台设备的历史），返回独立并集，无异常。同一提交在不同默认分支并发确认时稳定选取一条依据。
func (d Deliveries) Merge(other Deliveries) Deliveries {
	result := make(Deliveries, len(d)+len(other))
	maps.Copy(result, d)
	for sha, item := range other {
		old, ok := result[sha]
		if !ok || item.Intent < old.Intent || item.Intent == old.Intent && item.Branch < old.Branch {
			result[sha] = item
		}
	}
	return result
}

// HasCommitEvidence 接收 sha（完整提交标识），返回本任务是否有人工确认的提交依据，无异常。
// 撤销普通研发关联后不再允许取材。已经采纳过的交付仍有独立记录，任务重开不会抹除这项事实。
func (w Work) HasCommitEvidence(sha string) bool {
	if !objectName.MatchString(sha) {
		return false
	}
	if _, accepted := w.Deliveries[sha]; accepted {
		return true
	}
	for _, ref := range w.Development {
		if ref.Version%2 == 1 && ref.Value == "commit:"+sha {
			return true
		}
	}
	return false
}

// CanReviewCommit 接收 sha（待核实完整提交），返回该任务是否明确确认该提交且未采纳，无错误。
// 本机扫描缓存和任务编号无法证明任务身份，必须由用户在当前任务上先确认过关联。
func (w Work) CanReviewCommit(sha string) bool {
	_, used := w.Deliveries[sha]
	return !used && w.HasCommitEvidence(sha)
}

// DeliveryTarget 接收 layout（当前列）、location（原定位）、status（任务状态）、sha（已核实提交）和 choice（请求），
// 返回第一列相符的目的列或拒绝原因。没有待验证列时不回退到完成列，关闭还需用户逐次确认已有验收文字。
func (w Work) DeliveryTarget(layout Layout, location Location, status, sha string, choice Delivery) (Column, error) {
	if status == "done" || !w.CanReviewCommit(sha) {
		return Column{}, errors.New("请先在未完成任务中保存尚未处理的完整提交关联")
	}
	if err := (Deliveries{sha: choice}).Validate(); err != nil {
		return Column{}, err
	}
	semantic := "verify"
	if choice.Intent == "closes" {
		if strings.TrimSpace(w.Acceptance) == "" {
			return Column{}, errors.New("请先在任务中填写验收结果并保存")
		}
		semantic = "done"
	}
	if layout.Resolve(location.ColumnID, status).Semantic == semantic {
		return Column{}, errors.New("任务已经位于目标阶段")
	}
	for _, column := range layout.Columns() {
		if column.Semantic == semantic {
			return column, nil
		}
	}
	return Column{}, errors.New("请先在看板中配置待验证列，或手动处理该任务")
}
