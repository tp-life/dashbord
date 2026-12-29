// 宿主管理同步账本。这里向注册时绑定的模块提供未解决冲突索引，不读取两端正文或调用解密器。
package store

import (
	"context"
	"errors"
)

// openSyncConflictIndex 接收 ctx（查询上下文）、module（宿主固定的同步模块）和 summaries（列表是否需要摘要）。
// 返回该模块所有未解决记录的身份和可选摘要，取消、读库或扫描失败时丢弃部分结果并返回错误。
// 单条查询共享 SQLite 的读快照，不需要额外事务或写锁。以标识打破同一时刻的排序平局，供前端连续翻页。
// 内核的界面列表只取最近 200 条，不能作为删除、回执或覆盖恢复前的完整性依据。
func (s *Store) openSyncConflictIndex(ctx context.Context, module string, summaries bool) ([]SyncConflict, error) {
	if module == "" {
		return nil, errors.New("缺少冲突所属同步模块")
	}
	columns := "id,entity_type,entity_id,copy_id,kind"
	order := ""
	if summaries {
		columns += ",summary,created_at"
		order = " ORDER BY created_at DESC,id DESC"
	}
	// 列和排序只来自上面的固定投影。业务模块没有访问其他模块的查询参数或任意 SQL 能力。
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM sync_conflicts WHERE module=? AND resolved=0"+order, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []SyncConflict
	for rows.Next() {
		c := SyncConflict{Module: module}
		dest := []any{&c.ID, &c.EntityType, &c.EntityID, &c.CopyID, &c.Kind}
		if summaries {
			dest = append(dest, &c.Summary, &c.CreatedAt)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
