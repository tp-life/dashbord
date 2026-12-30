// 报告补齐用例一次只处理一个分段，读取范围由任务决定。仓储适配器负责将报告、出站意图和检查点一起提交。
package application

import (
	"dashbord/modules/practice/domain"
	"time"
)

// BatchReports 是当前分段的事务端口，无权调用模型、笔记或修改事实来源。
type BatchReports interface {
	// HasPeriod 接收日历范围与截止日，返回是否已有完整报告（含已回收）及查询错误。
	HasPeriod(domain.ReportScope, string) (bool, error)
	// BreakHistory 无参数，返回休假历史或存储错误。
	BreakHistory() ([]domain.BreakRevision, error)
	// PeriodInput 接收统计日，返回当前事务中可读取的报告事实或同步未齐等错误。
	PeriodInput(domain.Day) (domain.ReportInput, error)
	// SavePeriod 接收本地统计报告，返回新增标记及写入或同步登记错误。
	SavePeriod(domain.StudyReport) (bool, error)
}

// ProcessPeriod 接收事务仓储、可执行任务与当前时间，返回本期是否新增报告和错误。休假、考试或时钟回拨必须先等待核对，不消耗当前分段。
func ProcessPeriod(repo BatchReports, b *domain.ReportBatch, now time.Time) (bool, error) {
	scope, through, err := b.Next()
	if err != nil {
		return false, err
	}
	start, _, err := b.Anchor.Bounds()
	if err != nil {
		return false, err
	}
	if now.Before(start) {
		b.State, b.Reason = "waiting", "服务日期早于确认日，请校准时间后继续"
		return false, nil
	}
	breaks, err := repo.BreakHistory()
	if err != nil {
		return false, err
	}
	if domain.ReplayBreaks(breaks, now, scope.Day.Zone).Paused {
		b.State, b.Reason = "waiting", "休假期间已暂停，结束后可继续"
		return false, nil
	}
	exists, err := repo.HasPeriod(scope, through)
	if err != nil {
		return false, err
	}
	if exists {
		b.Advance(false, true)
		return false, nil
	}
	// 每一期均在事务内重新读取当前允许使用的事实。此前分段不会缓存正文，也不覆盖手动保存、回收或同步过来的报告。
	in, err := repo.PeriodInput(scope.Day)
	if err != nil {
		return false, err
	}
	if (domain.AdviceContext{Now: now, Drills: in.Drills}).Examining() {
		b.State, b.Reason = "waiting", "限时考试中，请交卷后继续"
		return false, nil
	}
	report, err := in.BuildReport(scope, now)
	if err != nil {
		return false, err
	}
	if report.Empty {
		b.Advance(false, false)
		return false, nil
	}
	saved, err := repo.SavePeriod(report)
	if err != nil {
		return false, err
	}
	b.Advance(saved, !saved)
	return saved, nil
}
