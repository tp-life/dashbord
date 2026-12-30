// 编程实验室的 SQLite 与同步适配器。每次保存只追加一个独立版本，远端重放不触发本机出站。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"io"
)

// LabRows 接收项目号和版本号，返回当前事务内的历史或查询错误。空条件用于同步全量导出；独立读不加锁。
func (s *Store) LabRows(project, id string) ([]domain.LabRevision, error) {
	if id != "" {
		return reportRows[domain.LabRevision](s, "SELECT body FROM practice_lab WHERE id=?", id)
	}
	if project != "" {
		return reportRows[domain.LabRevision](s, "SELECT body FROM practice_lab WHERE project=? ORDER BY seq DESC,id", project)
	}
	return reportRows[domain.LabRevision](s, "SELECT body FROM practice_lab ORDER BY id")
}

// decodeLab 接收远端消息或备份条目，返回已验证的实验修订或错误。严格拒绝未知字段、替换键、硬删除及超限数据。
func decodeLab(rec syncer.ChangeRecord) (domain.LabRevision, error) {
	var v domain.LabRevision
	decoder := json.NewDecoder(bytes.NewReader(rec.Payload))
	decoder.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || decoder.Decode(&v) != nil || decoder.Decode(new(any)) != io.EOF || v.ID != rec.EntityID || v.Validate() != nil || makeRec("lab_revision", v.ID, v).Hash != rec.Hash {
		return v, errors.New("实验修订格式或摘要不正确")
	}
	return v, nil
}

// applyLab 接收本机规范消息或远端记录，返回合入结果或存储错误。在调用方事务内核对同号内容和父项，失败整体回滚，不登记出站。
func (s *Store) applyLab(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	v, err := decodeLab(rec)
	if err != nil {
		return out, err
	}
	raw, _ := json.Marshal(v)
	result, err := s.db().Exec("INSERT INTO practice_lab(id,project,seq,body) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING", v.ID, v.Project, v.Seq, string(raw))
	if err != nil {
		return out, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		old, err := s.LabRows("", v.ID)
		if err != nil {
			return out, err
		}
		if len(old) != 1 || makeRec("lab_revision", v.ID, old[0]).Hash != rec.Hash {
			return out, errors.New("同号实验修订内容不一致")
		}
	} else {
		// 父项可先到也可后到。只汇总此次受影响的子项。父项到齐时核对最大深度，避免错误序号污染整个项目。
		var conflict bool
		err = s.db().QueryRow(`SELECT EXISTS(
    SELECT 1 FROM practice_lab child JOIN json_each(child.body,'$.parents') edge
    LEFT JOIN practice_lab parent ON parent.id=edge.value
    WHERE child.id=? OR EXISTS (SELECT 1 FROM json_each(child.body,'$.parents') link WHERE link.value=?)
    GROUP BY child.id
    HAVING sum(parent.project<>child.project OR parent.seq>=child.seq OR
         (parent.id IS NOT NULL AND (json_type(parent.body,'$.work') IS NULL)<>(json_type(child.body,'$.work') IS NULL)))>0
       OR (count(parent.id)=count(*) AND max(parent.seq)+1<>child.seq))`, v.ID, v.ID).Scan(&conflict)
		if err != nil {
			return out, err
		}
		if conflict {
			return out, errors.New("实验修订与已知父项不一致")
		}
	}
	return syncer.ApplyResult{Applied: true, NewHLC: rec.HLC, NewHash: rec.Hash, NotifyChange: n > 0}, nil
}

// AppendLab 接收已确认版本，返回事务错误。写入与同号同步意图必须全部成功，不依赖进程内锁。
func (s *Store) AppendLab(v domain.LabRevision) error {
	if s.tx == nil {
		return errors.New("实验保存需要写事务")
	}
	out, err := s.applyLab(makeRec("lab_revision", v.ID, v))
	if err != nil {
		return err
	}
	if out.NotifyChange {
		s.recordSyncChange("lab_revision", v.ID, false)
	}
	return s.intentErr
}
