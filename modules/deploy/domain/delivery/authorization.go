// 发布授权只解释本次交付的选择与受信执行证据。用户数据、恢复事件和 AI 授权都不能代替确认。
package delivery

import (
	"errors"
	"time"
)

// Level 是本次计划的授权范围。零值表示使用默认辅助模式，不是跨设备偏好。
type Level string

const (
	Manual      Level = "L1"
	Assisted    Level = "L2"
	Conditional Level = "L3"
)

var (
	ErrReviewRequired        = errors.New("发布确认缺失、已失效或计划已变化，请重新预览")
	ErrAutomationUnavailable = errors.New("缺少可信检查、设备授权或目标独占执行权，无法自动发布，请改用人工确认")
)

// Authorization 只描述可执行范围，凭据与任务命令留在部署执行器。手工模式不合并多个实例或构建步骤。
type Authorization struct {
	Level        Level
	Targets      int
	Batch, Build bool
	Action       string
}

// HumanReview 无参数，返回本次人工确认级别或限制原因。L3 必须经独立可信入口，不能凭请求字段升级。
func (a Authorization) HumanReview() (Level, error) {
	if a.Targets < 1 {
		return "", ErrTargetChanged
	}
	switch a.Level {
	case "", Assisted:
		return Assisted, nil
	case Manual:
		if a.Batch || a.Targets != 1 {
			return "", errors.New("L1 需逐个选择实例并确认动作")
		}
		if a.Build {
			return "", errors.New("L1 需先在本机产物库完成打包，再选择已有归档发布")
		}
		return Manual, nil
	case Conditional:
		return "", ErrAutomationUnavailable
	default:
		return "", errors.New("未知的发布授权级别")
	}
}

// AutomaticGrant 为用户在执行设备上对一个环境、目标、分支、时段和检查的限时许可。只在本机有效。
type AutomaticGrant struct {
	Plan                                                  ConditionalPlan
	Device, Project, Environment, Instance, Branch, Check string
	From, Until                                           time.Time
}

// AutomaticEvidence 必须来自目标所有者、执行设备及检查提供者的同一份计划，禁止从用户请求反序列化。
// ExecutionKey 关联目标独占占用与可查询的逐步回执，检查必须指向本次已核实的完整提交。
type AutomaticEvidence struct {
	Host, Artifact, Digest                                               string
	Run                                                                  CheckRun
	Device, Instance, Branch, Check, Commit, CheckedCommit, ExecutionKey string
	Environment                                                          Environment
	Passed, Exclusive, Recoverable                                       bool
	LeaseUntil                                                           time.Time
}

// AllowAutomatic 接收 g（本机许可）、e（可信证据）、now（当前时刻），返回是否允许本次自动交付的错误。
// 仅为单目标已有包发布保留条件入口。检查缺席、时段边界、预发生产或占用失效时必须停下，不自动降级为已确认。
func (a Authorization) AllowAutomatic(g AutomaticGrant, e AutomaticEvidence, now time.Time) error {
	if a.Level != Conditional || a.Action != "deploy" || a.Targets != 1 || a.Batch || a.Build || e.Environment.RequiresConfirmation() {
		return ErrAutomationUnavailable
	}
	// 同一项目下的另一工作流、同名分支、同提交的另一归档或借用的占用均不能复用此次批准。
	key, err := g.Plan.ExecutionKey()
	if err != nil || g != g.Plan.Grant() || e.ExecutionKey != key || e.Run != g.Plan.Run || e.Commit != e.Run.Commit ||
		e.Host != g.Plan.Host || e.Artifact != g.Plan.Artifact || e.Digest != g.Plan.Digest || e.Environment != g.Plan.Environment {
		return ErrAutomationUnavailable
	}
	if g.Device == "" || g.Device != e.Device || g.Project != e.Environment.ProjectID || g.Environment != e.Environment.ID ||
		g.Instance == "" || g.Instance != e.Instance || g.Branch == "" || g.Branch != e.Branch || g.Check == "" || g.Check != e.Check {
		return ErrAutomationUnavailable
	}
	if g.From.IsZero() || now.Before(g.From) || !now.Before(g.Until) || !now.Before(e.LeaseUntil) || !e.Exclusive || !e.Recoverable || e.ExecutionKey == "" ||
		!e.Passed || e.Commit == "" || e.Commit != e.CheckedCommit {
		return ErrAutomationUnavailable
	}
	return nil
}
