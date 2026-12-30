// 发布调度以批次为边界。仅当前批次占用执行协程，上一批完全结束且核实成功后才会创建下一批。
package tasks

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"dashbord/modules/deploy/domain/delivery"
)

// errWavePackages 只向用户说明本批归档准备失败，不将底层文件路径或数据库内容带入摘要。
var errWavePackages = errors.New("本批归档已变化或无法暂存")

// waveResult 是单目标在本次交付中的结论。执行完但无法核实的实例单列，不当作未开始或成功。
type waveResult struct{ status, message string }

// runWaves 接收 ctx（任务生命周期）、plan（已确认批次）、run（单项发布与观察）、report（状态回调）与 recheck（可选的整批启动前核对），返回汇总状态和说明。
// 每个协程仅写自己的结果槽。等待整批完成后统一计算失败阈值，不在失败时中断同批正在切换的其他主机。
func runWaves(ctx context.Context, plan delivery.WavePlan, run func(string) waveResult, report func(string, string, string), recheck func(int, []string) error) (string, string) {
	var succeeded, failed, unknown, skipped int
	stopReason := ""
	for index, ids := range plan.Batches {
		// 第一批可能已经等待构建数分钟。先检查该批全部成员，再登记任一成员启动，避免同批部分执行。
		// 只输出固定的失败类别。上游错误可能包含主机或平台详情，不得流入任务摘要。
		if stopReason == "" && recheck != nil && ctx.Err() == nil && failed+unknown+skipped < plan.FailureThreshold {
			if err := recheck(index, ids); err != nil {
				stopReason = "发布目标、授权或预检结论已变化或无法核实"
				switch {
				case errors.Is(err, delivery.ErrRunEvidence):
					stopReason = "指定 CI 运行已变化或无法核实"
				case errors.Is(err, errWavePackages):
					stopReason = errWavePackages.Error()
				}
			}
		}
		if stopReason != "" || ctx.Err() != nil || failed+unknown+skipped >= plan.FailureThreshold {
			reason := "前一批未全部通过，未开始"
			if stopReason != "" {
				reason = stopReason + "，未开始"
			}
			if ctx.Err() != nil {
				reason = "用户已中止，未开始"
			}
			for _, id := range ids {
				report(id, "skipped", reason)
				skipped++
			}
			continue
		}
		results := make([]waveResult, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			if ctx.Err() != nil {
				results[i] = waveResult{"skipped", "用户已中止，未开始"}
				continue
			}
			report(id, "running", fmt.Sprintf("第 %d/%d 批发布中", index+1, len(plan.Batches)))
			wg.Add(1)
			// 接收 slot（结果位置）和 target（实例键），无返回值。取消后禁止启动新的远程操作。
			go func(slot int, target string) {
				defer wg.Done()
				if ctx.Err() != nil {
					results[slot] = waveResult{"skipped", "用户已中止，未开始"}
					return
				}
				result := run(target)
				results[slot] = result
				// 正常终态立即通知。未开始的成员也可能在创建协程前被取消，统一在整批汇总时通知一次。
				// 无法识别的状态只允许对外显示待核实，不能先把执行器的原始值或消息发给订阅者。
				switch result.status {
				case "success", "failed", "unverified":
					report(target, result.status, result.message)
				}
			}(i, id)
		}
		wg.Wait()
		for i, result := range results {
			switch result.status {
			case "success":
				succeeded++
			case "failed":
				failed++
			case "skipped":
				skipped++
				report(ids[i], "skipped", result.message)
			case "unverified":
				unknown++
			default:
				unknown++
				report(ids[i], "unverified", "执行结果无法辨认")
			}
		}
	}
	summary := fmt.Sprintf("成功 %d 台，失败 %d 台，待核实 %d 台，未开始 %d 台", succeeded, failed, unknown, skipped)
	if ctx.Err() != nil {
		return "cancelled", "批量发布已中止，" + summary
	}
	if stopReason != "" {
		return "error", stopReason + "，" + summary
	}
	if failed+unknown+skipped > 0 {
		return "error", "批量发布已停止，" + summary
	}
	return "success", "批量发布完成，" + summary
}

// runRecorded 接收 ctx（任务上下文）、slot（确认位置）、id（实例标识）和 run（含观察窗的单实例执行函数）。
// 返回可用于批次决策的结果。受理后先登记启动，再调用执行器；回执异常不重试，禁止下一批借用内存成功结论。
func (t *deployTask) runRecorded(ctx context.Context, slot delivery.ReceiptSlot, id string, run func(string) waveResult) waveResult {
	if ctx.Err() != nil {
		return waveResult{"skipped", "用户已中止，未开始"}
	}
	slot.State = "started"
	if err := t.receipts.AdvanceDeliverySlot(t.id, t.digest, slot); err != nil {
		// 写入报错不证明未提交。本次不再调用执行器，保留原号并提示核对。
		return waveResult{"unverified", "无法登记启动回执，未调用执行器，请核对原任务"}
	}
	result := waveResult{"unverified", "登记后任务已中止，请核对原任务"}
	if ctx.Err() == nil {
		result = run(id)
	}
	slot.State = result.status
	if err := t.receipts.AdvanceDeliverySlot(t.id, t.digest, slot); err != nil {
		return waveResult{"unverified", "无法保存实例结果，请核对目标机回执和发布历史"}
	}
	return result
}
