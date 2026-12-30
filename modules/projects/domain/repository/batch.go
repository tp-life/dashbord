// 多仓库操作逐项决策。仓库状态由本机适配器提供，领域层只决定某个操作是否适用于当前工作树。
package repository

import "errors"

// BatchAction 表示多仓库操作。快进继续使用独立的上游提交批准流程。
type BatchAction string

const (
	BatchFetch  BatchAction = "fetch"
	BatchPush   BatchAction = "push"
	BatchSwitch BatchAction = "switch"
	BatchTest   BatchAction = "test"
	BatchBuild  BatchAction = "build"
	BatchOpen   BatchAction = "open"
)

// Script 无参数，返回该动作是否必须经项目命令入口确认，无异常。
func (a BatchAction) Script() bool { return a == BatchTest || a == BatchBuild }

// BatchState 是本机工作树和跟踪分支的事实，目标已签出与本机进程占用由适配器另行核实。
type BatchState struct {
	Branch, Upstream            string
	Ahead, Behind               int
	Dirty, InProgress, Conflict bool
}

// Check 接收 state（实际分支及修改情况），返回不可执行的原因。批量不自动暂存、改写历史、创建远端分支或替用户解决冲突。
func (a BatchAction) Check(state BatchState) error {
	switch a {
	case BatchOpen:
		return nil
	case BatchFetch, BatchPush, BatchSwitch, BatchTest, BatchBuild:
	default:
		return errors.New("未知的批量仓库操作")
	}
	if state.InProgress || state.Conflict {
		return errors.New("请先完成当前 Git 操作并解决冲突")
	}
	if a == BatchSwitch && state.Dirty {
		return errors.New("工作树有本机变更，批量切换不会自动储藏")
	}
	if a == BatchPush {
		if state.Branch == "" || state.Upstream == "" {
			return errors.New("需要已跟踪远端的本地分支")
		}
		if state.Behind != 0 {
			return errors.New("上游领先或历史已分叉，请先核对并更新")
		}
		if state.Ahead <= 0 {
			return errors.New("没有待推送的提交")
		}
	}
	return nil
}
