// 项目自有的稀疏偏好存储。键位和显示设置共享并发、出站与补登记机制，各自独立校验业务含义与同步协议。
package projects

import (
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	"dashbord/modules/hostkit/syncledger"
	"github.com/google/uuid"
)

// optionGroup 只由本地静态声明构造。表名来自模块迁移的常量，绝不接受 HTTP、同步正文或外部传入的表名。
type optionGroup struct {
	table, entity    string
	pending, changed error
}

// optionRows 是一次数据库快照。空值墓碑仅保留版本，业务默认值由各领域分别解释。
type optionRows struct {
	values    map[string]string
	revisions map[string]string
	pending   bool
}

// optionReader 限定只读查询接口，读取编辑基线时可以复用正在写入的事务。
type optionReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

// read 接收 q（数据库或当前写事务），返回未填充默认值的选项和查询错误。一次查询同时取得版本和待办，避免跨快照拼接。
func (group optionGroup) read(q optionReader) (optionRows, error) {
	out := optionRows{values: map[string]string{}, revisions: map[string]string{}}
	rows, err := q.Query("SELECT action,binding,revision,pending_at IS NOT NULL FROM " + group.table)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, revision string
		var value sql.NullString
		var pending bool
		if err = rows.Scan(&id, &value, &revision, &pending); err != nil {
			return out, err
		}
		out.revisions[id] = revision
		out.pending = out.pending || pending
		if value.Valid {
			out.values[id] = value.String
		}
	}
	return out, rows.Err()
}

// saveOptions 接收 group（固定表描述）、values（已校验的非默认值）和 expected（打开时的完整版本），返回版本、落盘或登记错误。
// 仅对实际差异写入，交换键位、清空多项覆盖都在同一事务生效。已删除的身份仍记录本机版本，防止旧表单复活。
func (s *Store) saveOptions(group optionGroup, values, expected map[string]string) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	s.optionMu.Lock()
	defer s.optionMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := group.read(tx)
	if err != nil {
		return err
	}
	if before.pending {
		return group.pending
	}
	if maps.Equal(before.values, values) {
		return nil
	}
	if !maps.Equal(before.revisions, expected) {
		return group.changed
	}
	ids := maps.Clone(before.values)
	maps.Copy(ids, values)
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		next, present := values[id]
		// 停用键位使用显式空串。只有从映射移除身份才登记删除，不能按字符串零值判断。
		if old, exists := before.values[id]; exists == present && old == next {
			continue
		}
		var binding any
		if present {
			binding = next
		}
		if _, err = tx.Exec("INSERT INTO "+group.table+`(action,binding,revision,pending_at) VALUES(?,?,?,?)
    ON CONFLICT(action) DO UPDATE SET binding=excluded.binding,revision=excluded.revision,pending_at=excluded.pending_at`,
			id, binding, uuid.NewString(), time.Now().UTC()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 内核登记自行开启事务，提交后再登记，每个已完成的身份独立确认，中断后不重放表单。
	if err = s.finishOptions(group, false); err != nil {
		return group.pending
	}
	return nil
}

// recoverOptions 接收 group（固定表描述），返回启动或人工补登记错误。与本机编辑和远端合入互斥。
func (s *Store) recoverOptions(group optionGroup) error {
	s.optionMu.Lock()
	defer s.optionMu.Unlock()
	return s.finishOptions(group, true)
}

// finishOptions 接收 group（本地固定表描述）及 recovering（是否重启或人工补登），由持有选项锁的调用方执行，返回登记或确认失败。
// 先关闭 SQLite 游标再读内核账本，避免单连接自锁。按身份和版本清除待办，不会确认后来提交的变更。
func (s *Store) finishOptions(group optionGroup, recovering bool) error {
	rows, err := s.db.Query("SELECT action,revision,binding IS NULL,pending_at FROM " + group.table + " WHERE pending_at IS NOT NULL ORDER BY action")
	if err != nil {
		return err
	}
	var jobs []viewReceipt
	for rows.Next() {
		var j viewReceipt
		if err = rows.Scan(&j.id, &j.revision, &j.deleted, &j.at); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil || len(jobs) == 0 {
		return err
	}
	// 首次提交没有旧回执，不扫描整份出站账本。只有崩溃恢复或人工补登才需要查重。
	var ledger *syncledger.Receipts
	if recovering {
		ledger, err = syncledger.Load(s.wb.SyncTables, SyncModPreferences)
		if err != nil {
			return err
		}
	}
	for _, j := range jobs {
		done, err := ledger.Contains(group.entity, j.id, j.deleted, j.at)
		if err != nil {
			return err
		}
		if !done {
			if err = s.RecordSyncChange(SyncModPreferences, group.entity, j.id, j.deleted); err != nil {
				return err
			}
		}
		if _, err = s.db.Exec("UPDATE "+group.table+" SET pending_at=NULL WHERE action=? AND revision=?", j.id, j.revision); err != nil {
			return err
		}
	}
	return nil
}

// receiveOption 接收 group（静态表描述）、id（已校验身份）及 value（覆盖值，空指针为删除），返回待办或写入错误。
// 远端和快照只改一项，不回写出站。锁内单条条件更新保证重放不更换本机版本，待补登项不接受覆盖。
func (s *Store) receiveOption(group optionGroup, id string, value *string) error {
	s.optionMu.Lock()
	defer s.optionMu.Unlock()
	result, err := s.db.Exec("INSERT INTO "+group.table+`(action,binding,revision) VALUES(?,?,?)
  ON CONFLICT(action) DO UPDATE SET binding=excluded.binding,revision=excluded.revision
  WHERE pending_at IS NULL AND binding IS NOT excluded.binding`, id, value, uuid.NewString())
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 0 {
		return err
	}
	var pending bool
	if err = s.db.QueryRow("SELECT pending_at IS NOT NULL FROM "+group.table+" WHERE action=?", id).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return group.pending
	}
	return nil
}
