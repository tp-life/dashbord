// 发布调度以批次为边界。仅当前批次占用执行协程，上一批完全结束且核实成功后才会创建下一批。
package tasks

import (
	"context"
	"fmt"
	"sync"

	"dashbord/modules/deploy/domain/delivery"
)

// waveResult 是单目标在本次交付中的结论。执行完但无法核实的实例单列，不当作未开始或成功。
type waveResult struct{ status, message string }

// runWaves 接收 ctx（任务生命周期）、plan（已确认批次）、run（单项发布与观察）、report（状态回调）与 recheck（可选的批次间核对），返回汇总状态和说明。
// 每个协程仅写自己的结果槽。等待整批完成后统一计算失败阈值，不在失败时中断同批正在切换的其他主机。
func runWaves(ctx context.Context, plan delivery.WavePlan, run func(string) waveResult, report func(string, string, string), recheck func() error) (string, string) {
	var succeeded, failed, unknown, skipped int
	checkFailed := false
	for index, ids := range plan.Batches {
		// 第一批使用受理时刚复核的运行；之后先等待上一批观察完毕，再串行复核。
		// 证据失效是全批停止条件，即使剩余失败额度足够也不得再次读取或放行。
		if index > 0 && !checkFailed && recheck != nil && ctx.Err() == nil && failed+unknown+skipped < plan.FailureThreshold {
			checkFailed = recheck() != nil
		}
		if checkFailed || ctx.Err() != nil || failed+unknown+skipped >= plan.FailureThreshold {
			reason := "前一批未全部通过，未开始"
			if checkFailed {
				reason = "指定 CI 运行已变化或无法核实，未开始"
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
				results[slot] = run(target)
				report(target, results[slot].status, results[slot].message)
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
	if checkFailed {
		return "error", "指定 CI 运行已变化或无法核实，" + summary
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
