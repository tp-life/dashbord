// 部署环境使用 projects 兼容分区独立出站。一个环境一条记录，实例仅存弱引用，项目与实例缺席不妨碍恢复定义。
package deploystore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/hostkit/syncledger"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// registerEnvironment 接收 id（环境键）和 at（提交时间），返回出站登记错误。业务提交后再取共享登记锁，避免单连接数据库自锁。
func (s *Store) registerEnvironment(id string, at time.Time) error {
	removalReceiptMu.Lock()
	defer removalReceiptMu.Unlock()
	if s.flushEnvironment(id, at, nil) != nil {
		return errEnvironmentPending
	}
	return nil
}

// flushEnvironment 接收 id（环境键）、at（待办时间）和 ledger（重启时的账本快照，可空），返回查询、登记或清除错误。
// 只清除当前版本，迟到的旧回执不得吞掉并发更名。调用者持有登记锁。
func (s *Store) flushEnvironment(id string, at time.Time, ledger *syncledger.Receipts) error {
	var current bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM deploy_environments WHERE id=? AND sync_pending_at=?)", id, at).Scan(&current); err != nil || !current {
		return err
	}
	registered, err := ledger.Contains(environmentKind, id, false, at)
	if err != nil {
		return err
	}
	if !registered {
		if err = s.wb.RecordSyncChange(SyncModProjects, environmentKind, id, false); err != nil {
			return err
		}
	}
	_, err = s.db.Exec("UPDATE deploy_environments SET sync_pending_at=NULL WHERE id=? AND sync_pending_at=?", id, at)
	return err
}

// recoverEnvironmentWrites 无参数，返回启动补登错误。先关闭游标再读内核账本，同一连接不做嵌套查询，不触发部署。
func (s *Store) recoverEnvironmentWrites() error {
	rows, err := s.db.Query("SELECT id,sync_pending_at FROM deploy_environments WHERE sync_pending_at IS NOT NULL ORDER BY sync_pending_at,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		id string
		at time.Time
	}
	var entries []pending
	for rows.Next() {
		var item pending
		if err = rows.Scan(&item.id, &item.at); err != nil {
			return err
		}
		entries = append(entries, item)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil || len(entries) == 0 {
		return err
	}
	ledger, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	var failed error
	for _, item := range entries {
		failed = errors.Join(failed, s.flushEnvironment(item.id, item.at, ledger))
	}
	return failed
}

// environmentRecord 接收 e（已校验定义），返回规范化的同步记录，无异常。定义只有稳定标识、名称和风险，无凭据或机器信息。
func environmentRecord(e delivery.Environment) syncer.ChangeRecord {
	payload, hash := syncer.MarshalAndHash(e)
	return syncer.ChangeRecord{EntityType: environmentKind, EntityID: e.ID, Payload: payload, Hash: hash}
}

// decodeEnvironment 接收 rec（同步或备份信封），返回合法定义或身份错误。旧端和未知来源不得凭名称推断内置风险。
func decodeEnvironment(rec syncer.ChangeRecord) (delivery.Environment, error) {
	var e delivery.Environment
	if rec.EntityType != environmentKind || rec.Deleted || json.Unmarshal(rec.Payload, &e) != nil || e.ID != rec.EntityID {
		return e, errEnvironmentChanged
	}
	return e, validateEnvironment(e)
}

// ExportEnvironmentV1 接收 ctx（导出请求）和 id（稳定标识），返回一条环境或读取错误。未编辑的默认项无持久行，不制造远端墓碑。
func (b *DeploymentSyncV1) ExportEnvironmentV1(ctx context.Context, id string) (*syncer.ChangeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validEnvironmentID(id) {
		return nil, errEnvironmentChanged
	}
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return nil, err
	}
	rows, err := readEnvironments(b.st.db, "", id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	rec := environmentRecord(rows[0])
	return &rec, nil
}

// applyEnvironment 接收 ctx（上下文）、rec（远端定义）、base（共同基线）、opts（本轮同步选项），返回合入回执或错误。
// 目前仅可创建和更名。删除不是合法的定义操作，避免远端移除风险分类。独立环境的并发改名由内核按本地脏时钟裁决。
func (b *DeploymentSyncV1) applyEnvironment(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	e, err := decodeEnvironment(rec)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	done, err := b.st.BeginDeploymentOperation()
	if errors.Is(err, ErrDeploymentRestoring) {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	defer done()
	tx, err := b.st.db.BeginTx(ctx, nil)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: environmentKind, Rec: rec, Base: base, Opts: opts,
		// 无参回调返回同一事务中的本地定义、摘要及冲突标签，损坏数据不按缺失处理。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			rows, err := readEnvironments(tx, "", rec.EntityID)
			if err != nil || len(rows) == 0 {
				return false, "", nil, "", err
			}
			local := environmentRecord(rows[0])
			return true, local.Hash, local.Payload, rows[0].Name, nil
		},
		// 无参返回远端展示名称，无错误，不泄露部署路径。
		RemoteLabel: func() string { return e.Name },
		// 无参回调返回远端胜出后的写入状态及错误。空待办保证合入不回环。
		ApplyRemote: func() (bool, error) { err := putEnvironment(tx, e, nil); return err == nil, err },
		// 无参删除一律拒绝，不能让未知协议取消人工确认约束。
		DeleteLocal: func() error { return errEnvironmentChanged },
	})
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return syncer.ApplyResult{}, err
	}
	return result, nil
}

// ResolveEnvironmentV1 接收 ctx（用户请求）、id（环境键）、deleted（是否删除）、payload（选中定义），返回本机保存或登记错误。
// 用户解决冲突是新的本机意图，单事务保存待办，不能依赖项目或主机已同步到达。
func (b *DeploymentSyncV1) ResolveEnvironmentV1(ctx context.Context, id string, deleted bool, payload json.RawMessage) error {
	e, err := decodeEnvironment(syncer.ChangeRecord{EntityType: environmentKind, EntityID: id, Deleted: deleted, Payload: payload})
	if err != nil {
		return err
	}
	finish, err := b.st.BeginDeploymentOperation()
	if err != nil {
		return err
	}
	defer finish()
	tx, err := b.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	at := time.Now().UTC()
	if err = putEnvironment(tx, e, &at); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return b.st.registerEnvironment(id, at)
}
