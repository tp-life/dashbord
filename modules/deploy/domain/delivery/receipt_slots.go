// 批量交付按用户确认时的批次与批内位置核对。目标身份只留在执行现场，不能借回执枚举机器或重建计划。
package delivery

// ReceiptSlot 使用从一开始的批次和位置，顺序与预览完全相同。状态只表示本次动作，不代表当前健康状态。
type ReceiptSlot struct {
	Wave     int
	Position int
	State    string
}

// ReceiptSlots 无额外参数，返回初始记录和仅供本次调度的实例索引。缺少目标、位置重复或越界时拒绝受理。
// 金丝雀首发会改变顺序，因此必须使用已经分组的执行计划，不能按原始选择列表或完成时间重新排序。
func (p WavePlan) ReceiptSlots() ([]ReceiptSlot, map[string]ReceiptSlot, error) {
	if len(p.Batches) == 0 {
		return nil, nil, ErrTargetChanged
	}
	byID := make(map[string]ReceiptSlot)
	var slots []ReceiptSlot
	for wave, batch := range p.Batches {
		if len(batch) == 0 || len(batch) > 4 || len(batch) > p.Limit {
			return nil, nil, ErrTargetChanged
		}
		for pos, id := range batch {
			if _, exists := byID[id]; exists || id == "" {
				return nil, nil, ErrTargetChanged
			}
			slot := ReceiptSlot{Wave: wave + 1, Position: pos + 1, State: "queued"}
			slots = append(slots, slot)
			byID[id] = slot
		}
	}
	return slots, byID, nil
}

// PreviousState 无参数，返回这次写入唯一允许的前态。拒绝跳过启动登记、回退或任意文本进入本机记录。
func (s ReceiptSlot) PreviousState() (string, error) {
	switch s.State {
	case "started":
		return "queued", nil
	case "success", "failed", "unverified":
		return "started", nil
	default:
		return "", ErrRequestConflict
	}
}

// BatchProgress 无参数，返回与原预览同序的固定状态矩阵。旧回执没有分批证据时返回空，缺项、逆序和矛盾时返回错误。
// 只有真正提交整批终态后，尚无启动登记的位置才能确定未开始。进程丢失时不能断言另一进程已经停止。
func (r Receipt) BatchProgress() ([][]string, error) {
	if len(r.Slots) == 0 {
		return nil, nil
	}
	if r.Kind != "batch" {
		return nil, ErrRequestConflict
	}
	var waves [][]string
	previousPassed := true
	for _, slot := range r.Slots {
		if slot.Wave == len(waves)+1 {
			if len(waves) > 0 {
				for _, state := range waves[len(waves)-1] {
					if state != "success" {
						previousPassed = false
					}
				}
			}
			waves = append(waves, nil)
		}
		if slot.Wave < 1 || slot.Wave != len(waves) || slot.Position != len(waves[slot.Wave-1])+1 || slot.Position > 4 {
			return nil, ErrRequestConflict
		}
		if (!previousPassed && slot.State != "queued") || (r.Status == "success" && slot.State != "success") {
			return nil, ErrRequestConflict
		}
		state := slot.State
		switch state {
		case "queued":
			if r.Status == "error" || r.Status == "cancelled" {
				state = "skipped"
			}
		case "started":
			// 占位和实际远端修改之间可能中断。无完成记录不能认作失败，更不能自动重试。
			state = "unverified"
		case "success", "failed", "unverified":
		default:
			return nil, ErrRequestConflict
		}
		waves[slot.Wave-1] = append(waves[slot.Wave-1], state)
	}
	return waves, nil
}
