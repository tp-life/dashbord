// 学习只通过本地端口请求可选空档及确认结果。时间块由日程所有者独立保存和同步，学习计划不复制日历内容。
package application

import (
	"context"
	"errors"
	"time"

	"dashbord/modules/practice/domain"
)

// CalendarPort 隔离日程公开协议，未安装、停用或拒绝授权时不影响原学习任务。
type CalendarPort interface {
	Slots(context.Context, SlotRequest) (SlotReply, error)
	Book(context.Context, SlotRequest) (SlotReply, error)
}

// SlotRequest 只传稳定引用与绝对日界，确认时附加用户明确选择的起始时间和显示标题。
type SlotRequest struct {
	Ref     string     `json:"ref"`
	From    time.Time  `json:"from"`
	To      time.Time  `json:"to"`
	Minutes int        `json:"minutes"`
	Start   *time.Time `json:"start,omitempty"`
	Title   string     `json:"title,omitempty"`
}

// Slot 表示可完整容纳学习任务的半开时间区间。
type Slot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// SlotReply 只接受与所请求任务一致的答复。日程标识用来展示确认结果，不由学习侧持久化。
type SlotReply struct {
	Ref     string `json:"ref"`
	State   string `json:"state"`
	Slots   []Slot `json:"slots"`
	BlockID string `json:"block_id,omitempty"`
}

// Booking 指向预览时的日计划版本。空开始时间表示查询，写入另需明确的确认标记。
type Booking struct {
	Day        domain.Day `json:"day"`
	Version    string     `json:"version"`
	Task       string     `json:"task"`
	Start      *time.Time `json:"start,omitempty"`
	Confirm    bool       `json:"confirm"`
	ShareTitle bool       `json:"share_title"`
}

// Arrange 接收上下文、学习仓储、日程端口、预约命令和当前时间，返回候选、确认或过期、能力错误。
// 写入前重新解析所选版本，拒绝过期和已完成项。调用外部能力期间不持有学习库事务或锁。
func Arrange(ctx context.Context, repo StudyRepository, calendar CalendarPort, in Booking, now time.Time) (SlotReply, error) {
	var zero SlotReply
	first, end, err := in.Day.Bounds()
	if err != nil {
		return zero, err
	}
	if now.Before(first) || !now.Before(end) || in.Confirm != (in.Start != nil) {
		return zero, errors.New("请在今日计划中选择并确认时间")
	}
	history, err := repo.StudyHistory()
	if err != nil {
		return zero, err
	}
	a, err := domain.ReplayStudy(in.Day, history)
	if err != nil {
		return zero, err
	}
	if a.Plan == nil || a.Version != in.Version || a.Done[in.Task] {
		return zero, errors.New("任务已完成或计划已变化，请刷新")
	}
	var task domain.Task
	for _, t := range a.Plan.Items {
		if t.ID == in.Task {
			task = t
			break
		}
	}
	if task.ID == "" {
		return zero, errors.New("找不到已采纳任务")
	}
	req := SlotRequest{Ref: task.ID, From: first, To: end, Minutes: task.Minutes, Start: in.Start}
	var result SlotReply
	if in.Confirm {
		if in.Start.Before(first) || in.Start.Add(time.Duration(task.Minutes)*time.Minute).After(end) {
			return zero, errors.New("所选时段超出今日范围")
		}
		req.Title = "学习专注"
		if in.ShareTitle {
			req.Title = task.Title
		}
		result, err = calendar.Book(ctx, req)
	} else {
		result, err = calendar.Slots(ctx, req)
	}
	if err != nil {
		return zero, err
	}
	if result.Ref != task.ID {
		return zero, errors.New("日程返回的任务引用不一致")
	}
	switch result.State {
	case "created", "existing":
		if result.BlockID == "" || len(result.Slots) != 1 {
			return zero, errors.New("日程未返回已安排的时间块")
		}
		if result.State == "created" && (!in.Confirm || !result.Slots[0].Start.Equal(*in.Start)) {
			return zero, errors.New("请核对日程中的实际安排")
		}
	case "available", "conflict", "released":
	default:
		return zero, errors.New("日程回复版本不兼容")
	}
	for _, slot := range result.Slots {
		if !slot.End.After(slot.Start) {
			return zero, errors.New("日程返回的时间区间无效")
		}
		// 已存在的时间块可由用户在日程中另行移动。只限制新建议，避免把移走的时间块误认作空闲。
		if result.State != "existing" && (slot.Start.Before(first) || slot.End.After(end) || slot.End.Sub(slot.Start) != time.Duration(req.Minutes)*time.Minute) {
			return zero, errors.New("日程返回的空档与本次请求不匹配")
		}
	}
	return result, nil
}
