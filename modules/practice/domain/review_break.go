// 复习休假聚合只控制提醒和建议的发放。评分、复习算法、真实到期日及原有学习计划始终保持独立。
package domain

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// BreakRequest 是用户在当前分支头上作出的选择。暂停可留空返学日，主动恢复则按操作当日开始分批。
type BreakRequest struct {
	ID       string   `json:"id"`
	Parents  []string `json:"parents,omitempty"`
	Mode     string   `json:"mode"`
	Zone     string   `json:"zone"`
	Return   string   `json:"return,omitempty"`
	Cards    int      `json:"cards,omitempty"`
	Problems int      `json:"problems,omitempty"`
}

// BreakRevision 是不可变操作，逻辑序号只用于校验因果关系。实际生效的日界由确认时区和时间决定。
type BreakRevision struct {
	BreakRequest
	Seq int   `json:"seq"`
	At  int64 `json:"at"`
}

// Validate 无参数，校验可独立同步的版本、时区与限额。返回格式错误，父修订允许稍后到达。
func (r BreakRevision) Validate() error {
	if len(r.ID) != 36 || r.Seq < 1 || r.Seq > 1000000 || r.At <= 0 || (r.Seq == 1) != (len(r.Parents) == 0) || !slices.IsSorted(r.Parents) {
		return errors.New("休假版本或操作号无效")
	}
	for i, id := range r.Parents {
		if len(id) != 36 || id == r.ID || i > 0 && r.Parents[i-1] == id {
			return errors.New("休假父版本无效")
		}
	}
	if r.Zone == "" || r.Zone == "Local" || len(r.Zone) > 80 {
		return errors.New("请指定休假时区")
	}
	loc, err := time.LoadLocation(r.Zone)
	if err != nil {
		return errors.New("无法识别休假时区")
	}
	if r.Mode == "normal" {
		if r.Return != "" || r.Cards != 0 || r.Problems != 0 || len(r.Parents) == 0 {
			return errors.New("退出分批恢复时不需要日期或限额")
		}
		return nil
	}
	if r.Cards < 1 || r.Cards > 500 || r.Problems < 1 || r.Problems > 100 {
		return errors.New("每天补习卡片应为 1 至 500 个单元，算法题应为 1 至 100 题")
	}
	switch r.Mode {
	case "pause":
		if r.Return != "" {
			start, _, err := (Day{Zone: r.Zone, Date: r.Return}).Bounds()
			if err != nil || !start.After(time.Unix(r.At, 0).In(loc)) {
				return errors.New("自动恢复日期必须晚于今天")
			}
		}
	case "adjust":
		// 调额只能作用于已开始的批次。原日界作为不可变输入保存，重放时不依赖调额当天的时区。
		start, _, err := (Day{Zone: r.Zone, Date: r.Return}).Bounds()
		if err != nil || len(r.Parents) == 0 || start.Unix() > r.At {
			return errors.New("调额必须关联已开始的返学批次")
		}
	case "resume":
		if r.Return != "" || len(r.Parents) == 0 {
			return errors.New("立即恢复须关联休假版本且不能设置未来日期")
		}
	default:
		return errors.New("未知的复习休假操作")
	}
	return nil
}

// ReviewWindow 表示可重建的休假投影。Heads 用于乐观并发校验，分歧保留全部原始意见供用户选择。
type ReviewWindow struct {
	Heads      []string        `json:"heads"`
	Choices    []BreakRevision `json:"choices"`
	Paused     bool            `json:"paused"`
	Incomplete bool            `json:"incomplete"`
	Zone       string          `json:"zone"`
	Return     string          `json:"return,omitempty"`
	Cards      int             `json:"cards"`
	Problems   int             `json:"problems"`
	seq        int
	start      time.Time
}

// ReplayBreaks 接收全部休假修订、当前时间和默认时区，返回固定日界下的休假状态。无外部错误。
// 收到子版本后先等待缺失的依赖。并发期间仍在休假的分支优先，多个恢复方案按较小限额执行，直到用户统一选择。
func ReplayBreaks(rows []BreakRevision, now time.Time, zone string) ReviewWindow {
	w := ReviewWindow{Heads: []string{}, Choices: []BreakRevision{}, Zone: zone}
	versions := map[string]BreakRevision{}
	consumed := map[string]bool{}
	for _, r := range rows {
		versions[r.ID] = r
		w.seq = max(w.seq, r.Seq)
		for _, id := range r.Parents {
			consumed[id] = true
		}
	}
	for id, r := range versions {
		seq := 0
		for _, parent := range r.Parents {
			p, ok := versions[parent]
			if !ok {
				w.Incomplete = true
			}
			seq = max(seq, p.Seq)
		}
		if seq+1 != r.Seq {
			w.Incomplete = true
		}
		if !consumed[id] {
			w.Heads = append(w.Heads, id)
		}
	}
	slices.Sort(w.Heads)
	var indefinite bool
	for _, id := range w.Heads {
		r := versions[id]
		w.Choices = append(w.Choices, r)
		if r.Mode == "normal" {
			continue
		}
		if w.Cards == 0 {
			w.Cards, w.Problems = r.Cards, r.Problems
		}
		w.Cards, w.Problems = min(w.Cards, r.Cards), min(w.Problems, r.Problems)
		if r.Mode == "pause" && r.Return == "" {
			indefinite = true
			w.Zone, w.Return = r.Zone, ""
			continue
		}
		if indefinite {
			continue
		}
		date := r.Return
		if r.Mode == "resume" {
			loc, err := time.LoadLocation(r.Zone)
			if err != nil {
				w.Incomplete = true
				continue
			}
			date = time.Unix(r.At, 0).In(loc).Format(time.DateOnly)
		}
		start, _, err := (Day{Zone: r.Zone, Date: date}).Bounds()
		if err != nil {
			w.Incomplete = true
			continue
		}
		if start.After(w.start) {
			w.start, w.Return, w.Zone = start, date, r.Zone
		}
	}
	w.Paused = w.Incomplete || indefinite || w.start.After(now)
	return w
}

// Next 接收用户操作和服务端时刻，返回可追加的休假修订或版本冲突错误。不能用旧页面直接解除新设备的暂停。
func (w ReviewWindow) Next(cmd BreakRequest, now time.Time) (BreakRevision, error) {
	r := BreakRevision{BreakRequest: cmd, Seq: w.seq + 1, At: now.Unix()}
	if w.Incomplete || !slices.Equal(cmd.Parents, w.Heads) {
		return r, errors.New("休假安排已变化或同步尚未完成，请刷新核对")
	}
	if cmd.Mode == "adjust" && (w.Paused || w.Return == "" || cmd.Zone != w.Zone || cmd.Return != w.Return) {
		return r, errors.New("调整每日补习量时不能改变原返学日和时区")
	}
	if cmd.Mode == "resume" && !w.Paused {
		return r, errors.New("当前没有需要恢复的休假")
	}
	if cmd.Mode == "normal" && w.Paused {
		return r, errors.New("请先结束休假并分批恢复")
	}
	return r, r.Validate()
}

// Backlog 接收真实排期，返回该单元是否属于返学日及之前积压且尚未补习的记录，无错误。
// 返学后已经评分的单元即使再次到期也按正常排期处理。固定休假时区，不能因旅行而重置批次。
func (w ReviewWindow) Backlog(s ScheduleState) bool {
	if w.Paused || w.start.IsZero() || s.DueAt == nil || s.LastAt == nil {
		return false
	}
	return s.LastAt.Before(w.start) && s.DueAt.Before(w.start.AddDate(0, 0, 1))
}

// BatchUnit 为一个待发放的题目或卡片挖空。稳定键只用于同一时刻到期时的排序。
type BatchUnit struct {
	Key   string
	State ScheduleState
}

// Batch 表示今日可发放的单元及本日仍需等待的数量。不同类型各自限量，状态不写回评分。
type Batch struct {
	Allowed map[string]bool
	Backlog int
	Held    int
}

// Release 接收当前候选、今日已补数量及分类上限，返回可发放集合与积压计数，无错误。
// 按实际到期时间先后补习，按稳定键打破同秒平局。撤销评分后重放释放名额，不依赖本机翻页进度。
func (w ReviewWindow) Release(units []BatchUnit, done, limit int) Batch {
	b := Batch{Allowed: map[string]bool{}}
	var overdue []BatchUnit
	for _, u := range units {
		if w.Paused {
			b.Held++
			continue
		}
		if w.Backlog(u.State) {
			overdue = append(overdue, u)
		} else {
			b.Allowed[u.Key] = true
		}
	}
	// 比较两个有排期的单元，返回稳定的到期顺序，无外部错误。
	slices.SortFunc(overdue, func(a, b BatchUnit) int {
		return cmp.Or(a.State.DueAt.Compare(*b.State.DueAt), cmp.Compare(a.Key, b.Key))
	})
	b.Backlog = len(overdue)
	for i, u := range overdue {
		if i < limit-done {
			b.Allowed[u.Key] = true
		} else {
			b.Held++
		}
	}
	return b
}
