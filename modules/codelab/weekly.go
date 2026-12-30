// 源码模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package codelab

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/period"
)

// WeeklyStats 接收 ctx（context.Context，取消信号）、from 和 to（time.Time，左闭右开区间）。
// 返回本模块的统计分区或区间、取消、读取错误。查询失败时不以零值代替真实结果。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: m.ID(), Title: "源码"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 复用同一日历边界；各来源的只读查询互不持锁，不跨外部调用开启事务。
	pFrom, pTo := period.Previous(from, to), from
	sec.Lists = map[string][]module.WeeklyListItem{}

	cs := m.Store
	progs, err := cs.ListCodelabProgress("")
	if err != nil {
		return sec, err
	}
	qas, err := cs.ListCodelabQA("")
	if err != nil {
		return sec, err
	}
	reads, err := cs.ListCodelabFilesRead("", "")
	if err != nil {
		return sec, err
	}

	curSteps, prevSteps := 0, 0
	for _, p := range progs {
		t := time.Unix(p.DoneAt, 0)
		if period.Contains(t, from, to) {
			curSteps++
		} else if period.Contains(t, pFrom, pTo) {
			prevSteps++
		}
	}
	curQA, prevQA := 0, 0
	for _, q := range qas {
		t := time.Unix(q.CreatedAt, 0)
		if period.Contains(t, from, to) {
			curQA++
		} else if period.Contains(t, pFrom, pTo) {
			prevQA++
		}
	}
	curRead, prevRead := 0, 0
	for _, rd := range reads {
		t := time.Unix(rd.ReadAt, 0)
		if period.Contains(t, from, to) {
			curRead++
		} else if period.Contains(t, pFrom, pTo) {
			prevRead++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "完成路线步骤", Current: curSteps, Previous: prevSteps, Unit: "步"},
		{Label: "已读源码文件", Current: curRead, Previous: prevRead, Unit: "个"},
		{Label: "源码问答", Current: curQA, Previous: prevQA, Unit: "次"},
	}
	return sec, nil
}
