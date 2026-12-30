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
	encoded  string // 仅在内存中保留读到的密文版本，不进入待办载荷。
	Event    string `json:"event,omitempty"`
	Queued   bool   `json:"queued"`
	Notified bool   `json:"notified"`
}

// encodeGitChange 接收 c（gitChange，本机账号待办），返回仅含事件和进度的密文或序列化、加密错误。
// 每次实际推进都生成新的密文，便于区分同一时间戳下不同的进度。
func (s *Store) encodeGitChange(c gitChange) (string, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return s.cipher.Encrypt(string(data))
}

// current 接收 db（*sql.DB 或 *sql.Tx），返回本次账号操作是否仍是当前版本以及读取错误。
// 在写事务内用于核对持久化结果，外部调用之前只做单次查询，不占用连接等待通知。
func (c gitChange) current(db interface {
	QueryRow(string, ...any) *sql.Row
}) (bool, error) {
	var ok bool
	err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_settings WHERE key=? AND value_enc=? AND updated_at=?)",
		gitChangePrefix+c.id, c.encoded, c.at).Scan(&ok)
	return ok, err
}

// confirmGitChange 接收 tx（*sql.Tx，持有写锁）及 c（gitChange，预期结果），返回查询或版本不符错误。
// 空密文表示该账号不应再有待办，删除被触发器忽略时不能让远端恢复与旧通知同时生效。
func confirmGitChange(tx *sql.Tx, c gitChange) error {
	var ok bool
	var err error
	if c.encoded == "" {
		err = tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM app_settings WHERE key=?)", gitChangePrefix+c.id).Scan(&ok)
	} else {
		ok, err = c.current(tx)
	}
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("未能确认 Git 账号待办版本")
	}
	return nil
}

// saveGitChange 接收 tx（*sql.Tx，账号业务事务）和 c（*gitChange，新操作），返回编码、加密或写入错误。
// 只有新业务操作可以覆盖旧意图。回读密文后再允许提交，供事务外的登记和通知按原版本确认。
func (s *Store) saveGitChange(tx *sql.Tx, c *gitChange) error {
	enc, err := s.encodeGitChange(*c)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO app_settings(key,value_enc,updated_at) VALUES(?,?,?)
 ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc,updated_at=excluded.updated_at`, gitChangePrefix+c.id, enc, c.at); err != nil {
		return err
	}
	c.encoded = enc
	return confirmGitChange(tx, *c)
}

// acknowledgeGitChange 接收 c（gitChange，带原密文和最新进度），返回加密、事务或回执冲突错误。
// 外部通知期间其他仓储可能已恢复账号或更新待办。推进只修改原行，禁止通过插入复活已取消的通知。
func (s *Store) acknowledgeGitChange(c gitChange) error {
	before := c.encoded
	c.encoded = ""
	if !c.Queued || !c.Notified {
		enc, err := s.encodeGitChange(c)
		if err != nil {
			return err
		}
		c.encoded = enc
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 比较原版本和写后核对使用同一写事务。已被取代的回执不能通过放宽条件重新尝试。
	if c.encoded == "" {
		_, err = tx.Exec("DELETE FROM app_settings WHERE key=? AND value_enc=? AND updated_at=?", gitChangePrefix+c.id, before, c.at)
	} else {
		_, err = tx.Exec("UPDATE app_settings SET value_enc=? WHERE key=? AND value_enc=? AND updated_at=?", c.encoded, gitChangePrefix+c.id, before, c.at)
	}
	if err != nil {
		return err
	}
	if err = confirmGitChange(tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

// writeGitAccount 接收 id（string，账号标识）、deleted（bool，是否删除）、query（string，单账号写语句）及 args（...any，绑定参数）。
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
	if err = s.saveGitChange(tx, &c); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.finishGitChange(c, nil)
}

// applyGitAccount 接收 id（string，账号标识）、deleted（bool，远端墓碑）、query（string，远端写语句）和 args（...any，绑定参数），返回事务错误。
// 调用方已持账号锁。远端恢复取代原本机操作，必须同事务作废待办，防止重启后误发墓碑或通知。
func (s *Store) applyGitAccount(id string, deleted bool, query string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	// 幂等墓碑允许账号已经不存在。写入被忽略时不得撤销仍然有效的本机待办。
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if !deleted && n != 1 {
		return errors.New("远端 Git 账号未写入")
	}
	if _, err = tx.Exec("DELETE FROM app_settings WHERE key=?", gitChangePrefix+id); err != nil {
		return err
	}
	if err = confirmGitChange(tx, gitChange{id: id}); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM git_accounts WHERE id=?)", id).Scan(&exists); err != nil {
		return err
	}
	if exists == deleted {
		return errors.New("远端 Git 账号状态不一致")
	}
	return tx.Commit()
}

// finishGitChange 接收 c（gitChange，已提交变更）和 receipts（*syncledger.Receipts，可空的启动回执快照），返回出站、通知或进度保存错误。
// 账号互斥锁维持同标识操作顺序。两步可独立失败，任何外部调用前都要释放数据库连接与发布器锁。
func (s *Store) finishGitChange(c gitChange, receipts *syncledger.Receipts) error {
	deleted := c.Event != ""
	// 订阅者长期缺席时无需每次启动都重新加密相同进度。
	initial := c
	var failed error
	if !c.Queued {
		if current, err := c.current(s.db); err != nil || !current {
			return err
		}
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
		// 登记可能同步调用外部钩子。再次核对，避免在已发现账号被恢复后仍发出删除通知。
		if current, err := c.current(s.db); err != nil || !current {
			return errors.Join(failed, err)
		}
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
	if (c.Queued && c.Notified) || initial != c {
		failed = errors.Join(failed, s.acknowledgeGitChange(c))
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
		c.encoded = enc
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
