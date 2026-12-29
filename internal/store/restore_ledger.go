// 远端整模块恢复只替换宿主拥有的同步账本。业务数据由各模块提交，账本事务内不调用模块或访问网络。
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrRestoreLedgerRolledBack 只在显式回滚成功时返回。提交失败、连接中断或结果不明不能使用该证明。
var ErrRestoreLedgerRolledBack = errors.New("本次同步账本事务已回滚")

// RestoreQueue 保存本机出站队列的边界。出站只追加自增行或清理已处理行，行数相同也要核对末尾编号。
type RestoreQueue struct {
	Count int
	Last  int64
}

// restoreQueueReader 允许预览在独立连接读取，正式提交在同一事务中核对相同的统计口径。
type restoreQueueReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// restoreQueueAt 按 ctx（请求）、db（连接池或事务）及 module（模块标识）读取队列，返回边界或查询错误。
// 同一条语句读取行数与编号，不需要将所有待上传的业务标识载入内存。
func restoreQueueAt(ctx context.Context, db restoreQueueReader, module string) (RestoreQueue, error) {
	var q RestoreQueue
	err := db.QueryRowContext(ctx, "SELECT count(*), coalesce(max(id),0) FROM sync_outbox WHERE module=?", module).Scan(&q.Count, &q.Last)
	return q, err
}

// RestoreQueueFor 接收 ctx（请求）和 module（单模块标识），返回当前队列边界或读取错误。
// 预览只读不持有写锁，正式提交不得依据此次读取单独决定清空队列。
func (s *Store) RestoreQueueFor(ctx context.Context, module string) (RestoreQueue, error) {
	return restoreQueueAt(ctx, s.db, module)
}

// ReplaceRestoreLedger 接收 ctx（恢复请求）、module（模块标识）、source（已核验来源路径）、
// heads（各设备已确认的日志序号，含本机）和 expected（保护前的出站边界），返回校验、竞争或数据库错误。
// 仅适用于远端整模块恢复。基线、游标与旧出站必须一起提交，失败后不能在旧确认下自动重试。
func (s *Store) ReplaceRestoreLedger(ctx context.Context, module, source string, heads map[string]int64, expected RestoreQueue) (result error) {
	if module == "" || source == "" || len(heads) == 0 {
		return errors.New("恢复账本缺少模块、来源或设备清单")
	}
	for device, seq := range heads {
		if device == "" || seq < 0 {
			return errors.New("恢复设备或日志序号无效")
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// 无参清理函数仅对未提交的事务尝试回滚。数据库确认无写入后才允许所有者撤销本次账本待核实标记。
	defer func() {
		if err := tx.Rollback(); err == nil && result != nil {
			result = errors.Join(ErrRestoreLedgerRolledBack, result)
		}
	}()
	// SQLite 同一读快照升级写锁时若有其他连接抢先提交，操作会失败并整体回滚。
	// 事务开始前已经登记的编辑由队列边界识别。写锁释放后才登记的编辑不在本次清理范围内。
	actual, err := restoreQueueAt(ctx, tx, module)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("本机待同步修改已变化，请重新核对恢复范围")
	}
	// 即使出站队列没有变化，另一个进程也可能已经上传并清理了日志。复核仍要保留的设备序号，
	// 禁止用较小的已确认位置覆盖更大的本机发送或接收进度。撤销的设备仍按恢复清单移除。
	if err := ensureRestoreProgress(ctx, tx, module, heads); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sync_state WHERE module=?", module); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sync_cursors WHERE module=?", module); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sync_outbox WHERE module=? AND id<=?", module, expected.Last); err != nil {
		return err
	}
	now := time.Now().UTC()
	for device, seq := range heads {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_cursors
 (module, remote_device_id, last_seq, last_snapshot, updated_at) VALUES (?, ?, ?, ?, ?)`,
			module, device, seq, source, now); err != nil {
			return err
		}
	}
	// 触发器可以静默跳过单行写入。必须在提交之前读回所有设备和残留行，避免提交后才发现不完整。
	if err := checkRestoreLedger(ctx, tx, module, source, heads); err != nil {
		return err
	}
	return tx.Commit()
}

// checkRestoreLedger 接收 ctx（请求）、tx（未提交的写事务）、module、source（模块和来源）及 heads（期望游标）。
// 返回残留、设备不匹配或查询错误。主键保证每台设备最多一行，逐行核对再比较数量即可识别缺失设备。
func checkRestoreLedger(ctx context.Context, tx *sql.Tx, module, source string, heads map[string]int64) error {
	var remains bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_state WHERE module=?)
 OR EXISTS(SELECT 1 FROM sync_outbox WHERE module=?)`, module, module).Scan(&remains); err != nil {
		return err
	}
	if remains {
		return errors.New("恢复后仍有旧基线或待同步记录")
	}
	rows, err := tx.QueryContext(ctx, "SELECT remote_device_id, last_seq, last_snapshot FROM sync_cursors WHERE module=?", module)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var device, key string
		var seq int64
		if err := rows.Scan(&device, &seq, &key); err != nil {
			return err
		}
		if want, ok := heads[device]; !ok || seq != want || key != source {
			return errors.New("恢复后设备游标与预检不一致")
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(heads) {
		return errors.New("恢复后设备游标缺失")
	}
	return nil
}

// ensureRestoreProgress 接收 ctx（context.Context）、tx（*sql.Tx，账本事务）、module（string）与 heads（确认的设备位置）。
// 返回游标倒退、扫描或读取错误。与清空旧账本共享 SQLite 快照，关闭游标后才允许调用者修改同一张表。
func ensureRestoreProgress(ctx context.Context, tx *sql.Tx, module string, heads map[string]int64) error {
	rows, err := tx.QueryContext(ctx, "SELECT remote_device_id,last_seq FROM sync_cursors WHERE module=?", module)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var device string
		var seq int64
		if err := rows.Scan(&device, &seq); err != nil {
			return err
		}
		if approved, ok := heads[device]; ok && seq > approved {
			return errors.New("同步进度已变化，请重新核对恢复范围")
		}
	}
	return rows.Err()
}
