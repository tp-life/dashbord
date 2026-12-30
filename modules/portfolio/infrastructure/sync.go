// 账本同步适配器按不可变批次去重。跨设备编辑会形成两个可核对的分支，禁止最后写入者覆盖。
package infrastructure

import (
	"context"
	"dashbord/modules/portfolio/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"slices"
)

// archiveKey 标记宿主已经预检并冻结的单次归档，不改变常规同步授权。
type archiveKey struct{ owner *Store }

// Module 无参数，返回固定同步目录键，无错误。
func (s *Store) Module() string { return "portfolio" }

// permitted 无参数，返回当前设备是否仍授权同步，缺失策略端口时拒绝。
func (s *Store) permitted() bool { return s.AllowSync != nil && s.AllowSync() }

// record 输入不可变批次，返回内核规范化载荷及哈希，不携带设备授权和运行态字段。
func record(b domain.Batch) syncer.ChangeRecord {
	raw, hash := syncer.MarshalAndHash(b)
	return syncer.ChangeRecord{EntityType: "batch", EntityID: b.ID, Payload: raw, Hash: hash}
}

// rows 输入请求上下文，返回一致的按键排序快照或登记、解密、版本缺失错误。
func (s *Store) rows(ctx context.Context) ([]syncer.ChangeRecord, error) {
	if err := s.Flush(); err != nil {
		return nil, err
	}
	j, _, err := s.Read(ctx)
	if err != nil {
		return nil, err
	}
	if err = j.CheckGraph(); err != nil {
		return nil, err
	}
	ids := []string{}
	for id := range j {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]syncer.ChangeRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, record(j[id]))
	}
	return out, nil
}

// IncludeInDeviceBackupV1 接收 ctx（备份请求上下文），返回本机独立的整机备份许可或查询错误。
// 只读单行，不需要写锁或跨请求事务。宿主交付前会再次核对，普通同步授权不能替代备份选择。
func (s *Store) IncludeInDeviceBackupV1(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return s.Backup()
}

// PrepareDeviceArchive 输入宿主请求、导出选项和用途，返回附带冻结批次的上下文。关闭备份时跳过模块，恢复保护只能用于本机密文。
func (s *Store) PrepareDeviceArchive(ctx context.Context, _ syncer.ExportOpts, purpose string) (context.Context, error) {
	var rows []syncer.ChangeRecord
	switch purpose {
	case "full_backup":
		on, err := s.Backup()
		if err != nil {
			return ctx, err
		}
		if !on {
			return context.WithValue(ctx, archiveKey{s}, rows), nil
		}
	case "pre_restore_guard":
	case "module_snapshot":
		if !s.permitted() {
			return ctx, errors.New("资产同步未授权")
		}
	default:
		return ctx, errors.New("未知账本导出用途")
	}
	rows, err := s.rows(ctx)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, archiveKey{s}, rows), nil
}

// ExportAll 输入请求和内核选项，返回获授权的快照。未授权返回错误，防止空快照覆盖完整数据或被当作全部删除。
func (s *Store) ExportAll(ctx context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if frozen, ok := ctx.Value(archiveKey{s}).([]syncer.ChangeRecord); ok {
		if frozen == nil {
			return nil, errors.New("本机未选择资产备份")
		}
		return frozen, nil
	}
	if !s.permitted() {
		return nil, errors.New("未开启资产同步")
	}
	return s.rows(ctx)
}

// ExportEntity 输入请求、类型、标识和选项，返回单个批次或权限、解密错误，未知键返回空值。
func (s *Store) ExportEntity(ctx context.Context, typ, id string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if !s.permitted() || typ != "batch" {
		return nil, errors.New("账本导出未授权")
	}
	var sealed string
	err := s.WB.DB().QueryRowContext(ctx, "SELECT sealed FROM portfolio_batches WHERE id=?", id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := s.decode(id, sealed)
	if err != nil {
		return nil, err
	}
	r := record(b)
	return &r, nil
}

// unpack 输入版本化同步记录，返回身份与摘要符合的凭证批次。冲销必须新增审计记录，拒绝直接删除。
func unpack(r syncer.ChangeRecord) (domain.Batch, error) {
	var b domain.Batch
	if r.Deleted || r.EntityType != "batch" || uuid.Validate(r.EntityID) != nil || json.Unmarshal(r.Payload, &b) != nil || b.ID != r.EntityID || b.Actor == "" || b.At.IsZero() || record(b).Hash != r.Hash {
		return b, errors.New("不完整的账本批次或摘要不匹配")
	}
	return b, nil
}

// ApplyRemote 输入请求、远端批次、共同基线和选项，返回是否新增及刷新标志。实体永不原地修改，脏版本即使时钟较小也保留。
func (s *Store) ApplyRemote(ctx context.Context, r syncer.ChangeRecord, _ *store.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var result syncer.ApplyResult
	if !s.permitted() {
		return result, errors.New("未授权资产合入")
	}
	b, err := unpack(r)
	if err != nil {
		return result, err
	}
	sealed, err := s.encode(b)
	if err != nil {
		return result, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.WB.DB().BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("INSERT INTO portfolio_batches(id,sealed) VALUES(?,?) ON CONFLICT(id) DO NOTHING", b.ID, sealed)
	if err != nil {
		return result, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return result, err
	}
	if n == 0 {
		var old string
		if err = tx.QueryRow("SELECT sealed FROM portfolio_batches WHERE id=?", b.ID).Scan(&old); err != nil {
			return result, err
		}
		existing, err := s.decode(b.ID, old)
		if err != nil || record(existing).Hash != r.Hash {
			return result, errors.New("同一批次出现不同内容，停止合入")
		}
	} else if _, err = tx.Exec("UPDATE portfolio_state SET revision=revision+1"); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	return syncer.ApplyResult{Applied: n > 0, NotifyChange: n > 0, NewHash: r.Hash, NewHLC: r.HLC}, nil
}

// RestoreSnapshot 输入显式选择恢复的记录及设备选项，返回恢复数量与错误。先完整验证所有可选分支，再在短事务中整体替换，保留本机许可。
func (s *Store) RestoreSnapshot(ctx context.Context, rs []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var result syncer.RestoreResult
	s.mu.Lock()
	defer s.mu.Unlock()
	j := domain.Journal{}
	sealed := map[string]string{}
	for _, r := range rs {
		b, err := unpack(r)
		if err != nil {
			return result, err
		}
		if _, ok := j[b.ID]; ok {
			return result, errors.New("快照内批次重复")
		}
		j[b.ID] = b
		if sealed[b.ID], err = s.encode(b); err != nil {
			return result, err
		}
	}
	if err := j.CheckGraph(); err != nil {
		return result, err
	}
	for _, id := range j.Heads() {
		l, err := j.Project(id)
		if err != nil {
			return result, err
		}
		if _, err = l.Replay(""); err != nil {
			return result, err
		}
	}
	tx, err := s.WB.DB().BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM portfolio_batches"); err != nil {
		return result, err
	}
	for id, v := range sealed {
		if _, err = tx.Exec("INSERT INTO portfolio_batches(id,sealed) VALUES(?,?)", id, v); err != nil {
			return result, err
		}
	}
	if _, err = tx.Exec("UPDATE portfolio_state SET revision=revision+1"); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	result.Restored = len(j)
	return result, nil
}
