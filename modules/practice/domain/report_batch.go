// 批量报告按确认时的日历分段。运行进度只属于执行设备，已完成的统计报告仍由原报告聚合管理。
package domain

import (
	"errors"
	"time"
)

// ReportBatch 保存一次补齐任务的固定范围和首个未完成位置。Control 只随用户操作变化，避免每个后台检查点都使暂停按钮失效。
type ReportBatch struct {
	ID       string `json:"id"`
	Anchor   Day    `json:"anchor"`
	Kind     string `json:"kind"`
	Total    int    `json:"total"`
	Priority bool   `json:"priority"`
	Control  int    `json:"control"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	Done     int    `json:"done"`
	Saved    int    `json:"saved"`
	Existing int    `json:"existing"`
}

// NewReportBatch 接收操作号、确认日、周期和期数、优先标志及服务时间，返回排队任务。日期过期、任务过长或非日历周期时拒绝。
func NewReportBatch(id string, anchor Day, kind string, total int, priority bool, now time.Time) (ReportBatch, error) {
	start, end, err := anchor.Bounds()
	if err != nil || now.Before(start) || !now.Before(end) {
		return ReportBatch{}, errors.New("日期已变化，请刷新报告目录后重试")
	}
	if id == "" || total < 1 || total > 31 || kind != "daily" && kind != "weekly" && kind != "monthly" {
		return ReportBatch{}, errors.New("请选择日、周或月，补齐范围为最近 1 至 31 个已结束周期")
	}
	return ReportBatch{ID: id, Anchor: anchor, Kind: kind, Total: total, Priority: priority, State: "queued", Control: 1}, nil
}

// Next 无参数，返回待执行范围及其结束日期。按当地自然日从最近一期向前推，跨月从月初计算以免月末溢出。终态或损坏数据返回错误。
func (b ReportBatch) Next() (ReportScope, string, error) {
	anchor, _, err := b.Anchor.Bounds()
	if err != nil || b.Done < 0 || b.Done >= b.Total || b.State != "queued" && b.State != "running" {
		return ReportScope{}, "", errors.New("任务没有待执行的周期")
	}
	start, _, _ := ReportBounds(b.Kind, anchor)
	n := b.Done + 1
	switch b.Kind {
	case "daily":
		start = start.AddDate(0, 0, -n)
	case "weekly":
		start = start.AddDate(0, 0, -7*n)
	case "monthly":
		start = start.AddDate(0, -n, 0)
	default:
		return ReportScope{}, "", errors.New("任务周期无效")
	}
	_, end, _ := ReportBounds(b.Kind, start)
	return ReportScope{Kind: b.Kind, Day: Day{Zone: b.Anchor.Zone, Date: start.Format(time.DateOnly)}}, end.AddDate(0, 0, -1).Format(time.DateOnly), nil
}

// Change 接收页面动作、所见控制版本及优先级，返回过期或不合法的状态转换错误。暂停和取消不回滚已经提交的报告。
func (b *ReportBatch) Change(action string, control int, priority bool) error {
	if b.Control != control || b.State == "done" || b.State == "cancelled" {
		return errors.New("任务已经变化，请刷新后核对")
	}
	switch {
	case action == "pause" && (b.State == "running" || b.State == "queued"):
		b.State, b.Reason = "paused", "已手动暂停"
	case action == "resume" && (b.State == "paused" || b.State == "failed" || b.State == "waiting"):
		b.State, b.Reason = "queued", ""
	case action == "cancel":
		b.State, b.Reason = "cancelled", ""
	case action == "priority":
		b.Priority = priority
	default:
		return errors.New("当前状态不支持该操作")
	}
	b.Control++
	return nil
}

// Advance 接收本期是否新增报告或已存在，推进检查点，无返回值。调用者须已取得有效分段并与报告同事务保存，空周期只累计进度。
func (b *ReportBatch) Advance(saved, existing bool) {
	b.Done++
	if saved {
		b.Saved++
	} else if existing {
		b.Existing++
	}
	b.State, b.Reason = "running", ""
	if b.Done == b.Total {
		b.State = "done"
	}
}
