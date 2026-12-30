// 本地检查属于项目交付。运行结果只证明当时检查的工作树和命令，不能替代 Git 操作本身的确认。
package ci

import "errors"

// LocalCheck 只保存本机输入的摘要，提交与修改提交分别绑定各自的历史预览，推送绑定实际远端与目标提交。
type LocalCheck struct {
	Project, Purpose, Operation, Script, Command, Tree string
}

// Validate 无参数，返回缺失的检查输入或用途错误。手动检查没有后续动作，不能用作其他操作的放行依据。
func (c LocalCheck) Validate() error {
	if c.Project == "" || c.Script == "" || c.Command == "" || c.Tree == "" {
		return errors.New("缺少本地检查依据")
	}
	switch c.Purpose {
	case "manual":
		if c.Operation == "" {
			return nil
		}
	case "commit", "amend", "push":
		if c.Operation != "" {
			return nil
		}
	}
	return errors.New("检查用途与操作目标不匹配，请重新预览")
}

// Accept 接收 current（当前输入）、status（运行状态）、exit（退出码）、expired（已消费或超时），返回拒绝原因。
// 退出码为零仍可能是取消后的正常清理，必须同时有成功终态。工作树或脚本改变后重新运行，禁止凭旧记录确认。
func (c LocalCheck) Accept(current LocalCheck, status string, exit int, expired bool) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if status != "success" || exit != 0 || expired {
		return errors.New("检查尚未通过、已停止或回执已使用，请重新检查")
	}
	if current != c {
		return errors.New("工作树、命令或操作目标已变化，请重新预览并检查")
	}
	return nil
}
