// 项目模块通过内核 WeeklyReporter 插槽提供只读统计，不向报表传递任务正文、凭据或本机状态。
package projects

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/module"
)

// WeeklyStats 接收上下文及左闭右开时间区间，返回任务完成和创建数量；区间无效、取消或查询失败时返回错误。
// 统计由现有任务实时计算，不新增存储、备份或同步数据。只读单条聚合共享同一快照，允许并发写入，无需额外事务。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	section := module.WeeklySection{Module: m.ID(), Title: "项目与任务"}
	if !from.Before(to) {
		return section, errors.New("统计区间无效")
	}
	var done, created int
	// 沿用任务写入的 UTC 时间绑定方式，避免手工拼接的日期字符串与驱动存储格式不同导致跨日漏计。
	err := m.st.db.QueryRowContext(ctx, `SELECT
 COUNT(CASE WHEN status='done' AND end_reason='' AND done_at>=? AND done_at<? THEN 1 END),
 COUNT(CASE WHEN created_at>=? AND created_at<? THEN 1 END)
 FROM projects_live_tasks`, from.UTC(), to.UTC(), from.UTC(), to.UTC()).Scan(&done, &created)
	if err != nil {
		return section, err
	}
	section.Metrics = []module.WeeklyMetric{
		{Label: "完成任务", Current: done, NoPrevious: true},
		{Label: "新建任务", Current: created, NoPrevious: true},
	}
	return section, nil
}
