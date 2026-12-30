// 专注续学只需要区间并集。按有效学习、含休息的计时和前台停留三类压缩，不携带提交顺序、设备或笔记。
package domain

import (
	"cmp"
	"slices"
)

// ResumeClock 是已确认会话的可重建投影。仅供当前工作区离线合并时使用，不能作为学习事件上传或直接计分。
type ResumeClock struct {
	Work    [][2]int64 `json:"work"`
	Counted [][2]int64 `json:"counted"`
	Visible [][2]int64 `json:"visible"`
}

// clockRanges 接收区间 spans、会话起点 start（秒）与是否排除休息 workOnly，返回不重叠且有序的区间，无外部错误。
// 先复制再排序，避免影响其他投影或按原顺序重放。同一秒相接的心跳合成一段，缩小离线副本。
func clockRanges(spans []Span, start int64, workOnly bool) [][2]int64 {
	ranges := make([][2]int64, 0, len(spans))
	for _, s := range spans {
		from := max(start, s.From)
		if s.To <= from || workOnly && s.Rest {
			continue
		}
		ranges = append(ranges, [2]int64{from, s.To})
	}
	slices.SortFunc(ranges, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	merged := ranges[:0]
	for _, r := range ranges {
		n := len(merged)
		if n > 0 && r[0] <= merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], r[1])
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}

// ResumeIntervals 无参数，返回当前会话可用于离线去重的计时区间，无错误。重放已按原限时截止点裁剪学习区间。
// 与正式统计相同，学习和休息重叠时优先学习。将计时并集扣除学习并集即为休息，前台停留独立统计。
func (s *Session) ResumeIntervals() *ResumeClock {
	return &ResumeClock{
		Work:    clockRanges(s.Spans, s.Started, true),
		Counted: clockRanges(s.Spans, s.Started, false),
		Visible: clockRanges(s.visible, s.Started, false),
	}
}
