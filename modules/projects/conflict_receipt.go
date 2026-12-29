// 人工冲突决议属于本机写入，复用业务实体的待登记时间。自动同步合入和备份恢复不能使用此路径。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// errPreviousReceipt 表示前一笔本机修改尚未登记。此时当前选择未写入，不能显示已保存。
var errPreviousReceipt = errors.New("上次修改仍在等待同步登记，请重启后重新核对")

// commitConflictContent 接收 tx（已完成业务写入的事务）、kind、id（原实体身份），返回提交或补登记错误。
// 调用方持有独占写窗口或删除登记锁。先在同一个事务内保存待办，提交后再访问内核账本，避免单连接自锁。
// 即使用户确认保留当前值也要出站，否则其他设备无法获知这次决议。中断后只补登，不重放冲突正文。
func (s *Store) commitConflictContent(tx *sql.Tx, kind, id string) error {
	table, err := recycleTable(kind)
	if err != nil {
		return err
	}
	item := recycleReceipt{kind: kind, id: id, at: time.Now().UTC()}
	// 固定白名单表名，生命周期只用于限定登记回执。禁止覆盖仍有待办的记录或在目标已消失时关闭冲突。
	err = tx.QueryRow("UPDATE "+table+" SET recycle_pending_at=? WHERE id=? AND recycle_pending_at IS NULL RETURNING lifecycle_json", item.at, id).Scan(&item.raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errReviewStale
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = s.flushRecycle(item, nil); err != nil {
		// 外层会将警告返回浏览器。仅报告待办状态，不能将底层存储错误随响应送出。
		return errReviewPending
	}
	return nil
}

// resolveProjectContent 接收 ctx（决议上下文）、row（所选整份项目）和 includeSecrets（本机允许恢复凭据）。
// 返回关联校验、存储或登记错误。与逐字段入口共用目标约束，不能通过宿主的整条选择绕过组状态检查。
// 调用方已取得普通写窗口，登记锁按与项目组管理相同的顺序获取，释放数据库事务后再访问账本。
func (s *Store) resolveProjectContent(ctx context.Context, row ProjectSyncRow, includeSecrets bool) error {
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	if err := s.recoverEntityReceipt("project", row.ID); err != nil {
		return errPreviousReceipt
	}
	if err := s.requireRemovalReceipts(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.writeProjectContent(tx, row, includeSecrets, true); err != nil {
		return err
	}
	return s.commitConflictContent(tx, "project", row.ID)
}
