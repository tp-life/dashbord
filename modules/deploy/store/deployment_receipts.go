// 部署配置和已确认版本沿用 projects/deployment 同步。待登记时间只服务本机崩溃恢复，永不进入便携投影。
package deploystore

import (
	"errors"
	"time"

	"dashbord/modules/hostkit/syncledger"
)

// ErrDeploymentPending 说明业务变更已经提交。上层可以报告同步滞后，不能据此重放发布或回滚。
var ErrDeploymentPending = errors.New("部署实例已保存到本机，请检查存储后重启补登同步记录")

// registerDeployment 接收 id（string，远端实例标识）与 at（time.Time，本次配置写入时间）。
// 返回登记错误。业务事务已经释放连接，和删除共用登记锁，避免先完成的墓碑被迟到的旧更新重新标脏。
func (s *Store) registerDeployment(id string, at time.Time) error {
	removalReceiptMu.Lock()
	defer removalReceiptMu.Unlock()
	if err := s.flushDeployment(id, at, nil); err != nil {
		return ErrDeploymentPending
	}
	return nil
}

// flushDeployment 接收 id（string，实例标识）、at（time.Time，待办时间）与 receipts（*syncledger.Receipts，可选启动账本）。
// 返回查询、登记或确认错误。调用方持登记锁。新编辑替换旧待办，主动删除以同一业务事务中的墓碑接管出站。
func (s *Store) flushDeployment(id string, at time.Time, receipts *syncledger.Receipts) error {
	var current bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM deployments WHERE id=? AND sync_pending_at=? AND trim(host_id)<>?)", id, at, LocalHostID).Scan(&current); err != nil || !current {
		return err
	}
	recorded, err := receipts.Contains("deployment", id, false, at)
	if err != nil {
		return err
	}
	if !recorded {
		if err = s.wb.RecordSyncChange(SyncModProjects, "deployment", id, false); err != nil {
			return err
		}
	}
	// 只清除本次提交的待办。若已有新编辑或已删除，零行命中表示旧回执已经失效。
	_, err = s.db.Exec("UPDATE deployments SET sync_pending_at=NULL WHERE id=? AND sync_pending_at=?", id, at)
	return err
}

// recoverDeploymentWrites 无参数，返回未完成登记的读取或补登错误。调用方持登记锁，先释放游标再读账本。
// 启动仅恢复同步意图，不解密业务正文、不触发部署和发布。单项失败保留待办，其余实例继续处理。
func (s *Store) recoverDeploymentWrites() error {
	rows, err := s.db.Query("SELECT id,sync_pending_at FROM deployments WHERE sync_pending_at IS NOT NULL AND trim(host_id)<>? ORDER BY sync_pending_at,id", LocalHostID)
	if err != nil {
		return err
	}
	defer rows.Close()
	// 按待办时间和标识恢复，避免多次启动以不同顺序分配逻辑时钟。
	type write struct {
		id string
		at time.Time
	}
	var pending []write
	for rows.Next() {
		var id string
		var at time.Time
		if err = rows.Scan(&id, &at); err != nil {
			return err
		}
		pending = append(pending, write{id, at})
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil || len(pending) == 0 {
		return err
	}
	receipts, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range pending {
		failed = errors.Join(failed, s.flushDeployment(entry.id, entry.at, receipts))
	}
	return failed
}

// requireDeploymentReceipts 接收 src（removalReader，连接池或当前事务），返回待登记或查询错误。
// 使用同一读取范围检查实例变更和删除。缺少标脏回执时不能让远端旧记录或恢复基线覆盖本机资料。
func requireDeploymentReceipts(src removalReader) error {
	if err := requireRemovalReceiptsFrom(src, "deployment"); err != nil {
		return err
	}
	var pending bool
	if err := src.QueryRow("SELECT EXISTS(SELECT 1 FROM deployments WHERE sync_pending_at IS NOT NULL) OR EXISTS(SELECT 1 FROM deploy_environments WHERE sync_pending_at IS NOT NULL)").Scan(&pending); err != nil {
		return err
	}
	if pending {
		return ErrDeploymentPending
	}
	return nil
}
