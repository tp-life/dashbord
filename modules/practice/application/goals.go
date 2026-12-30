// Package application 编排目标创建与修订。仓储承担版本比较和提交，领域对象负责学习规则。
package application

import (
	"context"
	"dashbord/modules/practice/domain"
)

// GoalRepository 使用同一事务核对原版本并登记修订，所有者由当前宿主的库决定。
type GoalRepository interface {
	// SaveGoal 接收上下文和完整编辑，返回明确的 GoalConflict 或暂时无法确认的存储错误。
	SaveGoal(context.Context, GoalEdit) error
}

// GoalEdit 的操作号在首次确认时生成，网络重试沿用相同标识，不重复创建目标。
type GoalEdit struct {
	// 撤销只能指向当前目标的原始批次，客户端不能指定待移除的关联或改写回执。
	UndoBatch bool `json:"undo_batch,omitempty"`
	// 只在从资料草案首次确认时使用，后续由资料目录独立管理解绑和重连。
	Materials []domain.MaterialAttachment `json:"materials,omitempty"`
	Resolves  string                      `json:"resolves,omitempty"`
	ID        string                      `json:"id"`
	Operation string                      `json:"operation"`
	Version   string                      `json:"version"`
	Goal      domain.Goal                 `json:"goal"`
}

// GoalConflict 表示当前操作无法按原样提交。区别于存储、网络等暂时故障，需用户核对后才能继续。
type GoalConflict string

// Error 无参数，返回用户能核对的原因，不产生新错误。
func (reason GoalConflict) Error() string { return string(reason) }

// ConfirmGoal 接收请求上下文、目标仓储及已预览的编辑，返回校验、并发冲突或持久化错误。
func ConfirmGoal(ctx context.Context, repo GoalRepository, edit GoalEdit) error {
	if edit.ID == "" || edit.Operation == "" {
		return GoalConflict("缺少目标或操作标识")
	}
	if err := edit.Goal.Validate(); err != nil {
		return GoalConflict(err.Error())
	}
	return repo.SaveGoal(ctx, edit)
}
