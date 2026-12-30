// 归档核对只对当前设备上的可见运行分类。按项目角色分别列出工作流和代为执行的步骤，避免重复累计。
package report

import "errors"

// CommandFact 保留一次本机运行参与分类所需的事实。工作流归属由投影端转换成布尔值，不向报告传递其他项目身份。
type CommandFact struct {
	Status                      string
	Started, Finished, TimedOut bool
	Check, Step, OwnWorkflow    bool
}

// ActiveCommands 是当前项目的运行分布。每个自有工作流只统计一次，其他项目委托给本项目的执行步骤单独提示。
type ActiveCommands struct {
	Scripts   int `json:"scripts"`
	LocalCI   int `json:"local_ci"`
	Workflows int `json:"workflows"`
	Delegated int `json:"delegated"`
}

// CountActive 接收 facts（按当前项目、目录与运行标识去重的样本）和 workflows（本项目在调度器中的作业数）。
// 返回各类运行计数。运行中却缺少开始记录或已经结束时拒绝整组样本，不能因为状态矛盾而断言没有运行资源。
func CountActive(facts []CommandFact, workflows int) (ActiveCommands, error) {
	out := ActiveCommands{Workflows: workflows}
	for _, fact := range facts {
		switch fact.Status {
		case "success", "cancelled", "error":
			continue
		case "running":
			if !fact.Started || fact.Finished || fact.TimedOut {
				return ActiveCommands{}, errors.New("运行状态不一致，请重新读取")
			}
		default:
			return ActiveCommands{}, errors.New("暂时无法核实运行状态")
		}
		// 单个工作流即使并发执行多个命令也只在发起项目记一次。其他项目的运行标识和来源均不参与展示。
		switch {
		case fact.Step:
			if !fact.OwnWorkflow {
				out.Delegated++
			}
		case fact.Check:
			out.LocalCI++
		default:
			out.Scripts++
		}
	}
	return out, nil
}
