// 学习日存储适配器。操作号同时是事务幂等键和同步实体键，重建查询不额外发出变更。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// StudyHistory 无参数，按因果序和操作号读取学习事件，返回记录或查询、解码错误。单游标读取避免并发插入切开历史。
func (s *Store) StudyHistory() ([]domain.StudyEvent, error) {
	return s.studyEvents("")
}

// studyEvents 接收可选会话号 session，返回有序事件或存储、解析错误。单条查询读取一致视图，复用调用方事务。
// 核对专注许可时排除其他会话与计划，避免每次发送都把所有历史笔记装入内存。
func (s *Store) studyEvents(session string) ([]domain.StudyEvent, error) {
	q := "SELECT body FROM practice_study_events"
	var args []any
	if session != "" {
		q += " WHERE id=? OR json_extract(body,'$.point.session')=?"
		args = []any{session, session}
	}
	rows, err := s.db().Query(q+" ORDER BY seq,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.StudyEvent
	for rows.Next() {
		var raw string
		var event domain.StudyEvent
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &event); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

// insertStudy 接收已校验的事件，返回编码、大小或唯一键错误。调用方持有写事务，远端合入只走这一步。
func (s *Store) insertStudy(e domain.StudyEvent) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(raw) > syncer.MaxEntityPayloadBytes {
		return application.StudyConflict("单次学习记录过大，请精简任务内容")
	}
	_, err = s.db().Exec("INSERT INTO practice_study_events(id,seq,body) VALUES(?,?,?)", e.ID, e.Seq, string(raw))
	return err
}

// AppendStudy 接收本地事件 e，在外层事务内连同出站意图一起写入，返回插入错误。意图失败由外层统一回滚。
func (s *Store) AppendStudy(e domain.StudyEvent) error {
	if err := s.insertStudy(e); err != nil {
		return err
	}
	s.recordSyncChange(e.Kind(), e.ID, false)
	return nil
}

// studyRecord 接收类型 kind 和操作号 id，返回对应同步记录，缺失返回空。按主键读取不加锁，类型冲突和损坏显式报错。
func (s *Store) studyRecord(kind, id string) (*syncer.ChangeRecord, error) {
	var raw string
	err := s.db().QueryRow("SELECT body FROM practice_study_events WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e domain.StudyEvent
	if err = json.Unmarshal([]byte(raw), &e); err != nil {
		return nil, err
	}
	if e.Kind() != kind || e.ID != id {
		return nil, errors.New("学习日实体类型与标识不匹配")
	}
	rec := makeRec(kind, id, e)
	return &rec, nil
}

// applyStudy 接收远端记录 rec，返回实际合入状态或协议、存储错误。不可变事实按键合并，禁止物理删除或同号覆盖。
func (s *Store) applyStudy(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var e domain.StudyEvent
	var zero syncer.ApplyResult
	if rec.Deleted || json.Unmarshal(rec.Payload, &e) != nil || e.ID != rec.EntityID || e.Kind() != rec.EntityType || e.Kind() != "study_day" && uuid.Validate(e.ID) != nil {
		return zero, errors.New("学习日记录类型或标识无效")
	}
	if err := e.Validate(); err != nil {
		return zero, err
	}
	h, err := syncer.CanonicalHash(e)
	if err != nil || h != rec.Hash {
		return zero, errors.New("学习日记录内容与摘要不一致")
	}
	cur, err := s.studyRecord(e.Kind(), e.ID)
	if err != nil {
		return zero, err
	}
	if cur != nil && cur.Hash != h {
		return zero, errors.New("同一学习操作存在不同内容")
	}
	if cur == nil {
		if err = s.insertStudy(e); err != nil {
			return zero, err
		}
	}
	return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: rec.HLC, NotifyChange: cur == nil}, nil
}

// StudyGoals 无参数，按目标重放有序修订，返回路线投影或查询错误。确认时复用同一事务，避免读取并发编辑前的路线。
func (s *Store) StudyGoals() ([]domain.Projection, error) {
	revisions, err := s.revisions("")
	if err != nil {
		return nil, err
	}
	var goals []domain.Projection
	for len(revisions) > 0 {
		i := 1
		for i < len(revisions) && revisions[i].GoalID == revisions[0].GoalID {
			i++
		}
		// 目录变化可能保留同一批节点和成绩。沿用编辑器的完整修订版本，防止旧报告预览在改章后被误确认。
		p, err := projectGoal(revisions[:i])
		if err != nil {
			return nil, err
		}
		if p.ID != "" {
			goals = append(goals, p)
		}
		revisions = revisions[i:]
	}
	return goals, nil
}
