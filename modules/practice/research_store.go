// 源码研究持久化仅保存学习者确认的任务、学习记录与可见性事件。工作区、索引、仓库原件与即时查询结果不入库。
package practice

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"dashbord/modules/practice/domain"
	"github.com/tp-life/workbench/syncer"
)

const researchEntity = "source_study"

// ResearchRows 接收可选任务号和操作号，返回当前事务内的事件或读取错误。独立查询使用单条语句取得一致快照，无需加写锁。
func (s *Store) ResearchRows(root, id string) ([]domain.ResearchEvent, error) {
	if id != "" {
		return reportRows[domain.ResearchEvent](s, "SELECT body FROM practice_research WHERE id=?", id)
	}
	if root != "" {
		return reportRows[domain.ResearchEvent](s, "SELECT body FROM practice_research WHERE root=? ORDER BY id", root)
	}
	return reportRows[domain.ResearchEvent](s, "SELECT body FROM practice_research ORDER BY id")
}

// decodeResearch 接收同步或备份记录，返回规范化的不可变事件或格式错误。未知字段、硬删除与同号替换均不支持。
func decodeResearch(r syncer.ChangeRecord) (domain.ResearchEvent, error) {
	var e domain.ResearchEvent
	d := json.NewDecoder(bytes.NewReader(r.Payload))
	d.DisallowUnknownFields()
	if r.Deleted || r.EntityType != researchEntity || len(r.Payload) > syncer.MaxEntityPayloadBytes || d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.ID != r.EntityID || e.Validate() != nil || makeRec(researchEntity, e.ID, e).Hash != r.Hash {
		return e, errors.New("研究记录标识、结构或摘要不正确")
	}
	return e, nil
}

// applyResearch 接收本机或远端的规范事件，返回写入结果或错误。事务中允许子项先到，不允许操作号被当成其他任务的根。
// 同步调用不写出站记录，不访问源码。失效的仓库与目标引用不会妨碍记录恢复。
func (s *Store) applyResearch(r syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	e, err := decodeResearch(r)
	if err != nil {
		return out, err
	}
	if e.Task == nil {
		var conflict bool
		err = s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_research WHERE (id=? AND root<>id) OR root=?)", e.Root, e.ID).Scan(&conflict)
		if err != nil {
			return out, err
		}
		if conflict {
			return out, errors.New("研究事件与所属任务不一致")
		}
	}
	body, _ := json.Marshal(e)
	res, err := s.db().Exec("INSERT INTO practice_research(id,root,body) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, e.Root, string(body))
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		old, err := s.ResearchRows("", e.ID)
		if err != nil {
			return out, err
		}
		if len(old) != 1 || makeRec(researchEntity, e.ID, old[0]).Hash != r.Hash {
			return out, errors.New("同号研究事件内容冲突")
		}
	}
	return syncer.ApplyResult{Applied: true, NewHLC: r.HLC, NewHash: r.Hash, NotifyChange: n > 0}, nil
}

// AppendResearch 接收本地确认事件，返回写入或记录出站意图时的错误。两项共享写事务，不能单独提交。
func (s *Store) AppendResearch(e domain.ResearchEvent) error {
	if s.tx == nil {
		return errors.New("研究操作需要写事务")
	}
	out, err := s.applyResearch(makeRec(researchEntity, e.ID, e))
	if err != nil {
		return err
	}
	if out.NotifyChange {
		s.recordSyncChange(researchEntity, e.ID, false)
	}
	return s.intentErr
}
