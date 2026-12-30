// 学习节奏以本地自然日为单位，休息只保护连续性。所有年度汇总均可从可见时间线重建，无需独立同步。
package domain

import (
	"cmp"
	"slices"
	"time"
)

// Rhythm 保存截至今天的真实连续活动日、个人最佳和本周进度。休息与休假都不产生虚拟活动。
type Rhythm struct {
	Current int  `json:"current"`
	Best    int  `json:"best"`
	Week    int  `json:"week"`
	Target  int  `json:"target"`
	Resting bool `json:"resting"`
}

// GrowthRhythm 接收每日活动数、统计时刻、休假修订、周目标和周日为最低位的休息掩码，返回可重算的个人纪录。
// 按历史时刻逐日推进，不将今日已经销假的状态套到整个历史。缺失依赖不虚构休假，合并前沿沿用复习模块的并发规则。
func GrowthRhythm(days map[string]int, now time.Time, history []BreakRevision, target, rest int) Rhythm {
	if target < 1 || target > 7 {
		target = 3
	}
	r := Rhythm{Target: target}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start := today
	for key, count := range days {
		if count <= 0 || key < "1970-01-01" {
			continue
		}
		if d, err := time.ParseInLocation(time.DateOnly, key, now.Location()); err == nil && d.Before(start) {
			start = d
		}
	}
	week := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	changes := slices.Clone(history)
	// 相同秒的父子修订仍按逻辑序号排列，避免设备收到顺序影响请假生效时间。
	slices.SortFunc(changes, func(a, b BreakRevision) int {
		return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.ID, b.ID))
	})
	var w ReviewWindow
	next := 0
	for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
		end := d.AddDate(0, 0, 1).Add(-time.Second)
		if end.After(now) {
			end = now
		}
		old := next
		for next < len(changes) && changes[next].At <= end.Unix() {
			next++
		}
		// 只在发生请假修订或到达自动回归时重放。即使全周休息也只走到今天。
		if old != next || w.Paused && !w.start.IsZero() && !end.Before(w.start) {
			w = ReplayBreaks(changes[:next], end, now.Location().String())
		}
		r.Resting = rest&(1<<d.Weekday()) != 0 || w.Paused && !w.Incomplete
		if days[d.Format(time.DateOnly)] > 0 {
			r.Current++
			if !d.Before(week) {
				r.Week++
			}
			r.Best = max(r.Best, r.Current)
		} else if !r.Resting && d.Before(today) {
			r.Current = 0
		}
	}
	return r
}

// GrowthTotals 对时间段汇总。活动按原记录计数，专注时长扣除休息及多端重叠，个人纪录只用于激励区域。
type GrowthTotals struct {
	Count    int            `json:"count"`
	Days     int            `json:"days"`
	Seconds  int64          `json:"seconds"`
	Verified int            `json:"verified"`
	Resolved int            `json:"resolved"`
	Projects int            `json:"projects"`
	Months   map[string]int `json:"months"`
	Kind     map[string]int `json:"kind"`
}

// GrowthStats 接收已筛选的活动和当前时间，返回统计和按日计数。会话按开始日归档，未发生的时间不能增加专注时长。
func GrowthStats(rows []GrowthRow, now time.Time) (GrowthTotals, map[string]int) {
	t := GrowthTotals{Count: len(rows), Months: map[string]int{}, Kind: map[string]int{}}
	days := map[string]int{}
	projects := map[string]bool{}
	var spans []Span
	for _, r := range rows {
		days[r.Date]++
		t.Kind[r.Kind]++
		t.Months[r.Date[:7]]++
		if r.Verified {
			t.Verified++
		}
		if r.Resolved {
			t.Resolved++
		}
		if r.Kind == "lab" {
			projects[r.Group] = true
		}
		spans = append(spans, r.spans...)
	}
	t.Days = len(days)
	t.Projects = len(projects)
	t.Seconds, _ = measure(spans, 0, now.Unix())
	return t, days
}
