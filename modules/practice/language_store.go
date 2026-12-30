// 语境生词与个人练习的持久化适配器。所有可携带内容归入学习同步，临时朗读、录音和识别授权不入库。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"io"
)

const languageEntity = "language_entry"

// LanguageRows 接收可选根编号和操作号，返回单次查询的一致结果或读取错误。同步全量读取沿用外层快照事务，不额外加锁。
func (s *Store) LanguageRows(root, id string) ([]domain.LanguageEntry, error) {
	if id != "" {
		return reportRows[domain.LanguageEntry](s, "SELECT body FROM practice_language WHERE id=?", id)
	}
	if root != "" {
		return reportRows[domain.LanguageEntry](s, "SELECT body FROM practice_language WHERE root=? ORDER BY id", root)
	}
	return reportRows[domain.LanguageEntry](s, "SELECT body FROM practice_language ORDER BY id")
}

// decodeLanguage 接收同步或恢复记录，返回通过结构与摘要检查的事实或错误。归档以独立操作表达，拒绝物理删除及未知字段。
func decodeLanguage(rec syncer.ChangeRecord) (domain.LanguageEntry, error) {
	var e domain.LanguageEntry
	d := json.NewDecoder(bytes.NewReader(rec.Payload))
	d.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > syncer.MaxEntityPayloadBytes || d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.ID != rec.EntityID || e.Validate() != nil || makeRec(languageEntity, e.ID, e).Hash != rec.Hash {
		return e, errors.New("生词或语言训练记录损坏")
	}
	return e, nil
}

// applyLanguage 接收本机或远端消息，在调用方事务中按操作号去重并核对已到达的两端，返回合入结果或冲突。
// 子项先到时不捏造词条。根稍后到达时必须重新验证所有等待项，失败回滚整个事务，避免对不同原句错误归因。
func (s *Store) applyLanguage(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var out syncer.ApplyResult
	e, err := decodeLanguage(rec)
	if err != nil {
		return out, err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return out, err
	}
	res, err := s.db().Exec("INSERT INTO practice_language(id,root,body) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, e.Root, string(data))
	if err != nil {
		return out, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		rows, err := s.LanguageRows("", e.ID)
		if err != nil {
			return out, err
		}
		if len(rows) != 1 || rows[0] != e {
			return out, errors.New("同号语言记录内容冲突")
		}
	} else {
		children, err := s.LanguageRows(e.ID, "")
		if err != nil {
			return out, err
		}
		for _, child := range children {
			if err := child.CheckOrigin(e); err != nil {
				return out, err
			}
		}
		if e.ID != e.Root {
			origin, err := s.LanguageRows("", e.Root)
			if err != nil {
				return out, err
			}
			if len(origin) != 0 {
				if err := e.CheckOrigin(origin[0]); err != nil {
					return out, err
				}
			}
		}
	}
	return syncer.ApplyResult{Applied: true, NewHLC: rec.HLC, NewHash: rec.Hash, NotifyChange: n > 0}, nil
}

// AppendLanguage 接收本地取词、归档或练习事实，返回写入错误。仅新记录在同一写事务登记出站，远端重放不调用此入口。
func (s *Store) AppendLanguage(e domain.LanguageEntry) error {
	if s.tx == nil {
		return errors.New("语言记录需要写事务")
	}
	out, err := s.applyLanguage(makeRec(languageEntity, e.ID, e))
	if err == nil && out.NotifyChange {
		s.recordSyncChange(languageEntity, e.ID, false)
	}
	return err
}
