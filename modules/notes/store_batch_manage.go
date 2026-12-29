// 批量管理的 SQLite 适配器只修改笔记已有字段，沿用 notes 的同步、快照与整机备份。
// 选择集和预览仅在页面内存中有效，不持久化，不产生额外的同步实体。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// batchPages 在 tx（*sql.Tx，当前事务）内读取 b（NoteBatch，待核验范围）的必要元数据。
// 返回按 ID 索引的页面与祖先，查询失败或存在未确认的活动子页面时返回错误。事务由调用方提交。
func batchPages(tx *sql.Tx, b NoteBatch) (map[string]Note, error) {
	ids := make([]string, 0, len(b.Versions))
	for id := range b.Versions {
		ids = append(ids, id)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	var target string
	if b.Action == "move" {
		target = *b.ParentID
	}
	// 所有直接子页面均被确认等价于整棵活动子树已经确认。已在其他回收批次的页面保持原状。
	// 通过单个参数绑定集合，避免大批量操作超过 SQLite 的占位符上限。
	if b.Action == "move" || b.Action == "trash" {
		var extra bool
		err = tx.QueryRow(`WITH selected AS (SELECT value FROM json_each(?))
			SELECT EXISTS(SELECT 1 FROM notes_pages WHERE deleted_at IS NULL
			AND parent_id IN (SELECT value FROM selected) AND id NOT IN (SELECT value FROM selected))`, string(raw)).Scan(&extra)
		if err != nil {
			return nil, err
		}
		if extra {
			return nil, errBatchStale
		}
	}
	// 只加载相关路径，不读取正文或密文。UNION 去重可终止异常父链，后续领域校验会拒绝目录环。
	rows, err := tx.Query(`WITH RECURSIVE path(id) AS (
		SELECT value FROM json_each(?) UNION SELECT ? UNION
		SELECT n.parent_id FROM notes_pages n JOIN path p ON n.id=p.id WHERE n.parent_id IS NOT NULL)
		SELECT id, COALESCE(parent_id,''), lock_iter>0, ai_exclude, pinned, tags_json, sort_order, created_at, updated_at
		FROM notes_pages WHERE deleted_at IS NULL AND id IN (SELECT id FROM path)`, string(raw), target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pages := make(map[string]Note, len(ids))
	for rows.Next() {
		var n Note
		var tags string
		if err := rows.Scan(&n.ID, &n.ParentID, &n.Locked, &n.AIExclude, &n.Pinned, &tags, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		n.Tags = parseTagsJSON(tags)
		pages[n.ID] = n
	}
	return pages, rows.Err()
}

// ManageNotes 执行 b（NoteBatch，整批命令），ctx（context.Context）控制取消，device（string）标识回收来源。
// 返回实际修改数、可撤销的回收批次和同步登记失败数。校验、并发写冲突或数据库失败时整批回滚。
func (s *Store) ManageNotes(ctx context.Context, b NoteBatch, device string) (NoteBatchResult, error) {
	var result NoteBatchResult
	tags, err := b.validate()
	if err != nil {
		return result, err
	}
	// SQLite 以同一事务快照完成版本核验、目标检查和写入。竞争写入导致快照失效时直接报错，
	// 不自动用新版本重试，避免扩大用户确认的范围。只更新目标列，绝不回写旧正文或覆盖其他元数据。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	pages, err := batchPages(tx, b)
	if err != nil {
		return result, err
	}
	changes, purge, err := b.plan(pages, tags)
	if err != nil || len(changes) == 0 {
		return result, err
	}
	var lastSort int
	if b.Action == "move" {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(sort_order),0) FROM notes_pages WHERE deleted_at IS NULL AND COALESCE(parent_id,'')=?`, *b.ParentID).Scan(&lastSort); err != nil {
			return result, err
		}
	}
	batchID := ""
	if b.Action == "trash" {
		batchID = uuid.NewString()
	}
	now := time.Now().UTC()
	for _, n := range changes {
		// 与单篇保存保持相同的毫秒级单调版本，避免快速连续操作共用一个版本。
		updated := now
		if !updated.Truncate(time.Millisecond).After(n.UpdatedAt.Truncate(time.Millisecond)) {
			updated = n.UpdatedAt.Truncate(time.Millisecond).Add(time.Millisecond)
		}
		var write sql.Result
		switch b.Action {
		case "move":
			lastSort += NoteSortStep
			write, err = tx.Exec(`UPDATE notes_pages SET parent_id=?,sort_order=?,updated_at=? WHERE id=?`, nullID(n.ParentID), lastSort, updated, n.ID)
		case "pin", "unpin":
			write, err = tx.Exec(`UPDATE notes_pages SET pinned=?,updated_at=? WHERE id=?`, n.Pinned, updated, n.ID)
		case "add_tags", "remove_tags":
			write, err = tx.Exec(`UPDATE notes_pages SET tags_json=?,updated_at=? WHERE id=?`, marshalNoteTags(n.Tags), updated, n.ID)
		case "trash":
			write, err = tx.Exec(`UPDATE notes_pages SET deleted_at=?,trash_batch=?,trash_device=?,updated_at=? WHERE id=?`, now, batchID, device, updated, n.ID)
		}
		if err != nil {
			return result, err
		}
		if count, err := write.RowsAffected(); err != nil || count != 1 {
			return result, errBatchStale
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.Changed = len(changes)
	result.BatchID = batchID
	// 宿主钩子使用独立连接，必须在提交后调用。回收是可恢复更新，稳定键仍是页面 ID，禁止发送墓碑。
	// 投递异常也要继续登记其余页面，并让客户端明确区分本机成功和同步失败。
	for _, n := range changes {
		if err := s.RecordSyncChangeErr(SyncModNotes, "note", n.ID, false); err != nil {
			result.SyncFailures++
		}
	}
	if purge {
		ids := make([]string, 0, len(b.Versions))
		for id := range b.Versions {
			ids = append(ids, id)
		}
		s.purgeDigests(ids, false)
	}
	return result, nil
}
