// 项目组清理只解除项目上的原组引用，保留项目、仓库与所有子项。项目和组仍分别通过 projects 同步。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/tp-life/workbench/syncer"
)

// groupCleanupScope 只在当前请求持有身份与摘要。授权不同会导致项目摘要不同，两个版本都只用于本机账本核对。
type groupCleanupScope struct {
	state        *lifecycle.State
	proof        lifecycle.PlanDeletion
	owned        map[[2]string]bool
	pending      [][2]string
	public, full string
}

// groupScope 接收 tx（读快照或提交事务）和 target（组与解散批次），返回原始范围、摘要或版本及读取错误。
// 直接遍历实际引用，不依赖活动列表。与项目本身清理采用相同的便携字段，不将本机路径和运行态纳入确认。
func (s *Store) groupScope(tx *sql.Tx, target cleanupTarget) (*groupCleanupScope, error) {
	local, err := localPlan(tx, "group", target.id)
	if err != nil {
		return nil, err
	}
	if local == nil || local.life == nil || local.life.RecycledAt == nil || local.life.Batch != target.batch {
		return nil, lifecycle.ErrChanged
	}
	rec, err := local.record(local.life)
	if err != nil {
		return nil, err
	}
	scope := &groupCleanupScope{
		state: local.life,
		proof: lifecycle.PlanDeletion{Version: 1, Kind: "group", ID: target.id, Batch: target.batch, Revision: local.life.Revision, Hash: rec.Hash},
		owned: map[[2]string]bool{{"group", target.id}: true},
	}
	// 待登记写入还未必出现在账本，必须在同一业务快照中额外核对。关闭游标后才进行下一条查询。
	rows, err := tx.Query(`SELECT 'group',id FROM projects_groups WHERE id=?1 AND recycle_pending_at IS NOT NULL
	 UNION ALL SELECT 'project',id FROM projects_items WHERE group_id=?1 AND recycle_pending_at IS NOT NULL`, target.id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var key [2]string
		if err = rows.Scan(&key[0], &key[1]); err != nil {
			rows.Close()
			return nil, err
		}
		scope.pending = append(scope.pending, key)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = tx.Query("SELECT "+projectSyncCols+" FROM projects_items WHERE group_id=? ORDER BY id", target.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	public := map[string]string{"group/" + target.id: rec.Hash}
	full := map[string]string{"group/" + target.id: rec.Hash}
	for rows.Next() {
		row, err := s.scanProjectSyncRow(rows)
		if err != nil {
			return nil, err
		}
		scope.owned[[2]string{"project", row.ID}] = true
		key := "project/" + row.ID
		public[key], err = syncer.CanonicalHash(toProjectPayload(*row, false))
		if err != nil {
			return nil, err
		}
		full[key], err = syncer.CanonicalHash(toProjectPayload(*row, true))
		if err != nil {
			return nil, err
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	scope.public, err = syncer.CanonicalHash(public)
	if err != nil {
		return nil, err
	}
	scope.full, err = syncer.CanonicalHash(full)
	return scope, err
}

// groupEvidence 接收 ctx（请求上下文）与 target（解散目标），返回业务快照、账本及错误。
// 业务快照和同步账本可能共用单连接。先显式释放事务，网络调用期间也不持有数据库锁。
func (s *Store) groupEvidence(ctx context.Context, target cleanupTarget) (*groupCleanupScope, scopeLedger, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, scopeLedger{}, err
	}
	scope, err := s.groupScope(tx, target)
	if err = errors.Join(err, tx.Rollback()); err != nil {
		return nil, scopeLedger{}, err
	}
	ledger, err := s.ownedLedger(ctx, scope.owned, scope.pending)
	return scope, ledger, err
}

// groupCleanupPreview 接收 ctx（预检上下文）和 target（解散组与批次），返回只读清单或并发、账本错误。
// 回执读取前后重新核对，任何成员改组都会改变集合摘要。到期只提示，不代替用户授权。
func (m *Module) groupCleanupPreview(ctx context.Context, target cleanupTarget) (cleanupSummary, error) {
	var out cleanupSummary
	s := m.st
	before, ledger, err := s.groupEvidence(ctx, target)
	if err != nil {
		return out, err
	}
	port := s.peerPort()
	restoring := s.restoring.Load()
	out.Peers = port.peerEvidence(ctx, target.id, ledger.Digest, "group")
	scope, after, err := s.groupEvidence(ctx, target)
	if err != nil {
		return out, err
	}
	if before.public != scope.public || before.full != scope.full || ledger != after {
		return out, lifecycle.ErrChanged
	}
	_, checkpoint, err := s.pendingRestore(ctx)
	if err != nil {
		return out, err
	}
	out.Expires = *scope.state.ExpiresAt
	out.Affected = len(scope.owned)
	out.Detach = out.Affected - 1
	out.Pending, out.Conflicts, out.Unconfirmed = ledger.Pending, ledger.Conflicts, ledger.Unconfirmed
	// 仅凭账本与回执一致不能排除刚落盘的修改。没有匹配的当前正文时要求先同步。
	if out.Unconfirmed == 0 && ledger.Digest != scope.public && ledger.Digest != scope.full {
		out.Unconfirmed++
	}
	facts := lifecycle.CleanupFacts{
		Kind: "group", State: scope.state, Batch: target.batch, Peers: out.Peers,
		Recovering: restoring || s.restoring.Load() || checkpoint != "",
		SyncPaused: m.syncPaused || port.ready == nil || port.ready() != nil,
		Pending:    out.Pending, Conflicts: out.Conflicts, Unconfirmed: out.Unconfirmed,
	}
	out.Assessment, err = facts.Assess(time.Now().UTC())
	if err != nil || len(out.Blockers) != 0 {
		return out, err
	}
	out.groupScope, out.deletion, out.ledgerHash = scope, scope.proof, ledger.Digest
	out.Confirmation, err = syncer.CanonicalHash([]any{scope.public, ledger.Digest, out.Peers, scope.proof})
	return out, err
}

// commitGroupCleanup 接收 ctx（请求上下文）和 report（服务端再次预检的清单），返回过期、事务或补登记错误。
// 调用方已取得独占写窗口和删除登记锁。先重读账本，再在单个写事务中比较真实正文，防止过期确认扩大解绑范围。
func (s *Store) commitGroupCleanup(ctx context.Context, report cleanupSummary) error {
	scope := report.groupScope
	if scope == nil || !scope.proof.Same(report.deletion) || report.ledgerHash == "" {
		return lifecycle.ErrChanged
	}
	if _, pending, err := s.pendingRestore(ctx); err != nil || pending != "" {
		return errProjectRestoring
	}
	ledger, err := s.ownedLedger(ctx, scope.owned, nil)
	if err != nil {
		return err
	}
	if ledger.Digest != report.ledgerHash || ledger.Pending != 0 || ledger.Conflicts != 0 || ledger.Unconfirmed != 0 {
		return lifecycle.ErrChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := s.groupScope(tx, cleanupTarget{kind: "group", id: scope.proof.ID, batch: scope.proof.Batch})
	if err != nil {
		return err
	}
	if current.public != scope.public || current.full != scope.full || len(current.pending) != 0 {
		return lifecycle.ErrChanged
	}
	changes, err := consumeDeletion(tx, scope.proof, true, nil)
	if err != nil {
		return err
	}
	if len(changes) != report.Affected {
		return lifecycle.ErrChanged
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 事务已提交，断开请求也必须继续登记。项目沿用原回执，组墓碑由永久基线上的本机标记补登。
	var failed error
	for _, c := range changes {
		if c.kind == "project" {
			// 首次提交不扫描既有账本。按原时间和生命周期限定确认，防止迟到的回执覆盖新编辑。
			item := recycleReceipt{kind: c.kind, id: c.id, at: c.at}
			if err = s.db.QueryRow("SELECT lifecycle_json FROM projects_items WHERE id=? AND recycle_pending_at=?", c.id, c.at).Scan(&item.raw); err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			failed = errors.Join(failed, s.flushRecycle(item, nil))
		} else {
			failed = errors.Join(failed, s.flushGroupDeletion(c.id, c.at, nil))
		}
	}
	if failed != nil {
		return errors.Join(errRemovalPending, failed)
	}
	return nil
}
