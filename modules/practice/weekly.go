// 学习模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package practice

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
	sec := module.WeeklySection{Module: m.ID(), Title: "学习"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 复用同一日历边界；各来源的只读查询互不持锁，不跨外部调用开启事务。
	pFrom, pTo := period.Previous(from, to), from
	sec.Lists = map[string][]module.WeeklyListItem{}

	ps := m.Store
	atts, err := ps.ListPracticeAttempts("")
	if err != nil {
		return sec, err
	}
	revs, err := ps.ListPracticeCardReviews("")
	if err != nil {
		return sec, err
	}
	ivs, err := ps.ListPracticeInterviews()
	if err != nil {
		return sec, err
	}
	cards, err := ps.ListPracticeCards("", "")
	if err != nil {
		return sec, err
	}
	cardMap := map[string]PracticeCard{}
	for _, c := range cards {
		cardMap[c.ID] = c
	}

	curAtt, prevAtt := 0, 0
	for _, a := range atts {
		if period.Contains(a.FinishedAt, from, to) {
			curAtt++
		} else if period.Contains(a.FinishedAt, pFrom, pTo) {
			prevAtt++
		}
	}
	curRev, prevRev := 0, 0
	lapseByCard := map[string]int{}
	for _, r := range revs {
		if period.Contains(r.ReviewedAt, from, to) {
			curRev++
			if r.Grade == "again" {

				lapseByCard[r.CardID]++
			}
		} else if period.Contains(r.ReviewedAt, pFrom, pTo) {
			prevRev++
		}
	}
	curIV, prevIV := 0, 0
	for _, iv := range ivs {
		if period.Contains(iv.StartedAt, from, to) {
			curIV++
		} else if period.Contains(iv.StartedAt, pFrom, pTo) {
			prevIV++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "做题记录", Current: curAtt, Previous: prevAtt, Unit: "次"},
		{Label: "知识卡片复习", Current: curRev, Previous: prevRev, Unit: "次"},
		{Label: "模拟面试", Current: curIV, Previous: prevIV, Unit: "场"},
	}
	if len(lapseByCard) > 0 {
		type kv struct {
			id string
			n  int
		}
		var list []kv
		for k, v := range lapseByCard {
			list = append(list, kv{k, v})
		}
		// i、j 为两个候选位置，按遗忘次数降序、同数按标识升序，返回是否排在前面，无错误。
		sort.Slice(list, func(i, j int) bool {
			if list[i].n == list[j].n {
				return list[i].id < list[j].id
			}
			return list[i].n > list[j].n
		})
		for i, item := range list {
			if i >= 5 {
				break
			}
			front := item.id
			if c, ok := cardMap[item.id]; ok {
				front = c.Front
			}
			sec.Lists["最常忘的卡片"] = append(sec.Lists["最常忘的卡片"], module.WeeklyListItem{
				Title:  front,
				Detail: fmt.Sprintf("本期遗忘 %d 次", item.n),
			})
		}
	}
	return sec, nil
}
