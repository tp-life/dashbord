// 学科模板的持久化与同步适配器。模板、标签和收藏随学习模块同步，页面筛选与未保存的配置仅在设备内存中存在。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"io"
)

const subjectEntity = "subject_edition"

// SubjectRows 接收可选版本号，返回单条或全部模板及查询错误。目录读取复用快照，单条查询不需要另加写锁。
func (s *Store) SubjectRows(id string) ([]domain.SubjectEdition, error) {
	if id != "" {
		return reportRows[domain.SubjectEdition](s, "SELECT body FROM practice_subject WHERE id=?", id)
	}
	return reportRows[domain.SubjectEdition](s, "SELECT body FROM practice_subject ORDER BY id")
}

// decodeSubject 接收同步或恢复记录，返回经过严格结构和摘要校验的修订。拒绝未知字段、物理删除和替换实体号。
func decodeSubject(rec syncer.ChangeRecord) (domain.SubjectEdition, error) {
	var e domain.SubjectEdition
	d := json.NewDecoder(bytes.NewReader(rec.Payload))
	d.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.ID != rec.EntityID || e.Validate() != nil || makeRec(subjectEntity, e.ID, e).Hash != rec.Hash {
		return e, errors.New("模板记录损坏、过大或版本不兼容")
	}
	return e, nil
}

// applySubject 接收不可变记录，在调用方事务中登记版本，返回合入结果或错误。父子允许乱序到达，任一端补齐时都核对归属。
// 不使用覆盖更新，相同编号下不同内容必须保留本机版本并报告冲突。此方法本身不产生出站操作。
func (s *Store) applySubject(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	e, err := decodeSubject(rec)
	if err != nil {
		return out, err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return out, err
	}
	res, err := s.db().Exec("INSERT INTO practice_subject(id,parent,body) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, e.Parent, string(raw))
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		rows, err := s.SubjectRows(e.ID)
		if err != nil {
			return out, err
		}
		if len(rows) != 1 || makeRec(subjectEntity, e.ID, rows[0]).Hash != rec.Hash {
			return out, errors.New("同号学科模板内容冲突")
		}
	} else {
		if e.Parent != "" {
			parents, err := s.SubjectRows(e.Parent)
			if err != nil {
				return out, err
			}
			if len(parents) > 0 {
				if err = e.CheckParent(parents[0]); err != nil {
					return out, err
				}
			}
		}
		children, err := reportRows[domain.SubjectEdition](s, "SELECT body FROM practice_subject WHERE parent=?", e.ID)
		if err != nil {
			return out, err
		}
		for _, child := range children {
			if err = child.CheckParent(e); err != nil {
				return out, err
			}
		}
	}
	return syncer.ApplyResult{Applied: true, NewHLC: rec.HLC, NewHash: rec.Hash, NotifyChange: n > 0}, nil
}

// AppendSubject 接收本地已核对的修订，返回事务写入或出站错误。归档、恢复、收藏、修改和复制均经过本入口。
func (s *Store) AppendSubject(e domain.SubjectEdition) error {
	if s.tx == nil {
		return errors.New("学科模板保存需要事务")
	}
	out, err := s.applySubject(makeRec(subjectEntity, e.ID, e))
	if err != nil {
		return err
	}
	if out.NotifyChange {
		s.recordSyncChange(subjectEntity, e.ID, false)
	}
	return s.intentErr
}
