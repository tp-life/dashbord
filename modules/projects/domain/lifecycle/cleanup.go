// 清理预检只判定当前证据是否完整。确认、实际删除与墓碑登记由提交入口单独编排。
package lifecycle

import "time"

// Peers 描述当前同步集合已知设备的回执。缺少设备声明、无法访问或内容不同均不能推断为已收敛。
type Peers struct {
	Verified     bool `json:"verified"`
	Known        int  `json:"known"`
	Missing      int  `json:"missing"`
	Behind       int  `json:"behind"`
	Incompatible int  `json:"incompatible"`
	Different    int  `json:"different"`
	Unsafe       int  `json:"unsafe"`
}

// CleanupFacts 是同一项目下两种清理入口共用的证据。单项清理只解除本项目的引用，不处置部署或其他项目。
type CleanupFacts struct {
	Kind                                                          string
	State                                                         *State
	Batch                                                         string
	Recovering, InvalidLink, SyncPaused                           bool
	Changed, Independent, Active, Pending, Conflicts, Unconfirmed int
	DeploymentKnown                                               bool
	Instances, Jobs                                               int
	Peers                                                         Peers
}

// Assessment 描述手动清理的阻塞原因及到期状态。到期不会跳过任何手动清理检查。
type Assessment struct {
	Expired  bool     `json:"expired"`
	Blockers []string `json:"blockers"`
}

// Assess 接收 now（当前时间）及已读取的事实，返回清理检查结果或目标变更、未知版本错误。
// 同时列出所有独立阻塞原因。到期只决定是否进入到期队列，不能授权删除，也不影响恢复权利。
func (f CleanupFacts) Assess(now time.Time) (Assessment, error) {
	var out Assessment
	if err := f.State.Validate(); err != nil {
		return out, err
	}
	if f.State == nil || f.State.RecycledAt == nil || f.State.Batch != f.Batch {
		return out, ErrChanged
	}
	if f.Kind != "group" && f.Kind != "project" && f.Kind != "task" && f.Kind != "iteration" && f.Kind != "requirement" && f.Kind != "milestone" {
		return out, ErrInvalid
	}
	p := f.Peers
	out.Expired = !now.Before(*f.State.ExpiresAt)
	out.Blockers = []string{}
	// 项目外的运行实例仍依赖原配置，即使已经停机也不能清除管理依据。独立批次不能借父项提前清理。
	checks := []struct {
		blocked bool
		code    string
	}{
		{f.Recovering, "restoring"},
		{f.InvalidLink, "invalid_link"},
		{f.Kind == "project" && f.Changed > 0, "members_changed"},
		{f.Kind == "project" && f.Independent > 0, "independent"},
		{f.Kind == "project" && !f.DeploymentKnown, "deployment_unknown"},
		{f.Kind == "project" && f.Instances > 0, "deployment_bound"},
		{f.Active > 0 || (f.Kind == "project" && f.Jobs > 0), "busy"},
		{f.SyncPaused, "sync_paused"},
		{f.Pending > 0, "pending"},
		{f.Conflicts > 0, "conflicts"},
		{f.Unconfirmed > 0, "baseline"},
		{!p.Verified || p.Known <= 0, "unknown_devices"},
		{p.Missing > 0 || p.Incompatible > 0, "upgrade"},
		{p.Behind > 0, "lag"},
		{p.Different > 0, "diverged"},
		{f.Kind == "project" && p.Unsafe > 0, "peer_deployment"},
	}
	for _, c := range checks {
		if c.blocked {
			out.Blockers = append(out.Blockers, c.code)
		}
	}
	return out, nil
}
