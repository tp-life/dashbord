// 计划区间是任务自己的自然日范围。它不表示执行时长、日程占用、提醒时间或交付承诺。
package board

import (
	"errors"
	"slices"
	"time"
)

// Span 包含首尾两个自然日。空指针表示未计划，单日任务的起止相同，不做本机时区换算。
type Span struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// Validate 无参数，返回不规范日期或逆序错误。只接收固定格式，后续按字典序比较不会受时区和夏令时影响。
func (s *Span) Validate() error {
	if s == nil {
		return nil
	}
	for _, v := range []string{s.Start, s.End} {
		if _, err := time.Parse(time.DateOnly, v); err != nil || v < "0001-01-01" {
			return errors.New("请填写有效的计划起止日期")
		}
	}
	if s.Start > s.End {
		return errors.New("计划结束不能早于开始")
	}
	return nil
}

// Bar 为顺延计算的最小输入。已结束的任务不能因其他任务变化而移动。依赖仅按稳定标识解析。
type Bar struct {
	ID     string   `json:"id"`
	Span   *Span    `json:"span"`
	Before []string `json:"before"`
	Closed bool     `json:"closed"`
}

// Shift 记录单项批准的前后区间，清空时 After 为空。
type Shift struct {
	ID     string `json:"id"`
	Before *Span  `json:"before"`
	After  *Span  `json:"after"`
}

// ShiftPlan 接收 bars（可见任务）、id（手动调整目标）、next（新范围或清空）和 cascade（是否建议顺延后继）。
// 返回按依赖顺序排列的变动或无效日期、不可见目标、环路错误。不改原始快照，不为未计划任务猜测工期。
func ShiftPlan(bars []Bar, id string, next *Span, cascade bool) ([]Shift, error) {
	if err := next.Validate(); err != nil {
		return nil, err
	}
	nodes := map[string]Bar{}
	edges := map[string][]string{}
	for _, b := range bars {
		if err := b.Span.Validate(); err != nil {
			return nil, err
		}
		nodes[b.ID] = b
		if b.Closed || b.Span == nil {
			continue
		}
		for _, pre := range b.Before {
			edges[pre] = append(edges[pre], b.ID)
		}
	}
	target, ok := nodes[id]
	if !ok || target.Closed {
		return nil, errors.New("任务不可用或已经结束")
	}
	if target.Span == nil && next == nil || target.Span != nil && next != nil && *target.Span == *next {
		return nil, errors.New("计划区间没有变化")
	}
	out := []Shift{{ID: id, Before: target.Span, After: next}}
	// 缩短或删除前置项时不回拉后继。只有向后移动并且产生实际挤占才建议顺延。
	if !cascade || next == nil || target.Span != nil && next.End <= target.Span.End {
		return out, nil
	}
	// 先对受影响的子图做拓扑排序。菱形依赖必须等所有前置项都有新结束日，再计算一次后继。
	queue := []string{id}
	seen := map[string]bool{id: true}
	count := map[string]int{}
	for i := 0; i < len(queue); i++ {
		for _, child := range edges[queue[i]] {
			count[child]++
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	if count[id] != 0 {
		return nil, errors.New("依赖存在循环，请先处理或只修改当前任务")
	}
	queue = queue[:1]
	changed := map[string]*Span{id: next}
	for i := 0; i < len(queue); i++ {
		node := nodes[queue[i]]
		if node.ID != id {
			last := ""
			for _, pre := range node.Before {
				if moved := changed[pre]; moved != nil && moved.End > last {
					last = moved.End
				}
			}
			if last >= node.Span.Start {
				// 以自然日为单位保留原首尾间隔。使用日序而非 Duration，避免跨数百年时纳秒差溢出。
				a, _ := time.Parse(time.DateOnly, node.Span.Start)
				b, _ := time.Parse(time.DateOnly, node.Span.End)
				day, _ := time.Parse(time.DateOnly, last)
				start := day.AddDate(0, 0, 1)
				end := start.AddDate(0, 0, int((b.Unix()-a.Unix())/86400))
				after := &Span{Start: start.Format(time.DateOnly), End: end.Format(time.DateOnly)}
				if err := after.Validate(); err != nil {
					return nil, err
				}
				changed[node.ID] = after
				out = append(out, Shift{ID: node.ID, Before: node.Span, After: after})
			}
		}
		children := edges[node.ID]
		slices.Sort(children)
		for _, child := range children {
			count[child]--
			if count[child] == 0 {
				queue = append(queue, child)
			}
		}
	}
	if len(queue) != len(seen) {
		return nil, errors.New("后续任务存在循环，无法顺延")
	}
	return out, nil
}
