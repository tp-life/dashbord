// 宿主密钥库只删除自己的托管密钥并解除同属偏好的 Git 账号引用。
// 本机待办与业务写入同事务，仅保存待登记的密钥标识和时间，不含凭据，不属于同步或备份数据。
package store

import (
	"errors"
	"strings"
	"time"

	"dashbord/modules/hostkit/syncledger"
)

const keyRemovalPrefix = "local.ssh_key_removal.v1."

// managedKeyExists 接收 id（密钥标识），返回本机是否有这条记录和查询错误。
// 只读存在性，不解密、不持有跨模块事务。部署侧在变更绑定时持有共享的本机互斥锁。
func (s *Store) managedKeyExists(id string) (bool, error) {
	var exists bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM ssh_keys WHERE id=?)", id).Scan(&exists)
	return exists, err
}

// checkAccountKey 接收 old 与 next（原有和拟绑定的密钥标识），返回本机引用错误或查询错误。
// 调用方持有账号锁，避免刚解绑的旧表单重新绑定已删除密钥。未变更的悬空弱引用允许保留。
func (s *Store) checkAccountKey(old, next string) error {
	if next == "" || old == next {
		return nil
	}
	ok, err := s.managedKeyExists(next)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("所选托管密钥已不可用，请重新选择")
	}
	return nil
}

// deleteManagedKey 接收 id（string，已经由部署端核对的密钥标识），返回缺失、事务或提交后登记错误。
// 仅作为密钥库删除端口装配。调用者持有 managedKeyMu，此处再串行 Git 账号写入，不反向调用部署。
func (s *Store) deleteManagedKey(id string) error {
	if strings.TrimSpace(id) == "" {
		return ErrNotFound
	}
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	marker, err := s.cipher.Encrypt(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 先取得 SQLite 写权限，随后在同一事务解绑实际引用的账号。任何一步失败都不能单独提交密钥删除。
	result, err := tx.Exec("DELETE FROM ssh_keys WHERE id=?", id)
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
	now := time.Now().UTC()
	if _, err = tx.Exec(`INSERT INTO app_settings(key,value_enc,updated_at) VALUES(?,?,?)
        ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc,updated_at=excluded.updated_at`, keyRemovalPrefix+id, marker, now); err != nil {
		return err
	}
	rows, err := tx.Query("UPDATE git_accounts SET ssh_key_id='',updated_at=? WHERE ssh_key_id=? RETURNING id", now, id)
	if err != nil {
		return err
	}
	var accounts []gitChange
	for rows.Next() {
		var account string
		if err = rows.Scan(&account); err != nil {
			rows.Close()
			return err
		}
		accounts = append(accounts, gitChange{id: account, at: now, Notified: true})
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// 复用账号更新的出站恢复协议。解绑不是删除账号，不能产生项目解绑事件。
	for i := range accounts {
		if err = s.saveGitChange(tx, &accounts[i]); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 账本通过库连接登记，必须先释放写事务。单项失败保留其待办，其余账号仍逐一尝试。
	failed := s.finishKeyRemoval(id, now, nil)
	for _, change := range accounts {
		failed = errors.Join(failed, s.finishGitChange(change, nil))
	}
	if failed != nil {
		return errors.New("托管密钥已从本机删除，偏好同步登记未完成，请检查数据库后重启补登")
	}
	return nil
}

// finishKeyRemoval 接收 id（密钥标识）、at（本机删除时间）和 receipts（可空的账本快照），返回补登或清除待办错误。
// 调用者持有本机密钥锁。只有删除对应的出站与脏标记均已确认时才移除待办，重启不会重复生成已确认的墓碑。
func (s *Store) finishKeyRemoval(id string, at time.Time, receipts *syncledger.Receipts) error {
	recorded, err := receipts.Contains("ssh_key", id, true, at)
	if err != nil {
		return err
	}
	if !recorded {
		if err = s.SyncTables.RecordSyncChange(SyncModPreferences, "ssh_key", id, true); err != nil {
			return err
		}
	}
	_, err = s.db.Exec("DELETE FROM app_settings WHERE key=? AND updated_at=?", keyRemovalPrefix+id, at)
	return err
}

// RecoverSSHKeyRemovals 在同步启动前核对本机未登记的密钥删除，无参数，返回读取、解密或账本错误。
// 读取完待办才进入账本。若该标识已经恢复，则绝不再发旧墓碑。损坏项保留，暂停偏好同步等待检查。
func (s *Store) RecoverSSHKeyRemovals() error {
	s.managedKeyMu.Lock()
	defer s.managedKeyMu.Unlock()
	rows, err := s.db.Query("SELECT key,value_enc,updated_at FROM app_settings WHERE key GLOB ?", keyRemovalPrefix+"*")
	if err != nil {
		return err
	}
	defer rows.Close()
	pending := map[string]time.Time{}
	var failed error
	for rows.Next() {
		var key, enc string
		var at time.Time
		if err = rows.Scan(&key, &enc, &at); err != nil {
			return err
		}
		id, decErr := s.cipher.Decrypt(enc)
		if decErr != nil || id == "" || key != keyRemovalPrefix+id || at.IsZero() {
			failed = errors.Join(failed, errors.New("托管密钥删除待办损坏，已保留原记录"))
			continue
		}
		pending[id] = at
	}
	if err = rows.Err(); err != nil || len(pending) == 0 {
		return errors.Join(failed, err)
	}
	receipts, err := syncledger.Load(s.SyncTables, SyncModPreferences)
	if err != nil {
		return errors.Join(failed, err)
	}
	for id, at := range pending {
		present, readErr := s.managedKeyExists(id)
		if readErr != nil {
			failed = errors.Join(failed, readErr)
			continue
		}
		if present {
			_, err = s.db.Exec("DELETE FROM app_settings WHERE key=? AND updated_at=?", keyRemovalPrefix+id, at)
		} else {
			err = s.finishKeyRemoval(id, at, receipts)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// applyRemoteKey 接收 id（密钥标识）、statement（调用方固定的合入语句）和 args（绑定参数），返回事务错误。
// 调用者持有密钥锁。远端覆盖、删除和快照恢复必须同时作废同标识的旧本机待办，不登记出站，不级联解绑。
func (s *Store) applyRemoteKey(id, statement string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(statement, args...); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM app_settings WHERE key=?", keyRemovalPrefix+id); err != nil {
		return err
	}
	return tx.Commit()
}
