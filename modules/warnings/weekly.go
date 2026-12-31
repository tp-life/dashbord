// 自我警示模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package warnings

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/period"
)

// WeeklyStats 接收 ctx（context.Context，取消信号）、from 和 to（time.Time，左闭右开区间）。
// 返回本模块的统计分区或区间、取消、读取错误。查询失败时不以零值代替真实结果。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: m.ID(), Title: "自我警示"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 复用同一日历边界；各来源的只读查询互不持锁，不跨外部调用开启事务。
	pFrom, pTo := period.Previous(from, to), from
	sec.Lists = map[string][]module.WeeklyListItem{}

	ws := m.st
	list, err := ws.ListWarnings("", "")
	if err != nil {
		return sec, err
	}
	curRelapse, prevRelapse, curResolved, prevResolved := 0, 0, 0, 0
	type streakRow struct {
		text string
		days int
	}
	var streaks []streakRow
	now := time.Now()
	// 回看历史月份时只重放截至期末的事件，不能把后来发生的解除或再犯算进当期坚持天数。
	if !now.Before(to) {
		now = to.Add(-time.Nanosecond)
	}
	evMap, err := ws.ListAllWarningEventsGrouped()
	if err != nil {
		return sec, err
	}
	for _, wn := range list {
		if err := ctx.Err(); err != nil {
			return sec, err
		}
		evs := evMap[wn.ID]
		history := make([]WarningEvent, 0, len(evs))
		for _, ev := range evs {
			if !ev.At.After(now) {
				history = append(history, ev)
			}
		}
		ReplayWarningState(&wn, history, now)
		if wn.Status == WarningStatusActive && wn.StreakDays > 0 {
			streaks = append(streaks, streakRow{text: wn.Text, days: wn.StreakDays})
		}
		for _, ev := range history {
			if ev.Kind == WarningEventRelapse {
				if period.Contains(ev.At, from, to) {
					curRelapse++
					sec.Lists["本周再犯"] = append(sec.Lists["本周再犯"], module.WeeklyListItem{Title: wn.Text, Detail: ev.Note})
				} else if period.Contains(ev.At, pFrom, pTo) {
					prevRelapse++
				}
			} else if ev.Kind == WarningEventResolve && period.Contains(ev.At, pFrom, pTo) {
				prevResolved++
			} else if ev.Kind == WarningEventResolve && period.Contains(ev.At, from, to) {
				curResolved++
				sec.Lists["本周解除"] = append(sec.Lists["本周解除"], module.WeeklyListItem{Title: wn.Text, Detail: ev.Note})
			}
		}
	}
	// i、j 为候选位置，按坚持天数从长到短排列，返回是否排在前面，无错误。
	sort.SliceStable(streaks, func(i, j int) bool { return streaks[i].days > streaks[j].days })
	for i, sr := range streaks {
		if i >= 3 {
			break
		}
		sec.Lists["坚持最长"] = append(sec.Lists["坚持最长"], module.WeeklyListItem{Title: sr.text, Detail: fmt.Sprintf("已坚持 %d 天", sr.days)})
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "警示再犯", Current: curRelapse, Previous: prevRelapse, Unit: "次"},
		{Label: "本周解除警示", Current: curResolved, Previous: prevResolved, Unit: "条"},
	}
	return sec, nil
}
