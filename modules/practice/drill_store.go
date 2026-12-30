// 通用训练事件持久化。只读投影可以随时重建，跨设备只交换原始事件。
package practice

import (
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// DrillBoard 无参数，返回当前事务可见的训练会话，损坏记录或读取失败返回错误。
func (s *Store) DrillBoard() (domain.DrillBoard, error) {
	rows, err := s.DrillHistory()
	if err != nil {
		return domain.DrillBoard{}, err
	}
	return domain.ReplayDrills(rows)
}

// FindDrill 接收稳定操作号 id，返回单条训练或空。数据库错误和损坏的正文显式上报，单行查询无需写锁。
func (s *Store) FindDrill(id string) (*domain.DrillEvent, error) {
	var body string
	err := s.db().QueryRow("SELECT body FROM practice_drills WHERE id=?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e domain.DrillEvent
	if err = json.Unmarshal([]byte(body), &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// DrillHistory 无参数，返回一致快照内的全部事件和读取错误。按修订次序读取，无须额外行锁。
func (s *Store) DrillHistory() ([]domain.DrillEvent, error) {
	rows, err := s.db().Query("SELECT body FROM practice_drills ORDER BY seq,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DrillEvent{}
	for rows.Next() {
		var raw string
		var e domain.DrillEvent
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// insertDrill 接收独立记录 e，返回格式、大小或唯一约束错误。调用方持有事务，远端与本地共用此写入步骤。
func (s *Store) insertDrill(e domain.DrillEvent) error {
	if uuid.Validate(e.ID) != nil || e.Base != "" && uuid.Validate(e.Base) != nil {
		return errors.New("训练操作标识不正确")
	}
	// 内置版本号与题目内容成对保留。远端不能抢占内置题编号或改写已发布的参考答案。
	for _, seed := range domain.DrillSeeds() {
		if e.Base == seed.ID || e.ID == seed.ID && makeRec(seed.Entity(), seed.ID, seed).Hash != makeRec(e.Entity(), e.ID, e).Hash {
			return errors.New("内置题版本与内容不匹配")
		}
	}
	if err := e.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(raw) > syncer.MaxEntityPayloadBytes {
		return errors.New("训练记录过大")
	}
	_, err = s.db().Exec("INSERT INTO practice_drills(id,seq,body) VALUES(?,?,?)", e.ID, e.Seq, string(raw))
	return err
}

// AppendDrill 接收已核对版本的本地记录 e，返回写入错误。出站登记失败由工作单元负责整体回滚。
func (s *Store) AppendDrill(e domain.DrillEvent) error {
	if s.tx == nil {
		return errors.New("缺少训练写入事务")
	}
	if err := s.insertDrill(e); err != nil {
		return err
	}
	s.recordSyncChange(e.Entity(), e.ID, false)
	return s.intentErr
}

// applyDrill 接收远端不可变记录 rec，返回合入结果或摘要、身份和写入错误。允许乱序，不发出新的出站意图。
func (s *Store) applyDrill(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	var e domain.DrillEvent
	if rec.Deleted || json.Unmarshal(rec.Payload, &e) != nil || e.ID != rec.EntityID || e.Entity() != rec.EntityType {
		return zero, errors.New("训练必须按操作号追加，请检查类型与标识")
	}
	h, err := syncer.CanonicalHash(e)
	if err != nil || h != rec.Hash {
		return zero, errors.New("不支持的训练内容，请核对客户端版本")
	}
	old, err := s.FindDrill(e.ID)
	if err != nil {
		return zero, err
	}
	if old != nil {
		if makeRec(old.Entity(), old.ID, old).Hash != h {
			return zero, errors.New("同号训练包含不同内容")
		}
	} else if err = s.insertDrill(e); err != nil {
		return zero, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: rec.HLC, NotifyChange: old == nil}, nil
}

// readingReferences 接收训练快照 board，返回按题目版本索引的书目提示，读取失败时降级为引用不可用。
// 调用方已开启只读事务，不另加写锁。按资料号去重后用单个参数批量查询，不扫描无关资料，也不随题量增加 SQL 参数数目。
func (s *Store) readingReferences(board domain.DrillBoard) map[string]domain.ReadingReference {
	sources := board.ReadingSources()
	if len(sources) == 0 {
		return nil
	}
	byID := map[string]*domain.MaterialState{}
	var ids []string
	for _, src := range sources {
		if _, ok := byID[src.ID]; !ok {
			byID[src.ID] = nil
			ids = append(ids, src.ID)
		}
	}
	items := s.readingMaterials(ids)
	for i := range items {
		byID[items[i].Material] = &items[i]
	}
	refs := make(map[string]domain.ReadingReference, len(sources))
	for id, src := range sources {
		refs[id] = src.Reference(byID[src.ID])
	}
	return refs
}

// readingMaterials 接收去重后的非空资料号列表 ids，在现有训练只读事务内查询，无需额外加锁。
// 返回资料投影。定位属于可选说明，读取或版本核对失败时统一返回空，不用不完整结果猜测版本。
func (s *Store) readingMaterials(ids []string) []domain.MaterialState {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil
	}
	rows, err := s.materialRows("WHERE material IN (SELECT value FROM json_each(?))", string(raw))
	if err != nil {
		return nil
	}
	items, err := domain.MaterialHistory(rows)
	if err != nil {
		return nil
	}
	return items
}
