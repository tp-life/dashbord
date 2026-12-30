// 本机待办衔接部署业务事务与内核账本，只存删除类型、稳定标识、序号和时间。
// 它不是另一份同步日志，不进入机器、项目或整机快照。恢复不会发送删除事件或执行远端清理。
package deploystore

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"dashbord/modules/hostkit/syncledger"
)

// pendingRemoval 表示一次已提交的删除。seq 仅在当前库有效，防止迟到回执清除下一次删除。
type pendingRemoval struct {
	seq  int64
	kind string
	id   string
	at   time.Time
}

// 多个仓储可共享同一连接池。只串行执行本机账本核对和补登，绝不持锁执行网络操作或业务删除事务。
var removalReceiptMu sync.Mutex

// ErrRemovalPending 表示本机删除已提交，跨端登记尚未得到确认，调用方不得重复清理远端资源。
var ErrRemovalPending = errors.New("本机存在未完成同步登记的删除，请检查存储后重启补登")

// commitRemoval 接收 tx（*sql.Tx，已执行删除的写事务）、kind 与 id（string，实体类型和标识）。
// 返回业务事务错误，或提交成功后的待补登错误。调用方始终负责延迟回滚，提交后不再占用数据库连接。
func (s *Store) commitRemoval(tx *sql.Tx, kind, id string) error {
	r := pendingRemoval{kind: kind, id: id, at: time.Now().UTC()}
	result, err := tx.Exec(`INSERT INTO deploy_pending_removals(entity_type,entity_id,changed_at) VALUES(?,?,?)`, kind, id, r.at)
	if err != nil {
		return err
	}
	if r.seq, err = result.LastInsertId(); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 初次登记不扫描整个出站队列。若启动补登已先完成，下面的序号复核会跳过这条记录。
	removalReceiptMu.Lock()
	defer removalReceiptMu.Unlock()
	if err = s.registerRemoval(r, nil); err != nil {
		return ErrRemovalPending
	}
	return nil
}

// channel 无参数，按所属实体返回原有同步模块名，无错误。类型由迁移的检查约束限定。
func (r pendingRemoval) channel() string {
	if r.kind == "host" {
		return SyncModHosts
	}
	return SyncModProjects
}

// registerRemoval 接收 r（待办）与 receipts（*syncledger.Receipts，重启时的账本快照，首次可空）。
// 返回查询、同步登记或确认错误。调用方持有登记锁，任何一步失败都保留待办，重试用账本时间和逻辑时钟去重。
func (s *Store) registerRemoval(r pendingRemoval, receipts *syncledger.Receipts) error {
	var pending bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM deploy_pending_removals WHERE seq=?)", r.seq).Scan(&pending)
	if err != nil || !pending {
		return err
	}
	recorded, err := receipts.Contains(r.kind, r.id, true, r.at)
	if err != nil {
		return err
	}
	if !recorded {
		if err = s.wb.RecordSyncChange(r.channel(), r.kind, r.id, true); err != nil {
			return err
		}
	}
	// 只确认当前序号。若此处失败，已有完整账本回执可供下次启动识别。
	_, err = s.db.Exec("DELETE FROM deploy_pending_removals WHERE seq=?", r.seq)
	return err
}

// RecoverPendingChanges 无参数，返回待办读取错误或各项补登错误的合并结果。
// 在模块迁移完成后、引擎启动前调用。先释放游标再查询账本，避免单连接库等待自身；某一通道失败不妨碍另一通道。
func (s *Store) RecoverPendingChanges() error {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	removalReceiptMu.Lock()
	defer removalReceiptMu.Unlock()
	// 删除与普通写入分开读取，某一类无法补登时仍尽量恢复其他实体。
	return errors.Join(s.recoverRemovals(), s.recoverDeploymentWrites(), s.recoverEnvironmentWrites())
}

// recoverRemovals 无参数，返回墓碑读取或登记错误。调用方已持有登记锁，不得递归获取。
func (s *Store) recoverRemovals() error {
	rows, err := s.db.Query("SELECT seq,entity_type,entity_id,changed_at FROM deploy_pending_removals ORDER BY seq")
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []pendingRemoval
	for rows.Next() {
		var r pendingRemoval
		if err = rows.Scan(&r.seq, &r.kind, &r.id, &r.at); err != nil {
			return err
		}
		list = append(list, r)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	snapshots := map[string]*syncledger.Receipts{}
	var failed error
	for _, r := range list {
		name := r.channel()
		snapshot, loaded := snapshots[name]
		if !loaded {
			snapshot, err = syncledger.Load(s.wb.SyncTables, name)
			snapshots[name] = snapshot
			if err != nil {
				failed = errors.Join(failed, err)
			}
		}
		// 账本读取失败时不可当作首次登记。下一次启动会重新读取，不复用本轮失败结果。
		if snapshot != nil {
			failed = errors.Join(failed, s.registerRemoval(r, snapshot))
		}
	}
	return failed
}

// requireRemovalReceipts 接收 kind（string，待检查的实体类型），返回待登记或数据库错误。
// 只读检查不持写锁。两类实体独立恢复，禁止用尚未标脏的删除结果推断远端胜出或生成不完整的快照。
func (s *Store) requireRemovalReceipts(kind string) error {
	return requireRemovalReceiptsFrom(s.db, kind)
}

// removalReader 只允许在当前连接或恢复事务读取待办，避免重新借用数据库连接。
type removalReader interface {
	// QueryRow 接收 query（string，查询语句）和 args（...any，绑定参数），返回单行结果，错误延迟至 Scan。
	QueryRow(query string, args ...any) *sql.Row
}

// requireRemovalReceiptsFrom 接收 src（removalReader，当前读取范围）和 kind（string，实体类型）。
// 返回待补登或读取错误。事务内检查与后续写入使用同一快照，事务外只做快速预检。
func requireRemovalReceiptsFrom(src removalReader, kind string) error {
	var pending bool
	if err := src.QueryRow("SELECT EXISTS(SELECT 1 FROM deploy_pending_removals WHERE entity_type=?)", kind).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return ErrRemovalPending
	}
	return nil
}

// resolveInstanceDeletion 接收 ctx（context.Context，取消信号）与 id（string，实例标识），返回事务、标识冲突或登记错误。
// 本机采用冲突中的删除结果，即使记录已不存在也要传播决定。虚拟本机实例永远不能因标识碰撞进入同步。
func (s *Store) resolveInstanceDeletion(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 待办与删除在同一事务复核。与并发写入冲突时回滚，不能按旧基线删除已修改的实例。
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM deployments WHERE id=? AND trim(host_id)<>?", id, LocalHostID); err != nil {
		return err
	}
	var local bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM deployments WHERE id=?)", id).Scan(&local); err != nil {
		return err
	}
	if local {
		return errors.New("本机实例不能通过同步冲突删除")
	}
	return s.commitRemoval(tx, "deployment", id)
}
