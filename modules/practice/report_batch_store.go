// 本机报告队列的 SQLite 适配器。任务不进入同步目录，已提交的报告沿用原报告类型及可靠出站登记。
package practice

import (
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"time"
)

// HasPeriod 接收统计范围 scope、结束日期 through，返回当前事务是否已有完整报告及读取错误。回收项同样占用该期，禁止自动复活。
func (s *Store) HasPeriod(scope domain.ReportScope, through string) (bool, error) {
	var exists bool
	err := s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_reports WHERE kind=? AND day=? AND zone=? AND through=?)", scope.Kind, scope.Day.Date, scope.Day.Zone, through).Scan(&exists)
	return exists, err
}

// PeriodInput 接收规划日 day，返回本事务中已经过授权过滤的统计事实或读取错误。
func (s *Store) PeriodInput(day domain.Day) (domain.ReportInput, error) { return s.reportInput(day) }

// SavePeriod 接收正式报告 r，返回是否新增及写入错误。复用原报告的规范化与出站登记，必须与检查点在同一写事务中。
func (s *Store) SavePeriod(r domain.StudyReport) (bool, error) {
	return s.persistReport(makeRec("report", r.ID, r))
}

// batchCommand 只接受范围和控制动作，不接收已完成量、报告正文或执行者身份。
type batchCommand struct {
	ID       string     `json:"id"`
	Action   string     `json:"action"`
	Anchor   domain.Day `json:"anchor"`
	Kind     string     `json:"kind"`
	Total    int        `json:"total"`
	Priority bool       `json:"priority"`
	Control  int        `json:"control"`
	Confirm  bool       `json:"confirm"`
}

// batchList 接收本机身份 owner，返回该身份最多二十八条记录，优先显示未结束任务，查询或解码失败时返回错误。单条查询无需额外锁。
func (s *Store) batchList(owner string) ([]domain.ReportBatch, error) {
	return reportRows[domain.ReportBatch](s, `SELECT body FROM practice_report_jobs WHERE owner=? ORDER BY
 json_extract(body,'$.state') IN ('done','cancelled'),rowid DESC LIMIT 28`, owner)
}

// storeBatch 接收当前事务内的任务 b，返回更新错误。ID 不可复用，进度不产生跨设备同步意图。
func (s *Store) storeBatch(b domain.ReportBatch) error {
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	result, err := s.db().Exec("UPDATE practice_report_jobs SET body=? WHERE id=?", string(body), b.ID)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return errors.New("任务已失效")
	}
	return nil
}

// lockBatch 无参数，返回获取本机任务写锁的错误。SQLite 先申请写锁再读控制版本，避免并发暂停、取消与检查点互相覆盖。
func (s *Store) lockBatch() error {
	_, err := s.db().Exec("UPDATE practice_report_jobs SET body=body WHERE id=''")
	return err
}

// changeBatch 接收已验证的 owner、用户指令 cmd 和服务时间 now，返回版本冲突、权限或提交错误。仅写本机运行态，独立事务避免无关偏好变更。
func (s *Store) changeBatch(owner string, cmd batchCommand, now time.Time) error {
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	u := &Store{wb: s.wb, tx: tx}
	if err = u.lockBatch(); err != nil {
		return err
	}
	rows, err := reportRows[domain.ReportBatch](u, "SELECT body FROM practice_report_jobs WHERE owner=? AND id=?", owner, cmd.ID)
	if err != nil {
		return err
	}
	if cmd.Action == "start" {
		if !cmd.Confirm {
			return errors.New("请先确认补齐范围")
		}
		if len(rows) > 0 {
			// 已提交但客户端没有收到回执时只返回原操作结果，即使跨日或已取消也不重新启动。
			b := rows[0]
			if b.Anchor != cmd.Anchor || b.Kind != cmd.Kind || b.Total != cmd.Total {
				return errors.New("操作号与原范围不符")
			}
			return tx.Commit()
		}
		b, err := domain.NewReportBatch(cmd.ID, cmd.Anchor, cmd.Kind, cmd.Total, cmd.Priority, now)
		if err != nil {
			return err
		}
		var count int
		if err = tx.QueryRow(`SELECT count(*) FROM practice_report_jobs WHERE owner=? AND json_extract(body,'$.state') NOT IN ('done','cancelled')`, owner).Scan(&count); err != nil {
			return err
		}
		if count >= 8 {
			return errors.New("请先处理队列中的任务")
		}
		body, err := json.Marshal(b)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO practice_report_jobs(id,owner,body) VALUES(?,?,?)", b.ID, owner, string(body)); err != nil {
			return err
		}
	} else {
		if len(rows) != 1 {
			return errors.New("任务不可用")
		}
		b := rows[0]
		if err = b.Change(cmd.Action, cmd.Control, cmd.Priority); err != nil {
			return err
		}
		if err = u.storeBatch(b); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// processBatch 接收模块生命周期 ctx、候选任务 b 和服务时间 now，返回是否新增报告及事务错误。控制动作先提交时，候选失效并停止当前分段。
func (s *Store) processBatch(ctx context.Context, b domain.ReportBatch, now time.Time) (bool, error) {
	// 写事务回调接收仓储 u，返回新增标记和错误。选择与写入之间其他请求可能已获锁，必须比对完整进度及控制版本。
	return localWrite(s, func(u *Store) (bool, error) {
		if err := u.lockBatch(); err != nil {
			return false, err
		}
		rows, err := reportRows[domain.ReportBatch](u, "SELECT body FROM practice_report_jobs WHERE id=?", b.ID)
		if err != nil || len(rows) != 1 || rows[0] != b {
			return false, err
		}
		saved, err := application.ProcessPeriod(u, &b, now)
		if err != nil {
			return false, err
		}
		if err = ctx.Err(); err != nil {
			return false, err
		}
		return saved, u.storeBatch(b)
	})
}

// nextBatch 无参数，返回最高优先级队首、存在标记和读取错误。运行态记录本身就是重启检查点，未提交的分段只会重新做本地计算。
func (s *Store) nextBatch() (domain.ReportBatch, bool, error) {
	rows, err := reportRows[domain.ReportBatch](s, `SELECT body FROM practice_report_jobs
 WHERE json_extract(body,'$.state') IN ('queued','running') ORDER BY json_extract(body,'$.priority') DESC,rowid LIMIT 1`)
	if err != nil || len(rows) == 0 {
		return domain.ReportBatch{}, false, err
	}
	return rows[0], true, nil
}

// failBatch 接收失败前的完整检查点 b，返回更新错误。原事务已经回滚，条件写入不能覆盖刚刚提交的暂停、取消或成功检查点。
func (s *Store) failBatch(b domain.ReportBatch) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = s.db().Exec(`UPDATE practice_report_jobs SET body=json_set(body,'$.state','failed','$.reason','本期未保存，请检查同步是否完整及本机存储后重试') WHERE id=? AND body=?`, b.ID, string(raw))
	return err
}
