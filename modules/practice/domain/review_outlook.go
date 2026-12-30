// 复习日历是评分重放的只读投影。按单元只计下次到期，建议日期和实际派发、原始到期日相互独立。
package domain

import (
	"math"
	"time"
)

// recallRisk 接收模型估计和策略目标（均为 0 到 1 的比例），返回与目标相对的风险档。非法结果降级为空，不抛出错误。
func recallRisk(recall, target float64) string {
	switch {
	case math.IsNaN(recall) || recall < 0 || recall > 1:
		return ""
	case recall >= target:
		return "steady"
	case recall <= target-0.05:
		return "high"
	default:
		return "watch"
	}
}

// RiskPriority 无参数，返回同一到期日内的优先级。缺少可信评分时仍按旧顺序等待，不将未知风险当作超标。
func (s ScheduleState) RiskPriority() int {
	switch s.Risk {
	case "high":
		return 2
	case "watch":
		return 1
	default:
		return 0
	}
}

// OutlookUnit 只携带当前生效的排期和题卡分类。单元身份在仓储重放时已去重，聚合不需要卡面、答案或任何用户资料。
type OutlookUnit struct {
	State   ScheduleState
	Problem bool
}

// ReviewCount 分开统计卡片单元和算法题，避免挖空数量被误解为实体卡数。
type ReviewCount struct {
	Cards    int `json:"cards"`
	Problems int `json:"problems"`
}

// add 接收题目类别标志和有符号整数增量，无返回值。移动时成对调用，总量不变，无错误。
func (n *ReviewCount) add(problem bool, amount int) {
	if problem {
		n.Problems += amount
	} else {
		n.Cards += amount
	}
}

// count 接收是否统计算法题，返回对应分类的数量，无错误。
func (n ReviewCount) count(problem bool) int {
	if problem {
		return n.Problems
	}
	return n.Cards
}

// OutlookDay 展示原到期量及建议预留量。逾期未复习的单元归入首日，并通过 Overdue 单独给出数量。
type OutlookDay struct {
	Date      string      `json:"date"`
	Due       ReviewCount `json:"due"`
	Suggested ReviewCount `json:"suggested"`
}

// ReviewShift 表示从下次到期日提前到某个建议日的合计数量。只返回日期与数量，避免透出卡面提示和面试内容。
type ReviewShift struct {
	From  string      `json:"from"`
	To    string      `json:"to"`
	Units ReviewCount `json:"units"`
}

// ReviewOutlook 描述排期时区内的未来负担。风险只针对已经到期的有效单元，待核实数量按未来评分事件计。
type ReviewOutlook struct {
	Zone    string        `json:"zone"`
	Policy  ReviewPolicy  `json:"policy"`
	Days    []OutlookDay  `json:"days"`
	Moves   []ReviewShift `json:"moves"`
	Overdue ReviewCount   `json:"overdue"`
	High    ReviewCount   `json:"high"`
	Watch   ReviewCount   `json:"watch"`
	Steady  ReviewCount   `json:"steady"`
	Pending ReviewCount   `json:"pending"`
}

// BuildReviewOutlook 接收已验证策略、去重后的有效单元及当前规划时间，返回连续九十个自然日的复习负担。未确认评分和超出范围的单元不派发，无错误。
// 仅预估已经存在的下一次到期，不假设用户后续的评分，避免把策略切换时的模拟次数当成实际待办。
func BuildReviewOutlook(policy ReviewPolicy, units []OutlookUnit, now time.Time) ReviewOutlook {
	const horizon = 90
	out := ReviewOutlook{Zone: now.Location().String(), Policy: policy, Days: make([]OutlookDay, horizon), Moves: []ReviewShift{}}
	start := calendarDay(now, now.Location())
	for i := range out.Days {
		out.Days[i].Date = now.AddDate(0, 0, i).Format(time.DateOnly)
	}
	// 每个到期日按最大可提前天数聚合，移动次数不受数据库查询顺序影响，也无需暴露单元标识。
	var flexible [horizon][4]ReviewCount
	for _, unit := range units {
		s, problem := unit.State, unit.Problem
		out.Pending.add(problem, s.Pending)
		if s.DueAt == nil {
			continue
		}
		offset := calendarDay(*s.DueAt, now.Location()) - start
		if offset >= horizon {
			continue
		}
		if offset < 0 {
			out.Overdue.add(problem, 1)
		}
		day := max(0, offset)
		out.Days[day].Due.add(problem, 1)
		out.Days[day].Suggested.add(problem, 1)
		if day == 0 {
			switch s.Risk {
			case "high":
				out.High.add(problem, 1)
			case "watch":
				out.Watch.add(problem, 1)
			case "steady":
				out.Steady.add(problem, 1)
			}
			continue
		}
		// 只有 FSRS 证据充分、当前达到目标且没有待核实评分的长间隔单元可提前。固定周期与旧排期保持原日。
		// 最多提前原间隔的一成、上限三天，不挪到今天，不允许把已到期或高风险单元延后。
		if policy.Algorithm == "fsrs" && s.Risk == "steady" && s.Pending == 0 && s.Interval >= 10 {
			lead := min(3, day-1, int(s.Interval/10))
			flexible[day][lead].add(problem, 1)
		}
	}
	for day, options := range flexible {
		var moved [4]ReviewCount
		// 先处理选择范围较小的单元。每次移动都要求分类和总量同时更均匀，不把算法题高峰换成卡片高峰。
		for lead := 1; lead <= 3; lead++ {
			for _, problem := range []bool{false, true} {
				for left := options[lead].count(problem); left > 0; left-- {
					target := quieterDay(out.Days, day, lead, problem)
					if target == day {
						break
					}
					out.Days[day].Suggested.add(problem, -1)
					out.Days[target].Suggested.add(problem, 1)
					moved[day-target].add(problem, 1)
				}
			}
		}
		for advance, n := range moved {
			if n.Cards+n.Problems > 0 {
				out.Moves = append(out.Moves, ReviewShift{From: out.Days[day].Date, To: out.Days[day-advance].Date, Units: n})
			}
		}
	}
	return out
}

// quieterDay 接收日历、到期下标、可提前天数和题目分类，返回总负担最低的可用下标。同量优先离原日最近的日期，找不到时返回原下标，无错误。
func quieterDay(days []OutlookDay, day, lead int, problem bool) int {
	from := days[day].Suggested
	best, ceiling := day, from.Cards+from.Problems-1
	for i := day - 1; i >= max(1, day-lead); i-- {
		candidate := days[i].Suggested
		total := candidate.Cards + candidate.Problems
		if total < ceiling && candidate.count(problem)+1 < from.count(problem) {
			best, ceiling = i, total
		}
	}
	return best
}
