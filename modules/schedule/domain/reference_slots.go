// 外部任务的可选时间由日程领域计算。只输出满足持续时间的完整区间，外部调用者不会收到其他日程的名称和正文。
package domain

import "time"

// ReferenceSlots 接收当日忙闲投影、来源允许的绝对时间范围、时长和步长（分钟），返回不跨日的候选区间。
// 用户逐次确认的手动安排不受自动排程使用率限制，但必须完整落入有效空档。无效输入返回空列表。
func ReferenceSlots(availability AvailabilitySummary, from, to time.Time, minutes, step int) []Interval {
	result := []Interval{}
	if minutes < 1 || minutes > 1440 || !to.After(from) {
		return result
	}
	duration := time.Duration(minutes) * time.Minute
	stride := max(5, step)
	for _, free := range ClipIntervals(availability.FreeSlots, from, to) {
		for t := roundUpTime(free.Start, stride); !t.Add(duration).After(free.End); t = t.Add(time.Duration(stride) * time.Minute) {
			// 既有对齐函数先截到整分钟。窗口含秒时向后跳过未满的首格，不能占用忙碌区间的最后几秒。
			if t.Before(free.Start) {
				continue
			}
			result = append(result, Interval{Start: t, End: t.Add(duration)})
		}
	}
	return result
}
