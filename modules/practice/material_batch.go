// 资料包保护点使用学习模块已有的同步、备份和事务意图机制。只传本批操作号，原始文件、导出授权及预览不入库。
package practice

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// MaterialBatches 接收批次号或空串，返回单条或全部保护点与错误。查询复用当前事务快照，按稳定编号排列，不依赖本机导入时间。
func (s *Store) MaterialBatches(id string) ([]domain.MaterialBatch, error) {
	if id == "" {
		return reportRows[domain.MaterialBatch](s, "SELECT body FROM practice_material_batches ORDER BY id")
	}
	return reportRows[domain.MaterialBatch](s, "SELECT body FROM practice_material_batches WHERE id=?", id)
}

// decodeMaterialBatch 接收同步或备份记录，返回核对后的保护点或错误。只允许有序的资料操作号，拒绝附件和删除指令。
func decodeMaterialBatch(rec syncer.ChangeRecord) (domain.MaterialBatch, error) {
	var b domain.MaterialBatch
	dec := json.NewDecoder(bytes.NewReader(rec.Payload))
	dec.DisallowUnknownFields()
	if rec.Deleted || len(rec.Payload) > 16384 || dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF || b.ID != rec.EntityID || b.Validate() != nil || makeRec("material_batch", b.ID, b).Hash != rec.Hash {
		return b, errors.New("资料导入保护点无效")
	}
	for _, op := range b.Operations {
		if id, err := uuid.Parse(op); err != nil || id == uuid.Nil || id.String() != op {
			return b, errors.New("资料保护点的修订编号无效")
		}
	}
	return b, nil
}

// applyMaterialBatch 接收已确定用途的同步记录，返回事务写入结果和错误。先到的保护点允许暂时缺项，不产生出站意图。
// 主键约束负责并发防重，内容由校验后的批次号唯一确定，禁止覆盖已有保护点。
func (s *Store) applyMaterialBatch(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	b, err := decodeMaterialBatch(rec)
	if err != nil {
		return zero, err
	}
	body, err := json.Marshal(b)
	if err != nil {
		return zero, err
	}
	res, err := s.db().Exec("INSERT INTO practice_material_batches(id,body) VALUES(?,?) ON CONFLICT(id) DO NOTHING", b.ID, string(body))
	if err != nil {
		return zero, err
	}
	n, err := res.RowsAffected()
	return syncer.ApplyResult{Applied: true, NotifyChange: n > 0, NewHash: rec.Hash, NewHLC: rec.HLC}, err
}

// AppendMaterialBatch 接收确认后的批次，返回存储或同步登记错误。与所有新增和合并修订共用事务，不允许在单独连接提前提交。
func (s *Store) AppendMaterialBatch(b domain.MaterialBatch) error {
	if s.tx == nil {
		return errors.New("导入缺少事务")
	}
	res, err := s.applyMaterialBatch(makeRec("material_batch", b.ID, b))
	if err != nil {
		return err
	}
	if res.NotifyChange {
		s.recordSyncChange("material_batch", b.ID, false)
	}
	return s.intentErr
}
