// GitHub模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package github

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/module"
)

// WeeklyStats 接收 ctx（context.Context，取消信号）、from 和 to（time.Time，左闭右开区间）。
// 返回本模块的统计分区或区间、取消、读取错误。查询失败时不以零值代替真实结果。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: m.ID(), Title: "GitHub"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 单条只读聚合使用同一数据库快照，不持有写锁，也不需要额外事务。
	// 批注以 Unix 秒保存，绑定日期字符串会让整段时间的结果错误地变为零。
	var current int
	err := m.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM github_star_meta WHERE updated_at>=? AND updated_at<?`, from.Unix(), to.Unix()).Scan(&current)
	if err != nil {
		return sec, err
	}
	sec.Metrics = []module.WeeklyMetric{{Label: "整理 Star 批注", Current: current, NoPrevious: true}}
	return sec, nil
}
