// 平台检查与保护信息作为当前提交的审核依据。权限有限时保留未知状态，不得把请求失败解释为检查通过。
package projects

import (
	"context"
	"net/url"
	"sort"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// reviewPolicy 只保留与当前评审相关的字段。指针区分平台明确返回零、关闭和没有读取权限。
type reviewPolicy struct {
	Head       string        `json:"head"`
	Base       string        `json:"base"`
	Target     string        `json:"target"`
	MergeState string        `json:"merge_state"`
	Protected  *bool         `json:"protected,omitempty"`
	Approvals  *int          `json:"approvals,omitempty"`
	Remaining  *int          `json:"remaining,omitempty"`
	Required   []string      `json:"required,omitempty"`
	Checks     []reviewCheck `json:"checks"`
	Partial    bool          `json:"partial"`
}

// reviewCheck 只显示名称与结论，禁止转发日志、运行参数或平台响应中的外部请求地址。
type reviewCheck struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// reviewRules 接收 ctx（请求时限）、plan（评审来源）与 d（平台详情），返回当前版本的可见检查和保护规则。
// 附加读取共用短时限，不因单项权限不足丢弃其他结果。对批准、合并将可见结果一并计入确认摘要。
func (m *Module) reviewRules(ctx context.Context, plan reviewPlan, d reviewDetail) *reviewPolicy {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	rr, v := plan.remote, plan.preview
	policy := &reviewPolicy{Head: v.Head, Base: v.Base, Target: v.To, MergeState: d.MergeState, Checks: []reviewCheck{}}
	if !repository.ReviewBranch(v.To) {
		policy.Partial = true
		return policy
	}
	branch := plan.branchesURL() + "/" + url.PathEscape(v.To)
	var b struct {
		reviewBranchInfo
		Protected *bool
		Approvals *int     `json:"required_approvals"`
		Enabled   bool     `json:"enable_status_check"`
		Required  []string `json:"status_check_contexts"`
	}
	if err := m.reviewRead(ctx, rr, branch, &b); err == nil && b.Name == v.To &&
		(rr.Provider == GitProviderGitHub && b.Commit.SHA == v.Base || rr.Provider != GitProviderGitHub && b.Commit.ID == v.Base) {
		policy.Protected = b.Protected
	}
	if policy.Protected == nil {
		policy.Partial = true
	}
	switch rr.Provider {
	case GitProviderGitLab:
		policy.MergeState = d.Status
		if d.Pipeline != nil && d.Pipeline.SHA == v.Head && d.Pipeline.Status != "" {
			policy.Checks = append(policy.Checks, reviewCheck{"GitLab Pipeline", d.Pipeline.Status})
		} else {
			policy.Partial = true
		}
		var approvals struct {
			Required *int `json:"approvals_required"`
			Left     *int `json:"approvals_left"`
		}
		if m.reviewRead(ctx, rr, plan.detailURL+"/approvals", &approvals) == nil {
			policy.Approvals, policy.Remaining = approvals.Required, approvals.Left
		}
		if policy.Remaining == nil {
			policy.Partial = true
		}
	case GitProviderGitHub:
		if policy.Protected != nil && *policy.Protected {
			var protection struct {
				Reviews *struct {
					Count *int `json:"required_approving_review_count"`
				} `json:"required_pull_request_reviews"`
				Checks *struct{ Contexts []string } `json:"required_status_checks"`
			}
			if m.reviewRead(ctx, rr, branch+"/protection", &protection) != nil {
				policy.Partial = true
			} else {
				if protection.Reviews != nil {
					policy.Approvals = protection.Reviews.Count
				}
				if protection.Checks != nil {
					policy.Required = protection.Checks.Contexts
				}
			}
		}
		var runs struct {
			Count int `json:"total_count"`
			Items []struct {
				Head                     string `json:"head_sha"`
				Name, Status, Conclusion string
			} `json:"check_runs"`
		}
		if m.reviewRead(ctx, rr, plan.repoURL+"/commits/"+v.Head+"/check-runs?per_page=100", &runs) != nil || runs.Count > len(runs.Items) {
			policy.Partial = true
		}
		for _, run := range runs.Items {
			if run.Head != v.Head || run.Name == "" {
				policy.Partial = true
				continue
			}
			state := run.Conclusion
			if state == "" {
				state = run.Status
			}
			policy.Checks = append(policy.Checks, reviewCheck{run.Name, state})
		}
	case GitProviderGitea:
		if policy.Protected != nil && *policy.Protected {
			policy.Approvals = b.Approvals
			if b.Enabled {
				policy.Required = b.Required
			}
		}
	}
	// GitHub 的传统提交状态与检查运行是两个独立来源，Gitea 也提供相同结构的组合状态。
	if rr.Provider != GitProviderGitLab {
		var statuses struct {
			SHA      string
			Total    int `json:"total_count"`
			Statuses []struct{ Context, State string }
		}
		if m.reviewRead(ctx, rr, plan.repoURL+"/commits/"+v.Head+"/status", &statuses) != nil || statuses.SHA != v.Head {
			policy.Partial = true
		} else {
			if statuses.Total > len(statuses.Statuses) {
				policy.Partial = true
			}
			for _, item := range statuses.Statuses {
				if item.Context != "" && item.State != "" {
					policy.Checks = append(policy.Checks, reviewCheck{item.Context, item.State})
				}
			}
		}
	}
	// 平台可能改变同一批检查的返回顺序。按名称与状态稳定排序，避免无实际变化也让批准失效。
	sort.Strings(policy.Required)
	// 比较索引 i、j 对应的检查，返回是否应前置，无额外错误。
	sort.Slice(policy.Checks, func(i, j int) bool {
		a, b := policy.Checks[i], policy.Checks[j]
		if a.Name == b.Name {
			return a.State < b.State
		}
		return a.Name < b.Name
	})
	return policy
}
