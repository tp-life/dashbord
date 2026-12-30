// 复习领域以评分事实重建排期。未来负担的演算只推进临时副本，禁止把预测当作真实评分。
package domain

import (
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

// ReviewEvent 只包含重放所需的有效评分、稳定标识和发生时间，不携带题面或代码。
type ReviewEvent struct {
	ID    string
	At    time.Time
	Grade string
}

// ScheduleState 是可丢弃的排期投影。待核实事件单列，不能把设备时钟误差转为长期免复习。
type ScheduleState struct {
	// 遗忘风险只在本次重放中估计。没有模型或证据时省略，不把逾期天数换算成概率。
	Risk     string     `json:"risk,omitempty"`
	Reps     int        `json:"reps"`
	Lapses   int        `json:"lapses"`
	Interval float64    `json:"interval_days"`
	Ease     float64    `json:"ease"`
	LastAt   *time.Time `json:"last_at,omitempty"`
	DueAt    *time.Time `json:"due_at,omitempty"`
	// 最新有效评分号只供临时重练选择原事件，复用当前算法的精度和同秒顺序，不改变既有排期协议。
	LastID     string `json:"-"`
	LastGrade  string `json:"last_grade,omitempty"`
	Pending    int    `json:"pending,omitempty"`
	TotalCount int    `json:"total_count"`
}

// ReviewPolicy 固定全局策略版本。固定周期的 reset 表示从头开始，step 表示退一档。
type ReviewPolicy struct {
	Algorithm string  `json:"algorithm"`
	Version   string  `json:"version"`
	Retention float64 `json:"retention,omitempty"`
	Days      []int   `json:"days,omitempty"`
	Failure   string  `json:"failure,omitempty"`
}

// FSRSVersion 固定模型实现、权重集合与长期模式。升级时需另建版本，避免重放旧策略时改变排期。
const FSRSVersion = "go-fsrs-3.3.1/default-long-term"

// DefaultPolicy 接收 fresh（bool，是否确认新档案），返回冻结参数的默认策略。无错误，未知来源沿用旧排期。
func DefaultPolicy(fresh bool) ReviewPolicy {
	if fresh {
		return ReviewPolicy{Algorithm: "fsrs", Version: FSRSVersion, Retention: 0.9}
	}
	return ReviewPolicy{Algorithm: "sm2", Version: "1"}
}

// Validate 无参数，返回版本、参数范围或混用字段错误。严格限制周期避免溢出，升级不能悄悄换用新权重。
func (p ReviewPolicy) Validate() error {
	switch p.Algorithm {
	case "fsrs":
		if p.Version == FSRSVersion && p.Retention >= 0.7 && p.Retention <= 0.97 && p.Failure == "" && p.Days == nil {
			return nil
		}
	case "sm2":
		if p.Version == "1" && p.Retention == 0 && p.Failure == "" && p.Days == nil {
			return nil
		}
	case "fixed":
		if p.Version == "1" && p.Retention == 0 && (p.Failure == "reset" || p.Failure == "step") && len(p.Days) > 0 && len(p.Days) <= 32 {
			prev := 0
			for _, d := range p.Days {
				if d <= prev || d > 3650 {
					return errors.New("请按升序填写 1 到 3650 天的周期，不能重复")
				}
				prev = d
			}
			return nil
		}
	}
	return errors.New("复习策略版本或参数不受支持，请核对设置并升级客户端")
}

// MemoryModel 是单个复习单元的记忆模型端口。实现由外层按版本创建，领域不依赖第三方库。
type MemoryModel interface {
	// Next 接收已排序的有效评分，返回至少一天的下一间隔，无错误。
	Next(ReviewEvent) int
	// RecallAt 接收估计时刻，返回临时模型的回忆概率。未评分或时钟异常时由领域调用前过滤。
	RecallAt(time.Time) float64
}

// ReplayReview 接收策略、评分列表、截止时间和单元专属模型，返回排期。策略须已校验，零截止时间保留完整旧重放，无错误。
func ReplayReview(p ReviewPolicy, events []ReviewEvent, now time.Time, model MemoryModel) ScheduleState {
	st := ScheduleState{}
	if p.Algorithm == "sm2" {
		st.Ease = 2.5
	}
	sorted := slices.Clone(events)
	if p.Algorithm != "sm2" {
		// 旧同步协议只传 UTC 秒。新模型按同一精度和操作号排序，避免同秒的多次评分跨端次序相反。
		// SM-2 的历史投影保留旧库原精度，升级时不能改变当年的最后一次评分。
		for i := range sorted {
			sorted[i].At = sorted[i].At.UTC().Truncate(time.Second)
		}
	}
	// 比较两条评分（ReviewEvent），返回时间及稳定键顺序。相同时刻也能在离线设备上收敛，无错误。
	slices.SortFunc(sorted, func(a, b ReviewEvent) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	seen := make(map[string]bool, len(events))
	// 同一自然日连续翻卡无法验证隔天保持能力。按排期时区数独立评分日，避免跨午夜或同秒重发抬高可信度。
	distinct, previous := 0, 0
	for _, ev := range sorted {
		if ev.ID != "" && seen[ev.ID] {
			continue
		}
		seen[ev.ID] = true
		if !now.IsZero() && ev.At.After(now) {
			st.Pending++
			continue
		}
		st.advance(p, ev, model)
		if model != nil && !now.IsZero() {
			day := calendarDay(ev.At, now.Location())
			if distinct == 0 || day != previous {
				distinct++
				previous = day
			}
		}
	}
	// 未核实的未来评分会改变模型状态，暂不据此排序。仅公开与个人目标的相对分档，不返回精确小数。
	if p.Algorithm == "fsrs" && distinct >= 3 && st.Pending == 0 {
		st.Risk = recallRisk(model.RecallAt(now), p.Retention)
	}
	st.Ease = math.Round(st.Ease*100) / 100
	return st
}

// advance 接收有效策略、按时序到达的单条评分和记忆模型，原地推进一次排期，无返回值和错误。
// 只有正式事件和内存模拟可调用。不同算法共享时间、次数及最近评分的解释。
func (st *ScheduleState) advance(p ReviewPolicy, ev ReviewEvent, model MemoryModel) {
	at := ev.At.UTC()
	grade := NormalizeGrade(ev.Grade)
	st.TotalCount++
	st.LastAt = &at
	st.LastID = ev.ID
	st.LastGrade = grade
	if p.Algorithm == "sm2" {
		st.advanceSM2(grade)
	} else {
		if grade == "again" {
			st.Lapses++
			if p.Failure == "step" {
				st.Reps = max(0, st.Reps-1)
			} else {
				st.Reps = 0
			}
		} else {
			st.Reps++
		}
		if p.Algorithm == "fixed" {
			// 首次通过使用第一档。失败后按回退位置重排，达到最后一档后保持末档。
			st.Reps = min(st.Reps, len(p.Days))
			st.Interval = float64(p.Days[max(0, st.Reps-1)])
		} else {
			st.Interval = float64(model.Next(ReviewEvent{ID: ev.ID, At: at, Grade: grade}))
		}
	}
	due := at.Add(time.Duration(st.Interval*24) * time.Hour)
	st.DueAt = &due
}

// advanceSM2 接收规范评分 grade（string），原地调整间隔和难度，无返回值及错误。
// 逐档沿用旧实现的取整顺序，难度只在完整重放结束时保留两位，避免历史间隔漂移。
func (st *ScheduleState) advanceSM2(grade string) {
	switch grade {
	case "again":
		st.Reps = 0
		st.Interval = 1
		st.Lapses++
		st.Ease = math.Max(1.3, st.Ease-0.2)
	case "hard":
		if st.Reps == 0 {
			st.Interval = 1
		} else {
			st.Interval = math.Max(1, math.Round(st.Interval*1.2))
		}
		st.Reps++
		st.Ease = math.Max(1.3, st.Ease-0.15)
	case "easy":
		if st.Reps == 0 {
			st.Interval = 4
		} else if st.Reps == 1 {
			st.Interval = math.Max(4, math.Round(6*1.3))
		} else {
			st.Interval = math.Max(st.Interval+1, math.Round(st.Interval*st.Ease*1.3))
		}
		st.Reps++
		st.Ease = st.Ease + 0.15
	default:
		if st.Reps == 0 {
			st.Interval = 1
		} else if st.Reps == 1 {
			st.Interval = 6
		} else {
			st.Interval = math.Max(st.Interval+1, math.Round(st.Interval*st.Ease))
		}
		st.Reps++
	}
}

// NormalizeGrade 接收旧评分 g（string），返回四档有效值，旧记录缺失时兼容为 good，无错误。
func NormalizeGrade(g string) string {
	switch g {
	case "again", "hard", "good", "easy":
		return g
	default:
		return "good"
	}
}

// calendarDay 接收时刻 t 和规划时区 loc，返回连续自然日编号。以 UTC 构造日期避免夏令时影响，无错误。
func calendarDay(t time.Time, loc *time.Location) int {
	y, m, d := t.In(loc).Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// IsDue 接收规划时间 now（time.Time），按自然日返回是否到期。未评分返回否，无错误。
func (s ScheduleState) IsDue(now time.Time) bool {
	return s.DueAt != nil && calendarDay(*s.DueAt, now.Location()) <= calendarDay(now, now.Location())
}

// OverdueDays 接收规划时间 now（time.Time），返回非负逾期天数。未到期和新卡均为零，无错误。
func (s ScheduleState) OverdueDays(now time.Time) int {
	if s.DueAt == nil {
		return 0
	}
	return max(0, calendarDay(now, now.Location())-calendarDay(*s.DueAt, now.Location()))
}

// Forecast 接收策略、历史、规划时刻、独立模型和每日计数切片，返回今天的排期并累加未来负担，无错误。
// 已逾期单元从今天补起，之后假设到期当天给出 good。按自然日跳跃，不扫描空白日期或反复重放全部历史。
func Forecast(p ReviewPolicy, events []ReviewEvent, now time.Time, model MemoryModel, daily []int) ScheduleState {
	initial := ReplayReview(p, events, now, model)
	cursor := initial
	start := calendarDay(now, now.Location())
	next := 0
	for cursor.DueAt != nil {
		day := max(next, calendarDay(*cursor.DueAt, now.Location())-start)
		if day >= len(daily) {
			break
		}
		daily[day]++
		// 每日最多一次，夏令时使两个相隔 24 小时的时刻落入同一自然日时也不重复计入。
		cursor.advance(p, ReviewEvent{At: now.AddDate(0, 0, day), Grade: "good"}, model)
		next = day + 1
	}
	return initial
}
