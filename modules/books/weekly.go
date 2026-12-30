// 书架模块通过内核统计插槽提供区间摘要，原始记录由本模块独占。统计可重算，不写入同步和备份。
package books

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/module"
)

// WeeklyStats 接收 ctx（context.Context，取消信号）、from 和 to（time.Time，左闭右开区间）。
// 返回本模块的统计分区或区间、取消、读取错误。查询失败时不以零值代替真实结果。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: m.ID(), Title: "书架"}
	if !from.Before(to) {
		return sec, errors.New("统计区间无效")
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	// 单条只读聚合使用同一数据库快照，不持有写锁，也不需要额外事务。
	var current, finished int
	err := m.st.db().QueryRowContext(ctx, `SELECT
    (SELECT COUNT(*) FROM book_annotations WHERE created_at>=? AND created_at<?),
    (SELECT COUNT(*) FROM books WHERE finished_at>=? AND finished_at<?)`, from.UTC(), to.UTC(), from.UTC(), to.UTC()).Scan(&current, &finished)
	if err != nil {
		return sec, err
	}
	sec.Metrics = []module.WeeklyMetric{{Label: "新增书摘划线", Current: current, NoPrevious: true}, {Label: "读完书籍", Current: finished, NoPrevious: true}}
	return sec, nil
}
