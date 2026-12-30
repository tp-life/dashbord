// 阅读模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package rss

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
	sec := module.WeeklySection{Module: m.ID(), Title: "阅读"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 单条只读聚合使用同一数据库快照，不持有写锁，也不需要额外事务。
	// 依据条目排序时间统计当前已读或已收藏的条目，不能用最近一页的样本代替整个区间。
	// 月、季按自然月回退，周按当地日历回退，避免夏令时切换导致统计日偏移。
	previous := period.Previous(from, to)
	var read, lastRead, starred, lastStarred int
	err := m.st.db().QueryRowContext(ctx, `SELECT
    COUNT(CASE WHEN sort_at>=? AND read=1 THEN 1 END),
    COUNT(CASE WHEN sort_at<? AND read=1 THEN 1 END),
    COUNT(CASE WHEN sort_at>=? AND starred=1 THEN 1 END),
    COUNT(CASE WHEN sort_at<? AND starred=1 THEN 1 END)
    FROM rss_articles WHERE sort_at>=? AND sort_at<?`, from.UTC(), from.UTC(), from.UTC(), from.UTC(), previous.UTC(), to.UTC()).Scan(&read, &lastRead, &starred, &lastStarred)
	if err != nil {
		return sec, err
	}
	sec.Metrics = []module.WeeklyMetric{{Label: "已读文章/视频", Current: read, Previous: lastRead, Unit: "篇"}, {Label: "新增收藏", Current: starred, Previous: lastStarred, Unit: "篇"}}
	return sec, nil
}
