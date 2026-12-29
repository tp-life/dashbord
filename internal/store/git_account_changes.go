// 宿主拥有 Git 账号和偏好出站，不访问项目表。待办仅记录本机写入进度，不含凭据，不参与偏好同步或模块快照。
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/hostkit/syncledger"
)

const gitChangePrefix = "local.git_account_change.v1."

// gitChange 仅保留每个账号的最终操作。删除事件使用稳定随机标识，跨进程重投不会再次解绑。
// 账号标识和时间取自宿主设置的键及原始更新时间，更新进度不能改变删除时间。
type gitChange struct {
	id       string
	at       time.Time
	Event    string `json:"event,omitempty"`
	Queued   bool   `json:"queued"`
	Notified bool   `json:"notified"`
}

// saveGitChange 接收 db（事务或主库执行器）和 c（本机变更），返回编码、加密或数据库错误。
// 调用方持有账号互斥锁。新操作与业务 SQL 共用事务，后续两步进度只需原子替换一行。
func (s *Store) saveGitChange(db interface {
	Exec(string, ...any) (sql.Result, error)
}, c gitChange) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(data))
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO app_settings(key,value_enc,updated_at) VALUES(?,?,?)
 ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc,updated_at=excluded.updated_at`, gitChangePrefix+c.id, enc, c.at)
	return err
}

// writeGitAccount 接收 id（账号标识）、deleted（是否删除）、query（单账号写语句）及 args（绑定参数）。
// 返回不存在、事务或提交后的同步与通知错误。调用方串行账号写操作，事务确保业务结果与恢复意图同时可见。
func (s *Store) writeGitAccount(id string, deleted bool, query string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotFound
	}
	c := gitChange{id: id, at: time.Now().UTC(), Notified: !deleted}
	if deleted {
		c.Event = uuid.NewString()
	}
	if err = s.saveGitChange(tx, c); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.finishGitChange(c, nil)
}

// applyGitAccount 接收 id（账号标识）、query（已获准的远端写语句）和 args（绑定参数），返回事务错误。
// 调用方已持账号锁。远端恢复取代原本机操作，必须同事务作废待办，防止重启后误发墓碑或通知。
func (s *Store) applyGitAccount(id, query string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(query, args...); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM app_settings WHERE key=?", gitChangePrefix+id); err != nil {
		return err
	}
	return tx.Commit()
}

// finishGitChange 接收 c（已提交变更）和 receipts（可空的启动回执快照），返回出站、通知或进度保存错误。
// 账号互斥锁维持同标识操作顺序。两步可独立失败，任何外部调用前都要释放数据库连接与发布器锁。
func (s *Store) finishGitChange(c gitChange, receipts *syncledger.Receipts) error {
	deleted := c.Event != ""
	// 订阅者长期缺席时无需每次启动都重新加密相同进度。
	initial := c
	var failed error
	if !c.Queued {
		recorded, err := receipts.Contains("git_account", c.id, deleted, c.at)
		if err == nil && !recorded {
			err = s.SyncTables.RecordSyncChange(SyncModPreferences, "git_account", c.id, deleted)
		}
		c.Queued = err == nil
		if err != nil {
			if deleted {
				failed = fmt.Errorf("账号删除同步登记失败：%w", err)
			} else {
				failed = fmt.Errorf("同步登记失败：%w", err)
			}
		}
	}
	if deleted && !c.Notified {
		s.pubMu.RLock()
		notify := s.gitAccountRemovedV2
		s.pubMu.RUnlock()
		// 未装配订阅者时保留通知。已成功的墓碑无需因模块缺席重复登记。
		if notify != nil {
			if err := notify(c.Event, c.id, c.at); err != nil {
				failed = errors.Join(failed, fmt.Errorf("关联清理或同步登记失败：%w", err))
			} else {
				c.Notified = true
			}
		}
	}
	if c.Queued && c.Notified {
		_, err := s.db.Exec("DELETE FROM app_settings WHERE key=?", gitChangePrefix+c.id)
		failed = errors.Join(failed, err)
	} else if initial != c {
		failed = errors.Join(failed, s.saveGitChange(s.db, c))
	}
	if failed == nil {
		return nil
	}
	if deleted {
		return fmt.Errorf("Git 账号已从本机删除，%w", failed)
	}
	return fmt.Errorf("Git 账号已保存到本机，%w", failed)
}

// RecoverGitAccountChanges 无参数，在业务迁移后、同步开始前重放未完成的账号变更。
// 返回查询、解密、登记及通知错误。损坏的记录原样保留，其他账号仍然继续处理。
// 本机账号锁覆盖读取到确认，防止远端恢复插队。单连接库必须在进入账本或订阅者前读完游标。
func (s *Store) RecoverGitAccountChanges() error {
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	rows, err := s.db.Query("SELECT key,value_enc,updated_at FROM app_settings WHERE key GLOB ? ORDER BY key", gitChangePrefix+"*")
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []gitChange
	var failed error
	for rows.Next() {
		var key, enc string
		var c gitChange
		if err = rows.Scan(&key, &enc, &c.at); err != nil {
			return err
		}
		c.id = strings.TrimPrefix(key, gitChangePrefix)
		data, err := s.cipher.Decrypt(enc)
		if err != nil || json.Unmarshal([]byte(data), &c) != nil || c.id == "" || c.at.IsZero() || (c.Event == "" && !c.Notified) {
			failed = errors.Join(failed, errors.New("Git 账号待办损坏，已保留原记录"))
			continue
		}
		list = append(list, c)
	}
	if err = rows.Err(); err != nil {
		return errors.Join(failed, err)
	}
	if len(list) == 0 {
		return failed
	}
	var receipts *syncledger.Receipts
	for _, c := range list {
		// 仅补发通知时不扫描偏好队列。账本读取失败保留原待办，仍继续投递已确认出站的通知。
		if !c.Queued && receipts == nil {
			if err == nil {
				receipts, err = syncledger.Load(s.SyncTables, SyncModPreferences)
				failed = errors.Join(failed, err)
			}
			if err != nil {
				continue
			}
		}
		failed = errors.Join(failed, s.finishGitChange(c, receipts))
	}
	return failed
}
