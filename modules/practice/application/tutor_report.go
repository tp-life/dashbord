// 报告追问只复核当前存档，不把正文、批注或许可带入后台任务。已回收或恢复后的存档须重新选择。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// ReportReader 只允许核验用户看到的版本，不具备读取私有批注的能力。
type ReportReader interface {
	// CheckTutorReport 接收报告及可见性版本，返回失效或读库错误，不读取与外发无关的个人文字。
	CheckTutorReport(domain.ReportLink) error
}

// checkReportInput 接收当前仓储和包含报告的导师请求，返回来源、用途或依赖错误。
// 用户可以在原稿上删改和追问，不能借此把报告变成其他用途的附件或混入另一来源。
func checkReportInput(repo TutorRepository, in domain.TutorInput) error {
	reader, ok := repo.(ReportReader)
	if !ok || in.Purpose != "coach" || len(in.Report.ID) != 64 || len(in.Report.Revision) != 64 || in.Source != nil || in.Passage != nil ||
		in.Speech != nil || in.Captions != nil || in.Variants != nil || in.LocalBatch != "" || in.Access != "" || in.Version != "" || in.Job != nil || in.Focus != nil || in.Legacy != nil || len(in.Compare) > 0 || in.Goal != "" || len(in.Memories) > 0 {
		return errors.New("报告追问只允许在当前存档范围内进行")
	}
	return reader.CheckTutorReport(*in.Report)
}

// RecheckReports 接收当前报告查询端口 repo，无返回值。回收或合入后取消失效请求和临时回执。
// 在授权锁外查询数据库，防止写入线程和取消线程互相等待；重新加锁后仅处理同一份仍在生效的许可。
func (g *TutorGate) RecheckReports(repo ReportReader) {
	g.mu.Lock()
	active := map[string]*tutorGrant{}
	for id, grant := range g.grants {
		if grant.scope.report.ID != "" {
			active[id] = grant
		}
	}
	g.mu.Unlock()
	for id, grant := range active {
		if repo.CheckTutorReport(grant.scope.report) == nil {
			continue
		}
		g.mu.Lock()
		if g.grants[id] == grant {
			delete(g.grants, id)
			if grant.cancel != nil {
				grant.cancel()
			}
		}
		g.mu.Unlock()
	}
}
