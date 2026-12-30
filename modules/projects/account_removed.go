// 项目独占 Git 账号弱引用。宿主删除事件不带账号配置，项目仅对本机主动解绑登记出站。
package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/hostkit/syncledger"
)

// GitAccountRemovedV2 接收 eventID（本机删除事件标识）、id（账号标识）和 removedAt（原始删除时间）。
// 返回参数、事务或出站错误。重投同一事件只补登记，不能再次解除后来恢复的引用。
func (s *Store) GitAccountRemovedV2(eventID, id string, removedAt time.Time) error {
	if strings.TrimSpace(eventID) == "" || removedAt.IsZero() {
		return errors.New("无效的账号删除事件")
	}
	return s.unlinkAccount(id, eventID, removedAt, false)
}

// unlinkAccount 按 id（string，账号标识）、eventID（string，可空的宿主事件标识）、removedAt（time.Time，删除时间）和 local（bool，独立版标记）处理解绑。
// 返回不存在、事务、扫描或出站错误。回执、解绑和待登记记录同一事务提交，不在事务中调用内核或发布事件。
func (s *Store) unlinkAccount(id, eventID string, removedAt time.Time, local bool) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	if strings.TrimSpace(id) == "" || id == BuiltinGitHubAccountID {
		return errors.New("无效的 Git 账号标识")
	}
	s.unlinkMu.Lock()
	defer s.unlinkMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var result sql.Result
	if local {
		result, err = tx.Exec("DELETE FROM projects_git_accounts WHERE id=?", id)
	} else {
		// 先写入随机事件标识取得写锁。即使没有关联项目，也必须保留回执以拒绝旧通知。
		result, err = tx.Exec("INSERT INTO projects_account_events(event_id) VALUES(?) ON CONFLICT DO NOTHING", eventID)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if local {
			return ErrNotFound
		}
		// 忽略写入和事件冲突都会影响零行。只有库内确有回执才允许跳过解绑。
		if err := confirmAccountRemoval(tx, id, eventID, false); err != nil {
			return err
		}
		// 主库可能只允许一个连接，必须先释放事务再访问内核账本。
		if err := tx.Rollback(); err != nil {
			return err
		}
		return s.recoverUnlinks()
	}
	ids, err := linkedProjects(tx, id, removedAt)
	if err != nil {
		return err
	}
	changed := time.Now().UTC()
	for _, pid := range ids {
		// 条件更新只允许解绑原账号。触发器先清除过期意图，再登记本次更新。
		result, err = tx.Exec("UPDATE projects_items SET git_account_id='',updated_at=? WHERE id=? AND git_account_id=?", changed, pid, id)
		if err != nil {
			return err
		}
		if n, err = result.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return errors.New("项目账号关联发生变化")
		}
		if _, err = tx.Exec("INSERT INTO projects_pending_unlinks(project_id,changed_at) VALUES(?,?)", pid, changed); err != nil {
			return err
		}
	}
	// 全部写完后再核对，后续项目触发的清理也可能使早先写入的待办失效。
	// 任意一项不完整都要连同删除回执回滚，否则宿主重投会跳过这一整批。
	if err = confirmAccountRemoval(tx, id, eventID, local); err != nil {
		return err
	}
	for _, pid := range ids {
		var confirmed bool
		if err = tx.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM projects_items p JOIN projects_pending_unlinks u ON u.project_id=p.id
 WHERE p.id=? AND p.git_account_id='' AND p.account_bound_at IS NULL AND p.updated_at=? AND u.changed_at=?
)`, pid, changed, changed).Scan(&confirmed); err != nil {
			return err
		}
		if !confirmed {
			return errors.New("项目账号解绑与待登记版本不一致")
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	var failed error
	for _, pid := range ids {
		failed = errors.Join(failed, s.recordUnlink(pid, changed, nil))
	}
	if len(ids) > 0 && s.publish != nil {
		s.publish(events.Event{Type: TypeProjectsChanged, Source: "projects", Summary: "已解除失效的 Git 账号关联"})
	}
	return failed
}

// confirmAccountRemoval 在 tx（*sql.Tx，已持写锁）内核对 id（string，账号）或 eventID（string，宿主事件）。
// local（bool）为真时检查独立版账号已删除，否则仅检查本模块的事件回执。返回查询或持久化不完整错误。
func confirmAccountRemoval(tx *sql.Tx, id, eventID string, local bool) error {
	query, key := "SELECT EXISTS(SELECT 1 FROM projects_account_events WHERE event_id=?)", eventID
	if local {
		query, key = "SELECT NOT EXISTS(SELECT 1 FROM projects_git_accounts WHERE id=?)", id
	}
	var confirmed bool
	if err := tx.QueryRow(query, key).Scan(&confirmed); err != nil {
		return err
	}
	if !confirmed {
		return errors.New("未能确认 Git 账号删除或事件回执")
	}
	return nil
}

// linkedProjects 接收 tx（已持写锁的事务）、id（账号标识）、before（本机删除时间，独立版为零值）。
// 返回关联项目标识及查询或扫描错误。只比较本机绑定时间，保留删除后的显式改绑和远端恢复。
func linkedProjects(tx *sql.Tx, id string, before time.Time) ([]string, error) {
	rows, err := tx.Query("SELECT id,account_bound_at FROM projects_items WHERE git_account_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var pid string
		var bound time.Time
		if err := rows.Scan(&pid, &bound); err != nil {
			return nil, err
		}
		if before.IsZero() || !bound.After(before) {
			ids = append(ids, pid)
		}
	}
	return ids, rows.Err()
}

// RecoverAccountUnlinks 无参数，在模块注册或显式重试时补登记，返回读取、登记或确认错误。
// 互斥锁保护本实例的恢复过程，不在外部调用期间占用数据库连接。
func (s *Store) RecoverAccountUnlinks() error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	s.unlinkMu.Lock()
	defer s.unlinkMu.Unlock()
	return s.recoverUnlinks()
}

// recoverUnlinks 无参数，在已持有解绑锁时读取待办并逐条补登，返回合并后的错误。
// 查询游标在访问内核账本前关闭。仅在确有中断时读取队列，正常启动不扫描全量项目。
func (s *Store) recoverUnlinks() error {
	rows, err := s.db.Query("SELECT project_id,changed_at FROM projects_pending_unlinks ORDER BY project_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		id      string
		changed time.Time
	}
	var list []pending
	for rows.Next() {
		var item pending
		if err := rows.Scan(&item.id, &item.changed); err != nil {
			return err
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	receipts, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	var failed error
	for _, item := range list {
		failed = errors.Join(failed, s.recordUnlink(item.id, item.changed, receipts))
	}
	return failed
}

// pendingUnlink 查询 id（string，项目标识）在 changed（time.Time，本机解绑版本）下的待办。
// 返回该版本是否仍待登记及查询错误。单条只读查询无需写锁，改绑或新版本取代旧待办均视为旧版本已失效。
func (s *Store) pendingUnlink(id string, changed time.Time) (bool, error) {
	var pending bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_pending_unlinks WHERE project_id=? AND changed_at=?)", id, changed).Scan(&pending)
	return pending, err
}

// recordUnlink 接收 id（string，项目标识）、changed（time.Time，解绑版本）与 receipts（*syncledger.Receipts，可空的恢复回执快照）。
// 返回登记或清理错误。先核对待办仍存在，成功后按版本删除，不能清除新一轮解绑产生的记录。
func (s *Store) recordUnlink(id string, changed time.Time, receipts *syncledger.Receipts) error {
	if current, err := s.pendingUnlink(id, changed); err != nil || !current {
		return err
	}
	recorded, err := receipts.Contains("project", id, false, changed)
	if err != nil {
		return err
	}
	if !recorded {
		if err := s.RecordSyncChange(SyncModProjects, "project", id, false); err != nil {
			return fmt.Errorf("项目解绑已保存，等待补登记：%w", err)
		}
	}
	// 清理被静默跳过时仍须报告失败。按原版本回读，避免把并发改绑产生的新待办当作失败重删。
	if _, err = s.db.Exec("DELETE FROM projects_pending_unlinks WHERE project_id=? AND changed_at=?", id, changed); err != nil {
		return err
	}
	if pending, err := s.pendingUnlink(id, changed); err != nil {
		return err
	} else if pending {
		return errors.New("项目解绑已登记，未能清除对应版本的待办")
	}
	return nil
}
