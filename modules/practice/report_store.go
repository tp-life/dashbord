// 报告仓储只写入已确认或按周期生成的正式报告。可重建的预览、临时导出和发送许可均不写入同步实体。
package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

// reportEntity 接收同步类型，返回是否为本模块报告记录，无异常。
func reportEntity(kind string) bool { return kind == "report" || kind == "report_edit" }

// reportRows 接收当前事务仓储、固定查询及参数，返回反序列化后的同类记录或读库错误。单游标用毕即关，避免占用下一次查询连接。
func reportRows[T any](s *Store, q string, args ...any) ([]T, error) {
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var data string
		var v T
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// reportRecords 接收可选实体类型和编号，返回同一规范编码的全量或单条同步记录。损坏的历史中止导出，不让同步误认删除。
func (s *Store) reportRecords(kind, id string) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	suffix := " ORDER BY id"
	var args []any
	if kind != "" {
		if id == "" {
			return nil, errors.New("缺少报告标识")
		}
		suffix = " WHERE id=?"
		args = append(args, id)
	}
	if kind == "" || kind == "report" {
		rows, err := reportRows[domain.StudyReport](s, "SELECT body FROM practice_reports"+suffix, args...)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			if err = v.Validate(); err != nil {
				return nil, err
			}
			out = append(out, makeRec("report", v.ID, v))
		}
	}
	if kind == "" || kind == "report_edit" {
		rows, err := reportRows[domain.ReportEdit](s, "SELECT body FROM practice_report_edits"+suffix, args...)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			if err = v.Validate(); err != nil {
				return nil, err
			}
			out = append(out, makeRec("report_edit", v.ID, v))
		}
	}
	return out, nil
}

// decodeReport 接收传输记录，返回报告或操作（二选一）和验证错误。先核对内容编号再核对规范摘要，拒绝额外字段或物理删除。
func decodeReport(rec syncer.ChangeRecord) (domain.StudyReport, domain.ReportEdit, error) {
	var report domain.StudyReport
	var edit domain.ReportEdit
	if !rec.Deleted && len(rec.Payload) <= syncer.MaxEntityPayloadBytes {
		switch rec.EntityType {
		case "report":
			if json.Unmarshal(rec.Payload, &report) == nil && report.Validate() == nil && report.ID == rec.EntityID && makeRec("report", report.ID, report).Hash == rec.Hash {
				return report, edit, nil
			}
		case "report_edit":
			if json.Unmarshal(rec.Payload, &edit) == nil && edit.Validate() == nil && edit.ID == rec.EntityID && makeRec("report_edit", edit.ID, edit).Hash == rec.Hash {
				return report, edit, nil
			}
		}
	}
	return report, edit, errors.New("报告或操作的标识、内容或摘要无效")
}

// applyReport 接收已生成或远端合入的记录，返回写入回执和错误。调用方持有事务，按内容编号去重，绝不按远端时钟覆盖离线数据。
func (s *Store) applyReport(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	r, e, err := decodeReport(rec)
	if err != nil {
		return zero, err
	}
	old, err := s.reportRecords(rec.EntityType, rec.EntityID)
	if err != nil {
		return zero, err
	}
	if len(old) > 0 && old[0].Hash != rec.Hash {
		return zero, errors.New("同号报告的内容不一致")
	}
	if len(old) == 0 {
		if rec.EntityType == "report" {
			_, err = s.db().Exec("INSERT INTO practice_reports(id,kind,day,zone,through,title,body) VALUES(?,?,?,?,?,?,?)", r.ID, r.Scope.Kind, r.Scope.Day.Date, r.Scope.Day.Zone, r.Through, r.Title, string(rec.Payload))
		} else {
			_, err = s.db().Exec("INSERT INTO practice_report_edits(id,report_id,field,body) VALUES(?,?,?,?)", e.ID, e.Report, e.Field, string(rec.Payload))
		}
		if err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: len(old) == 0}, nil
}

// persistReport 接收规范记录，返回本次是否新增和写入错误。只供本地写事务使用，同一编号同时登记同步意图，重试不重复广播。
func (s *Store) persistReport(rec syncer.ChangeRecord) (bool, error) {
	if s.tx == nil {
		return false, errors.New("保存报告需要事务")
	}
	result, err := s.applyReport(rec)
	if err != nil {
		return false, err
	}
	if result.NotifyChange {
		s.recordSyncChange(rec.EntityType, rec.EntityID, false)
	}
	return result.NotifyChange, s.intentErr
}

// reportField 接收报告编号与属性，返回所有未被覆盖的编辑及查询错误。读取与后续修改共用事务，防止丢失并发批注。
func (s *Store) reportField(id, field string) (domain.ReportField, error) {
	edits, err := reportRows[domain.ReportEdit](s, "SELECT body FROM practice_report_edits WHERE report_id=? AND field=?", id, field)
	if err != nil {
		return domain.ReportField{}, err
	}
	return domain.ReplayReportField(edits)
}

// CheckTutorReport 接收报告编号与所见可见性版本 ref（domain.ReportLink），返回不可见、版本过期或查询错误。
// 在同一次只读事务中确认不可变正文仍存在且可见性未变。不锁住后续网络调用，也不读取用户批注。
func (s *Store) CheckTutorReport(ref domain.ReportLink) error {
	tx, err := s.wb.DB().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	reader := &Store{wb: s.wb, tx: tx}
	if _, err = reader.storedReport(ref.ID, true); err != nil {
		return err
	}
	field, err := reader.reportField(ref.ID, "visibility")
	if err != nil || field.Trashed() || field.Link(ref.ID) != ref {
		return errors.New("报告已回收或状态有变化，请重新打开存档后追问")
	}
	return nil
}

// storedReport 接收稳定编号和是否允许读取回收站，返回历史快照或缺失、回收状态错误。当前事务同时核对可见性，不复用过期页面权限。
func (s *Store) storedReport(id string, allowTrash bool) (domain.StudyReport, error) {
	var zero domain.StudyReport
	rows, err := reportRows[domain.StudyReport](s, "SELECT body FROM practice_reports WHERE id=?", id)
	if err != nil {
		return zero, err
	}
	if len(rows) != 1 || rows[0].ID != id || rows[0].Validate() != nil {
		return zero, errors.New("报告不可用，请核对同步进度")
	}
	if !allowTrash {
		v, err := s.reportField(id, "visibility")
		if err != nil {
			return zero, err
		}
		if v.Trashed() {
			return zero, errors.New("报告已回收或尚未同步完整")
		}
	}
	return rows[0], nil
}

// editReport 接收用户操作及服务端时间，返回是否新增和业务错误。批注和回收分别比较各自版本，频率以服务端当地日期作为生效日。
func (s *Store) editReport(edit domain.ReportEdit, now time.Time) (bool, error) {
	if edit.Field == "schedule" {
		if edit.Since == nil {
			return false, errors.New("请选择报告时区")
		}
		loc, err := time.LoadLocation(edit.Since.Zone)
		if err != nil {
			return false, errors.New("报告时区无效")
		}
		edit.Since.Date = now.In(loc).Format(time.DateOnly)
	} else if _, err := s.storedReport(edit.Report, edit.Field == "visibility"); err != nil {
		return false, err
	}
	e, err := domain.NewReportEdit(edit)
	if err != nil {
		return false, err
	}
	p, err := s.reportField(e.Report, e.Field)
	if err != nil {
		return false, err
	}
	if slices.Contains(p.Heads, e.ID) {
		return false, nil
	}
	if p.Incomplete || !slices.Equal(p.Heads, e.Parents) {
		return false, errors.New("另一台设备已修改报告，请刷新后核对")
	}
	return s.persistReport(makeRec("report_edit", e.ID, e))
}

// reportInput 接收报告日，返回同一数据库快照下的自有学习事实或读取错误。复用已过滤面试卡的训练索引，不读取笔记、代码仓库或其他模块存储。
func (s *Store) reportInput(day domain.Day) (domain.ReportInput, error) {
	var in domain.ReportInput
	events, err := s.StudyHistory()
	if err != nil {
		return in, err
	}
	if in.Sessions, err = domain.ReportSessions(day, events); err != nil {
		return in, err
	}
	if in.Goals, err = s.StudyGoals(); err != nil {
		return in, err
	}
	if in.Drills, err = s.DrillBoard(); err != nil {
		return in, err
	}
	if in.Drills.Incomplete {
		return in, errors.New("训练会话尚未同步完整，请稍后生成报告")
	}
	if in.Facts, _, err = s.trainingSources(false, &in.Drills); err != nil {
		return in, err
	}
	in.Evidence, err = s.EvidenceHistory("")
	return in, err
}
