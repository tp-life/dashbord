// Package application 编排目标创建与修订。仓储承担版本比较和提交，领域对象负责学习规则。
package application

import (
	"context"
	"dashbord/modules/practice/domain"
	"errors"
)

// GoalRepository 使用同一事务核对原版本并登记修订，所有者由当前宿主的库决定。
type GoalRepository interface {
	SaveGoal(context.Context, GoalEdit) error
}

// GoalEdit 的操作号在首次确认时生成，网络重试沿用相同标识，不重复创建目标。
type GoalEdit struct {
	ID        string      `json:"id"`
	Operation string      `json:"operation"`
	Version   string      `json:"version"`
	Goal      domain.Goal `json:"goal"`
}

// ConfirmGoal 接收请求上下文、目标仓储及已预览的编辑，返回校验、并发冲突或持久化错误。
func ConfirmGoal(ctx context.Context, repo GoalRepository, edit GoalEdit) error {
	if edit.ID == "" || edit.Operation == "" {
		return errors.New("缺少目标或操作标识")
	}
	if err := edit.Goal.Validate(); err != nil {
		return err
	}
	return repo.SaveGoal(ctx, edit)
}
