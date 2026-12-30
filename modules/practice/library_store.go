// 内容库使用学习模块的事务和同步通道。敏感类别及其学习过程受本机面试授权控制，授权关闭时不得因导出缺项推断删除。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"io"
)

const libraryEntity = "library_record"

// LibraryRows 接收可选操作编号，返回可见工作区记录或数据库错误。读取时使用调用者的事务快照，不另加锁。
func (s *Store) LibraryRows(id string) ([]domain.LibraryEvent, error) {
	if id != "" {
		return reportRows[domain.LibraryEvent](s, "SELECT body FROM practice_library WHERE id=?", id)
	}
	return reportRows[domain.LibraryEvent](s, "SELECT body FROM practice_library ORDER BY id")
}

// decodeLibrary 接收同步记录，返回通过白名单和摘要检查的事件或解码错误。归档是新的版本操作，不支持物理删除。
func decodeLibrary(r syncer.ChangeRecord) (domain.LibraryEvent, error) {
	var e domain.LibraryEvent
	d := json.NewDecoder(bytes.NewReader(r.Payload))
	d.DisallowUnknownFields()
	if r.Deleted || len(r.Payload) > syncer.MaxEntityPayloadBytes || d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.ID != r.EntityID || e.Validate() != nil || makeRec(libraryEntity, e.ID, e).Hash != r.Hash {
		return e, errors.New("私有库记录不完整、版本不兼容或摘要无效")
	}
	return e, nil
}

// applyLibrary 接收单条记录，在调用方事务中插入并双向验证已到达的关联项，返回合入回执或冲突错误。
// 父子可乱序到达，唯一键阻止并发覆盖。关联核验失败时调用方回滚整个事务，此路径不触发出站。
func (s *Store) applyLibrary(r syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	e, err := decodeLibrary(r)
	if err != nil {
		return out, err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return out, err
	}
	res, err := s.db().Exec("INSERT INTO practice_library(id,parent,sensitive,body) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, e.Parent, e.Private(), string(raw))
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		prior, err := s.LibraryRows(e.ID)
		if err != nil {
			return out, err
		}
		if len(prior) != 1 || makeRec(libraryEntity, e.ID, prior[0]).Hash != r.Hash {
			return out, errors.New("同号内容库记录不一致")
		}
	} else {
		if e.Parent != "" {
			parents, err := s.LibraryRows(e.Parent)
			if err != nil {
				return out, err
			}
			if len(parents) > 0 {
				if err = e.CheckParent(parents[0]); err != nil {
					return out, err
				}
			}
		}
		children, err := reportRows[domain.LibraryEvent](s, "SELECT body FROM practice_library WHERE parent=?", e.ID)
		if err != nil {
			return out, err
		}
		for _, child := range children {
			if err = child.CheckParent(e); err != nil {
				return out, err
			}
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: r.Hash, NewHLC: r.HLC, NotifyChange: n > 0}, nil
}

// AppendLibrary 接收本人确认的版本、开练或作答，返回保存错误。同步意图与业务记录同事务提交，只登记新增操作。
func (s *Store) AppendLibrary(e domain.LibraryEvent) error {
	if s.tx == nil {
		return errors.New("内容库写入需要事务")
	}
	out, err := s.applyLibrary(makeRec(libraryEntity, e.ID, e))
	if err != nil {
		return err
	}
	if out.NotifyChange {
		s.recordSyncChange(libraryEntity, e.ID, false)
	}
	return s.intentErr
}
