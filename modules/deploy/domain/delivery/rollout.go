// 渐进交付只对明确选择的实例分批。没有流量控制凭据时不能把实例数量解释为用户流量百分比。
package delivery

import "errors"

// Rollout 限制单批可能同时切换的实例数。观察窗按秒计，金丝雀必须显式选择单个首发实例。
type Rollout struct {
	MaxUnavailable int    `json:"max_unavailable"`
	ObserveSeconds int    `json:"observe_seconds"`
	CanaryID       string `json:"canary_id,omitempty"`
}

// WavePlan 由后端生成，预览与执行使用相同的批次顺序。异常阈值固定为首个失败或待核实结果。
type WavePlan struct {
	Batches          [][]string `json:"batches"`
	Limit            int        `json:"limit"`
	ObserveSeconds   int        `json:"observe_seconds"`
	FailureThreshold int        `json:"failure_threshold"`
}

// PlanWaves 接收 ids（有序实例键）、strategy（策略）与 policy（分批参数），返回有序批次或不合法的目标与限制错误。
// 旧串行和并行请求分别使用一台和最多四台。每批独立复制，调用方后续修改请求不会扩大发布范围。
func PlanWaves(ids []string, strategy string, policy Rollout) (WavePlan, error) {
	var plan WavePlan
	if err := TargetVersions(nil).Validate(ids); err != nil {
		return plan, err
	}
	limit := policy.MaxUnavailable
	if limit == 0 {
		limit = 1
		if strategy == "parallel" {
			limit = 4
		}
	}
	if limit < 1 || limit > 4 {
		return plan, errors.New("每批最多同时切换 1 至 4 个实例")
	}
	if policy.ObserveSeconds < 0 || policy.ObserveSeconds > 600 {
		return plan, errors.New("观察时长须在 0 至 600 秒之间")
	}
	if strategy != "canary" && policy.CanaryID != "" {
		return plan, errors.New("当前策略不接受金丝雀目标")
	}
	remaining := ids
	switch strategy {
	case "serial":
		if limit != 1 {
			return plan, errors.New("串行发布一次只允许一个实例")
		}
	case "", "rolling", "parallel":
	case "canary":
		if len(ids) < 2 || policy.CanaryID == "" || policy.ObserveSeconds < 5 {
			return plan, errors.New("金丝雀需要至少两台实例、明确的首发实例和至少五秒观察")
		}
		// 单独移出首发目标，其余实例保持用户确认的顺序，禁止选中集合之外的标识混入首批。
		remaining = make([]string, 0, len(ids)-1)
		for _, id := range ids {
			if id != policy.CanaryID {
				remaining = append(remaining, id)
			}
		}
		if len(remaining) != len(ids)-1 {
			return plan, ErrTargetChanged
		}
		plan.Batches = append(plan.Batches, []string{policy.CanaryID})
	default:
		return plan, errors.New("不支持的批量发布策略")
	}
	plan.Limit = min(limit, len(ids))
	plan.ObserveSeconds = policy.ObserveSeconds
	plan.FailureThreshold = 1
	for len(remaining) > 0 {
		n := min(limit, len(remaining))
		plan.Batches = append(plan.Batches, append([]string(nil), remaining[:n]...))
		remaining = remaining[n:]
	}
	return plan, nil
}
