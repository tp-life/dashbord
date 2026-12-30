// 解散组的终止凭证随项目同步与备份传输。只在本地主动清理时持久化出站意图，远端重放不产生新的写入事件。
package projects

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"dashbord/modules/hostkit/syncledger"
	"dashbord/modules/projects/domain/lifecycle"
)

// consumeGroupDeletion 接收 tx（清理事务）、d（已认证的组基线）、required（是否为本机确认）及 blocked（未决修改）。
// 返回实际解绑和移除的身份或版本、写入错误。调用方负责提交或回滚，远端先收到基线而缺少正文时只补身份保护。
func consumeGroupDeletion(tx *sql.Tx, d lifecycle.PlanDeletion, required bool, blocked map[[2]string]bool) ([]removalChange, error) {
	local, err := localPlan(tx, "group", d.ID)
	if err != nil {
		return nil, err
	}
	if local == nil && required {
		return nil, lifecycle.ErrChanged
	}
	if local != nil {
		rec, err := local.record(local.life)
		if err != nil {
			return nil, err
		}
		if err = d.Matches("", local.kind, local.id, local.life, rec.Hash); err != nil {
			return nil, err
		}
	}
	// 组不拥有项目正文。只解除当前仍指向原标识的关联，离线改到别组的项目既不覆盖也不登记。
	// 同一事务读写，不使用级联。任何成员尚未完成本机登记时，条件更新的数量不符，整个操作回滚。
	ids, err := childIDs(tx, "SELECT id FROM projects_items WHERE group_id=? ORDER BY id", d.ID)
	if err != nil {
		return nil, err
	}
	at := time.Now().UTC()
	changes := make([]removalChange, 0, len(ids)+1)
	for _, id := range ids {
		if blocked[[2]string{"project", id}] {
			return nil, lifecycle.ErrDeletionConflict
		}
		changes = append(changes, removalChange{kind: "project", id: id, at: at})
	}
	if len(ids) > 0 {
		var pending any
		if required {
			pending = at
		}
		result, err := tx.Exec("UPDATE projects_items SET group_id='',updated_at=?,recycle_pending_at=? WHERE group_id=? AND recycle_pending_at IS NULL", at, pending, d.ID)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != int64(len(ids)) {
			return nil, lifecycle.ErrDeletionConflict
		}
	}
	if local != nil {
		result, err := tx.Exec("DELETE FROM projects_groups WHERE id=? AND recycle_pending_at IS NULL", d.ID)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, lifecycle.ErrDeletionConflict
		}
		if err = verifyRemoved(tx, "group", d.ID); err != nil {
			return nil, err
		}
		changes = append(changes, removalChange{kind: "group", id: d.ID, deleted: true, at: at})
	}
	if err = putDeletion(tx, d); err != nil {
		return nil, err
	}
	if required {
		// 组标识永久不可重建，基线行本身可承载唯一待办。同步或快照恢复永远不设置这个本机字段。
		result, err := tx.Exec("UPDATE projects_group_deletions SET pending_at=? WHERE entity_id=? AND pending_at IS NULL", at, d.ID)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, lifecycle.ErrChanged
		}
		// 组墓碑和项目解绑分属两张表，必须在同一事务内确认二者能被启动扫描找回。
		// 空组也要核对墓碑时间，不能凭零个成员断言本机补登记已准备好。
		var staged bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_group_deletions WHERE entity_id=? AND pending_at=?)", d.ID, at).Scan(&staged); err != nil {
			return nil, err
		}
		if !staged {
			return nil, lifecycle.ErrChanged
		}
		// 按本次组墓碑的时间命中待办索引，再与解绑前的有序身份清单比对。同一时间若混入其他项目也拒绝提交。
		pending, err := childIDs(tx, `SELECT id FROM projects_items WHERE group_id='' AND recycle_pending_at=updated_at
 AND recycle_pending_at=(SELECT pending_at FROM projects_group_deletions WHERE entity_id=?) ORDER BY id`, d.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(ids, pending) {
			return nil, lifecycle.ErrChanged
		}
	}
	return changes, nil
}

// flushGroupDeletion 接收 id（组标识）、at（提交时刻）及 receipts（重启时账本快照，首次为空），返回登记或确认错误。
// 清理锁覆盖提交到确认。崩溃后按原类型和标识去重，只清除相同时刻的本机标记，不删除凭证。
func (s *Store) flushGroupDeletion(id string, at time.Time, receipts *syncledger.Receipts) error {
	recorded, err := receipts.Contains("group", id, true, at)
	if err != nil {
		return err
	}
	if !recorded {
		if err = s.RecordSyncChange(SyncModProjects, "group", id, true); err != nil {
			return err
		}
	}
	return confirmProjectReceipt(s.db.Exec("UPDATE projects_group_deletions SET pending_at=NULL WHERE entity_id=? AND pending_at=?", id, at))
}

// pendingGroupDeletions 无参数，返回未完成的组墓碑或读取错误。调用者持登记锁，在访问内核账本前释放游标。
func (s *Store) pendingGroupDeletions() ([]removalChange, error) {
	rows, err := s.db.Query("SELECT entity_id,pending_at FROM projects_group_deletions WHERE pending_at IS NOT NULL ORDER BY pending_at,entity_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []removalChange
	for rows.Next() {
		c := removalChange{kind: "group", deleted: true}
		if err = rows.Scan(&c.id, &c.at); err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, errors.Join(rows.Err(), rows.Close())
}
