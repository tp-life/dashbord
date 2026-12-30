// 周期报告只计算本地统计，不访问模型或外部笔记。运行计时器属于本机进程，生成结果和用户选择随学习同步。
package practice

import (
	"log/slog"
	"time"

	"dashbord/modules/practice/domain"
)

// pendingReport 接收服务端时间，返回最近闭合、尚未保存的周期和错误。先查授权再查范围，已回收的同一周期不由后台复活。
func (s *Store) pendingReport(now time.Time) (domain.ReportScope, bool, error) {
	p, err := s.reportField("", "schedule")
	if err != nil {
		return domain.ReportScope{}, false, err
	}
	due, ok := p.Due(now)
	if !ok {
		return due, false, nil
	}
	start, _, err := due.Day.Bounds()
	if err != nil {
		return due, false, err
	}
	_, end, _ := domain.ReportBounds(due.Kind, start)
	exists, err := s.HasPeriod(due, end.AddDate(0, 0, -1).Format(time.DateOnly))
	return due, !exists, err
}

// generateDueReport 接收当前时间与实时模块开关，返回是否创建和计算错误。无授权时不启动写事务，不生成额外学习偏好。
// 同一设备并发检查时在事务中重查周期，离线设备则依靠确定性报告编号去重。暂停、考试和未完成同步时留待后续检查。
func (m *Module) generateDueReport(now time.Time, enabled func() bool) (bool, error) {
	if !enabled() {
		return false, nil
	}
	if _, pending, err := m.Store.pendingReport(now); err != nil || !pending {
		return false, err
	}
	// 接收写事务仓储，返回是否新增及错误。只处理最近闭合的周期，不连续补发历史，不创建没有事实的空报告。
	return localWrite(m.Store, func(s *Store) (bool, error) {
		scope, ok, err := s.pendingReport(now)
		if err != nil || !ok {
			return false, err
		}
		breaks, err := s.BreakHistory()
		if err != nil {
			return false, err
		}
		if domain.ReplayBreaks(breaks, now, scope.Day.Zone).Paused {
			return false, nil
		}
		in, err := s.reportInput(scope.Day)
		if err != nil {
			return false, err
		}
		if (domain.AdviceContext{Now: now, Drills: in.Drills}).Examining() {
			return false, nil
		}
		report, err := in.BuildReport(scope, now)
		if err != nil || report.Empty || !enabled() {
			return false, err
		}
		return s.persistReport(makeRec("report", report.ID, report))
	})
}

// runReports 接收无参的宿主开关查询函数，循环执行至模块关闭，无返回值。启动后延迟检查，失败等到下一轮，避免对同步中的数据库忙重试。
func (m *Module) runReports(enabled func() bool) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-timer.C:
			changed, err := m.generateDueReport(now, enabled)
			if err != nil {
				slog.Warn("学习报告暂未生成，将在下轮重新检查")
			} else if changed {
				m.emitChanged()
			}
			timer.Reset(30 * time.Minute)
		}
	}
}
