// 任务结束原因与里程碑权重是计划领域的值。取消使任务退出进度分母，但不改变列语义或里程碑验收。
package board

import "errors"

// Cancelled 表示主动终止。旧任务没有结束原因，仍按所属列判定是否完成。
const Cancelled = "cancelled"

// ValidateOutcome 接收 status、reason（字符串，兼容状态及独立结束原因），返回非法组合错误。
// 同步、恢复和本地编辑共用这条约束，不能让工作中的任务因残留原因被排除。
func ValidateOutcome(status, reason string) error {
	if reason != "" && (status != "done" || reason != Cancelled) {
		return errors.New("取消原因只能用于已结束的任务")
	}
	return nil
}

// EditOutcome 接收 previous、prior（原状态和原因）、status、reason（新状态和请求原因），均为字符串。
// 返回保存的原因或非法转换错误。旧表单只改标题时保留取消，重开清除原因，再次结束需明确选择。
func EditOutcome(previous, prior, status, reason string) (string, error) {
	if status != "done" && previous == "done" && reason == prior {
		reason = ""
	}
	if err := ValidateOutcome(status, reason); err != nil {
		return "", err
	}
	if previous == "done" && status == "done" {
		if reason != "" && reason != prior {
			return "", errors.New("请先重开任务，再选择新的结束方式")
		}
		return prior, nil
	}
	return reason, nil
}

// ValidateWeight 接收 weight（可选整数指针），返回超范围错误。缺省等权，显式零表示只展示不加权。
// 限制单项目标的取值，防止极大的整数在浏览器与服务端之间丢失精度。
func ValidateWeight(weight *int) error {
	if weight != nil && (*weight < 0 || *weight > 1000000) {
		return errors.New("里程碑权重须为 0 至 1000000 的整数")
	}
	return nil
}
