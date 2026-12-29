// Package domain 提供 schedule 模块的纯领域规则：周期计算、时段冲突与空闲排程、
// 目标进度汇总与每日计划基线复盘。
// 本包严禁访问数据库、系统时钟、网络或外部模型，所有规则均由显式入参决定，确保确定性与可测性。
package domain

import (
	"fmt"
	"slices"
	"time"
)

// RepeatMode 定义待办/习惯的三种周期推进模式（Q17 / Q56）。
const (
	RepeatModeFixed           = "fixed"            // 固定周期：按原期锚点与序号推进，仅保留唯一有效后继
	RepeatModeAfterCompletion = "after_completion" // 完成后重复：按合并后的有效完成时刻加间隔重算
	RepeatModeIndependent     = "independent"      // 每期独立：每个规则发生期拥有独立身份，互不阻塞
)

// InvalidDayPolicy 定义每月 29/30/31 日在短月中的处理策略（Q18）。
const (
	InvalidDayClamp    = "clamp"    // 取当月最后一天（如非闰年 2 月 28 日），后续仍锚定原日期
	InvalidDaySkip     = "skip"     // 跳过无此日的月份
	InvalidDayRollover = "rollover" // 顺延至次月 1 日（如 3 月 1 日），后续仍锚定原日期
)

// RepeatKind 常量与主模块保持一致，避免循环依赖。
const (
	RepeatNone     = "none"
	RepeatDaily    = "daily"
	RepeatWeekdays = "weekdays"
	RepeatWorkdays = "workdays"
	RepeatWeekly   = "weekly"
	RepeatMonthly  = "monthly"
	RepeatYearly   = "yearly"
)

// RecurrenceRule 描述一条纯周期计算规则。
type RecurrenceRule struct {
	Repeat           string // daily | weekdays | workdays | weekly | monthly | yearly
	Interval         int    // >= 1
	Days             []int  // ISO 周一=1..周日=7（weekly 多选时有效）
	AnchorDay        int    // 每月/每年锚定日（1..31）
	Mode             string // fixed | after_completion | independent
	InvalidDayPolicy string // clamp | skip | rollover
	Until            *time.Time
}

// WorkdayFunc 判断某本地日期是否为法定工作日（含调休上班日）。
type WorkdayFunc func(localDate time.Time) bool

// ISOWeekday 返回 time.Weekday 对应的 ISO 星期号（周一=1 .. 周日=7）。
func ISOWeekday(t time.Time) int {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return int(t.Weekday())
}

// SeriesOccurrenceKey 为周期实例生成与单次改期、设备时区无关的稳定原期身份键。
func SeriesOccurrenceKey(seriesID string, origDate time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return fmt.Sprintf("%s@%s", seriesID, origDate.In(loc).Format("2006-01-02"))
}

// NextOccurrence 按周期规则、模式、缺日策略与目标时区计算紧邻的下一有效发生时刻（DST 安全）。
// - fixed / independent 模式：基于 anchor（原期发生时间）推进 1 期；
// - after_completion 模式：基于 completedAt（有效完成时刻）推进 1 期，保留原钟点。
// 若超过 Until 或规则无效，返回 (zero, false)。
func NextOccurrence(anchor, completedAt time.Time, rule RecurrenceRule, loc *time.Location, isWorkday WorkdayFunc) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if rule.Repeat == "" || rule.Repeat == RepeatNone {
		return time.Time{}, false
	}
	every := rule.Interval
	if every < 1 {
		every = 1
	}
	policy := rule.InvalidDayPolicy
	if policy == "" {
		policy = InvalidDayClamp
	}
	mode := rule.Mode
	if mode == "" {
		mode = RepeatModeFixed
	}

	base := anchor.In(loc)
	if mode == RepeatModeAfterCompletion && !completedAt.IsZero() {
		cLoc := completedAt.In(loc)
		// 完成后重复：日期取完成日，保留原任务的本地钟点（全天任务为 00:00:00）。
		base = time.Date(cLoc.Year(), cLoc.Month(), cLoc.Day(), base.Hour(), base.Minute(), base.Second(), 0, loc)
	}

	anchorDay := rule.AnchorDay
	if anchorDay <= 0 || anchorDay > 31 {
		anchorDay = base.Day()
	}

	daysInMonth := func(y int, m time.Month) int {
		return time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
	}
	resolveMonthDay := func(y int, m time.Month, h, mi, s int) (time.Time, bool) {
		maxD := daysInMonth(y, m)
		if anchorDay <= maxD {
			return makeWallClock(y, m, anchorDay, h, mi, s, loc), true
		}
		switch policy {
		case InvalidDaySkip:
			return time.Time{}, false
		case InvalidDayRollover:
			// 顺延至次月 1 日（如 2 月 31 日 -> 3 月 1 日），不改写规则锚点。
			nextMonth := time.Date(y, m+1, 1, h, mi, s, 0, loc)
			return nextMonth, true
		default: // InvalidDayClamp
			return makeWallClock(y, m, maxD, h, mi, s, loc), true
		}
	}

	byDay := rule.Repeat == RepeatWeekly && len(rule.Days) > 0
	for step := 1; step <= 20000; step++ {
		var cand time.Time
		ok := true
		switch rule.Repeat {
		case RepeatDaily:
			cand = makeWallClock(base.Year(), base.Month(), base.Day()+step*every, base.Hour(), base.Minute(), base.Second(), loc)
		case RepeatWeekdays:
			cand = makeWallClock(base.Year(), base.Month(), base.Day()+step, base.Hour(), base.Minute(), base.Second(), loc)
			if cand.Weekday() == time.Saturday || cand.Weekday() == time.Sunday {
				ok = false
			}
		case RepeatWorkdays:
			cand = makeWallClock(base.Year(), base.Month(), base.Day()+step, base.Hour(), base.Minute(), base.Second(), loc)
			if isWorkday != nil {
				ok = isWorkday(cand)
			} else {
				ok = cand.Weekday() != time.Saturday && cand.Weekday() != time.Sunday
			}
		case RepeatWeekly:
			if byDay {
				cand = makeWallClock(base.Year(), base.Month(), base.Day()+step, base.Hour(), base.Minute(), base.Second(), loc)
				weekOff := weekNumberDiff(base, cand, loc)
				ok = weekOff%every == 0 && slices.Contains(rule.Days, ISOWeekday(cand))
			} else {
				cand = makeWallClock(base.Year(), base.Month(), base.Day()+7*step*every, base.Hour(), base.Minute(), base.Second(), loc)
			}
		case RepeatMonthly:
			totalMonths := (base.Year()*12 + int(base.Month()) - 1) + step*every
			y := totalMonths / 12
			m := time.Month(totalMonths%12 + 1)
			cand, ok = resolveMonthDay(y, m, base.Hour(), base.Minute(), base.Second())
		case RepeatYearly:
			y := base.Year() + step*every
			cand, ok = resolveMonthDay(y, base.Month(), base.Hour(), base.Minute(), base.Second())
		default:
			return time.Time{}, false
		}
		if !ok {
			continue
		}
		if !cand.After(base) {
			continue
		}
		if rule.Until != nil && cand.After(rule.Until.In(loc)) {
			return time.Time{}, false
		}
		return cand, true
	}
	return time.Time{}, false
}

// ExpandIndependentOccurrences 展开每期独立模式在 [from, to) 内的所有规则发生期（支持上限保护，防止无界生成）。
func ExpandIndependentOccurrences(anchor time.Time, rule RecurrenceRule, from, to time.Time, loc *time.Location, isWorkday WorkdayFunc, maxCount int) []time.Time {
	if maxCount <= 0 {
		maxCount = 64
	}
	if loc == nil {
		loc = time.UTC
	}
	var out []time.Time
	cur := anchor.In(loc)
	if !cur.Before(from) && cur.Before(to) {
		out = append(out, cur)
	}
	for len(out) < maxCount {
		next, ok := NextOccurrence(cur, time.Time{}, rule, loc, isWorkday)
		if !ok || !next.Before(to) {
			break
		}
		if !next.Before(from) {
			out = append(out, next)
		}
		cur = next
	}
	return out
}

// makeWallClock 构造本地日历钟点（跨夏令时不固定加 24 小时）。
// 若指定本地时刻因春季夏令时跳过不存在，Go 的 time.Date 会自动落至合法相邻时刻，此处确保不倒退。
func makeWallClock(y int, m time.Month, d, h, mi, s int, loc *time.Location) time.Time {
	return time.Date(y, m, d, h, mi, s, 0, loc)
}

func weekNumberDiff(base, cand time.Time, loc *time.Location) int {
	bMon := mondayOf(base, loc)
	cMon := mondayOf(cand, loc)
	return int(cMon.Sub(bMon).Hours() / (24 * 7))
}

func mondayOf(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	off := ISOWeekday(t) - 1
	return time.Date(t.Year(), t.Month(), t.Day()-off, 0, 0, 0, 0, time.UTC)
}
