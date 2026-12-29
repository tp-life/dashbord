// Package infrastructure 负责账本本机密文和版本化同步。私密内容只在授权的账本投影或内核加密通道中解封。
package infrastructure

import (
	"context"
	"dashbord/modules/portfolio/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"sync"
)

// Schema 只交给内核模块迁移执行。版本行是写入的比较条件，pending 与凭证同事务落库，远端回放永不登记本地修改。
const Schema = `CREATE TABLE portfolio_state(id INTEGER PRIMARY KEY CHECK(id=1),revision INTEGER NOT NULL,backup INTEGER NOT NULL DEFAULT 0);
INSERT INTO portfolio_state(id,revision) VALUES(1,0);
CREATE TABLE portfolio_batches(id TEXT PRIMARY KEY, sealed TEXT NOT NULL, pending INTEGER NOT NULL DEFAULT 0);
CREATE INDEX portfolio_pending ON portfolio_batches(pending) WHERE pending=1;`

// Store 使用宿主密钥和设备策略。串行保护写入、登记补偿和恢复，不在事务内请求网络。
type Store struct {
	WB        *store.Store
	AllowSync func() bool
	mu        sync.Mutex
}

// Read 输入请求上下文，返回一致的版本图和版本号。单条左连接保证空账本和并发写入时也读取同一个快照。
func (s *Store) Read(ctx context.Context) (domain.Journal, int64, error) {
	rows, err := s.WB.DB().QueryContext(ctx, "SELECT revision,coalesce(b.id,''),coalesce(sealed,'') FROM portfolio_state LEFT JOIN portfolio_batches b ON 1=1")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	j := domain.Journal{}
	var rev int64
	for rows.Next() {
		var id, cipher string
		if err = rows.Scan(&rev, &id, &cipher); err != nil {
			return nil, 0, err
		}
		if id == "" {
			continue
		}
		b, err := s.decode(id, cipher)
		if err != nil {
			return nil, 0, err
		}
		j[id] = b
	}
	return j, rev, rows.Err()
}

// decode 输入记录主键和密文，返回校验身份的批次，密钥缺失、内容损坏或错位一律拒绝。
func (s *Store) decode(id, cipher string) (domain.Batch, error) {
	var b domain.Batch
	if s.WB.Cipher() == nil {
		return b, errors.New("账本密钥不可用")
	}
	raw, err := s.WB.Cipher().Decrypt(cipher)
	if err != nil || json.Unmarshal([]byte(raw), &b) != nil || b.ID != id {
		return b, errors.New("账本密文校验失败")
	}
	return b, nil
}

// encode 输入批次，返回本机密文或容量、密钥错误。先验证同步上限，避免离线产生无法备份的批次。
func (s *Store) encode(b domain.Batch) (string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	if len(raw) > syncer.MaxEntityPayloadBytes {
		return "", errors.New("单批超过 2 MiB，请分批登记或缩小附件")
	}
	if s.WB.Cipher() == nil {
		return "", errors.New("账本密钥不可用")
	}
	return s.WB.Cipher().Encrypt(string(raw))
}

// Append 输入请求、已验证批次和预期版本，返回持久化错误。条件更新先取 SQLite 写锁，冲突时不覆盖新版本。
func (s *Store) Append(ctx context.Context, b domain.Batch, rev int64) error {
	sealed, err := s.encode(b)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.WB.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("UPDATE portfolio_state SET revision=revision+1 WHERE id=1 AND revision=?", rev)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return errors.New("账本版本冲突，请刷新重试")
	}
	if _, err = tx.Exec("INSERT INTO portfolio_batches(id,sealed,pending) VALUES(?,?,1)", b.ID, sealed); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 内核登记会另取连接，必须在提交后调用。失败保留同事务写入的待办，后续读取与导出继续补偿，不能把成功记账报告为失败。
	_ = s.flush()
	return nil
}

// flush 在持锁状态读取一条待登记键再释放连接，返回登记或清标记错误。崩溃后的同键重试不新增业务凭证。
func (s *Store) flush() error {
	for {
		var id string
		err := s.WB.DB().QueryRow("SELECT id FROM portfolio_batches WHERE pending=1 LIMIT 1").Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = s.WB.RecordSyncChange("portfolio", "batch", id, false); err != nil {
			return err
		}
		if _, err = s.WB.DB().Exec("UPDATE portfolio_batches SET pending=0 WHERE id=?", id); err != nil {
			return err
		}
	}
}

// Flush 无参数，串行补偿登记并返回错误。只处理本地写入，远端批次不会出现回环。
func (s *Store) Flush() error { s.mu.Lock(); defer s.mu.Unlock(); return s.flush() }

// Backup 无参数，返回本机独立备份许可及读取错误，读失败保持禁止。
func (s *Store) Backup() (bool, error) {
	var on bool
	err := s.WB.DB().QueryRow("SELECT backup FROM portfolio_state WHERE id=1").Scan(&on)
	return on, err
}

// SetBackup 输入新的本机许可，返回写入错误。单行单语句原子生效，不跟随快照携带到另一台设备。
func (s *Store) SetBackup(on bool) error {
	_, err := s.WB.DB().Exec("UPDATE portfolio_state SET backup=? WHERE id=1", on)
	return err
}
