// 交付回执属于执行设备。只保存请求身份、批次位置与状态，不保存命令、日志、凭据或可重新执行的请求正文。
package delivery

import (
	"errors"
	"time"
)

// ErrRequestConflict 表示同一确认标识已被其他输入使用，不能复用旧的发布授权。
var ErrRequestConflict = errors.New("这次发布确认对应的目标或参数已变化，请先核对原任务")

// Receipt 是一次单项或批量交付的本机回执。未记录终态时可能仍在执行，也可能已经中断。
type Receipt struct {
	ID         string
	Digest     string
	Kind       string
	Action     string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	Slots      []ReceiptSlot
}

// Match 接收 digest（string，本次规范请求摘要），返回输入冲突错误。
// 只有同一确认和相同参数才能查看原结果，时间流逝或进程退出不会产生重新执行的授权。
func (r Receipt) Match(digest string) error {
	if digest == "" || r.Digest != digest {
		return ErrRequestConflict
	}
	return nil
}

// Outcome 无参数，返回安全展示状态和固定提示，无错误。找不到运行现场时不推断已成功或已失败。
func (r Receipt) Outcome() (string, string) {
	switch r.Status {
	case "success":
		return "success", "本次交付已完成，未重复执行"
	case "error":
		return "error", "本次交付记录为失败，请核实各实例的实际状态"
	case "unverified":
		return "unverified", "本机任务已结束，目标结果待核实。请核对发布历史和目标机回执，切勿重复执行"
	case "cancelled":
		return "cancelled", "本次交付已中止，请核实已执行的步骤"
	default:
		return "unverified", "本机已受理这次交付，尚无可确认的终态。请核对任务和发布历史，切勿重复执行"
	}
}

// ValidateIntent 接收 kind、mode、action、strategy（string，范围、模式、动作和批量策略）和 batch（bool，是否包含批量选择）。
// 返回不支持的交付组合错误。缺省参数兼容旧端，禁止把未知动作按普通部署执行，也避免向本机回执写入任意外部文本。
func ValidateIntent(kind, mode, action, strategy string, batch bool) error {
	if (kind != "" && kind != "single" && kind != "batch") || (kind == "single" && batch) {
		return errors.New("发布范围与所选目标不一致")
	}
	if action != "" && action != "deploy" && action != "config_sync" {
		return errors.New("不支持的发布动作")
	}
	if mode == "rollback" {
		if batch || action == "config_sync" {
			return errors.New("回滚只能单独选择一个实例")
		}
	} else if mode != "" && mode != "deploy" {
		return errors.New("不支持的发布模式")
	}
	if strategy != "" && (!batch || strategy != "rolling" && strategy != "parallel" && strategy != "serial" && strategy != "canary") {
		return errors.New("不支持的发布策略")
	}
	return nil
}
