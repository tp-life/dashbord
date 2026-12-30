// 热点雷达模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package hot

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
	sec := module.WeeklySection{Module: m.ID(), Title: "热点雷达"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 复用同一日历边界；各来源的只读查询互不持锁，不跨外部调用开启事务。
	pFrom, pTo := period.Previous(from, to), from
	sec.Lists = map[string][]module.WeeklyListItem{}
	hs := m.st
	kws, err := hs.ListHotKeywords()
	if err != nil {
		return sec, err
	}
	watch, block := HotWords(kws)
	// 接收 from、to（time.Time，采样区间），返回命中项与缓存错误。屏蔽词优先于关注词。
	hits := func(from, to time.Time) ([]HotItem, error) {
		if len(watch) == 0 {
			return nil, nil
		}
		items, _, err := hs.ListHotItemsBetween(from.Unix(), to.Unix())
		out := items[:0]
		for _, it := range items {
			if len(HotMatches(it.Title, watch)) > 0 && len(HotMatches(it.Title, block)) == 0 {
				out = append(out, it)
			}
		}
		return out, err
	}
	cur, err := hits(from, to)
	if err != nil {
		return sec, err
	}
	for _, it := range cur[:min(len(cur), 5)] {
		sec.Lists["盯梢词命中"] = append(sec.Lists["盯梢词命中"], module.WeeklyListItem{Title: it.Title, Detail: it.Source})
	}
	metric := module.WeeklyMetric{Label: "盯梢词命中", Current: len(cur), Unit: "条"}
	// 采样缓存有保留期限，未覆盖上一期时不把缺失样本显示成零。
	if oldest := hs.OldestHotSample(); oldest > 0 && oldest <= pFrom.Unix()+24*3600 {
		prev, err := hits(pFrom, pTo)
		if err != nil {
			return sec, err
		}
		metric.Previous = len(prev)
	} else {
		metric.NoPrevious = true
	}
	sec.Metrics = []module.WeeklyMetric{metric}
	return sec, nil
}
