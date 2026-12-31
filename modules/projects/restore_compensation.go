// 跨所有者恢复的条件补偿只处理本模块拥有的既有记录。保留中断标记，不能据此宣称部署或同步账本已完成。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// captureCommitted 接收 ctx（恢复上下文）、tx（写入事务）与 s（当前会话），返回读取错误或 nil。
// 只记便携摘要。新增项可能已被其他模块或本机文件引用，缺少独立删除授权时不能用删除来自动补偿。
func (a *ProjectsAdapter) captureCommitted(ctx context.Context, tx *sql.Tx, s *restoreSession) error {
	rows, err := a.exportRecords(ctx, tx, syncer.ExportOpts{IncludeCredentials: true}, nil)
	if err != nil {
		return errors.New("无法复核项目事务，已停止恢复")
	}
	if len(rows) != len(s.owned) {
		return nil
	}
	post := make(map[recovery.Key]string, len(rows))
	for _, row := range rows {
		k := recovery.Key{Kind: row.EntityType, ID: row.EntityID}
		if s.owned[k] == "" {
			return nil
		}
		post[k] = row.Hash
	}
	s.committed = post
	return nil
}

// deploymentFailure 接收 ctx（请求上下文）、s（可选保护会话）、res（已提交统计）、n 和 total（部署回执与预期数量）及 cause（下游错误）。
// 返回实际仍保留的提交统计和错误。仅部署未报告任何成功且具备可复核的完整原件时尝试补偿，永不自动重试部署。
func (a *ProjectsAdapter) deploymentFailure(ctx context.Context, s *restoreSession, res syncer.RestoreResult, n, total int, cause error) (syncer.RestoreResult, error) {
	if cause == nil {
		cause = errors.New("部署恢复数量不符")
	}
	if s == nil || s.checkpoint == "" {
		return res, fmt.Errorf("项目数据已提交，部署恢复失败（%d/%d）：%w", n, total, cause)
	}
	if n == 0 && s.committed != nil {
		// 客户端断开也应尝试恢复刚写入的本机内容。保留请求身份并限制补偿时长，超时或锁冲突时由用户重新核对。
		op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := a.compensateProjects(op, s); err == nil {
			res.Restored = 0
			return res, fmt.Errorf("部署恢复失败（%d/%d），项目已还原到写入前，项目同步仍暂停，请重新核对：%w", n, total, cause)
		}
	}
	return res, fmt.Errorf("项目数据已提交，部署恢复未完成（%d/%d），已暂停同步，请核对本机安全副本：%w", n, total, cause)
}

// compensateProjects 接收 ctx（有时限的补偿上下文）与 s（绑定的保护会话），返回版本、认证或写入错误。
// 先在事务外重读认证原件。事务内确认本批标识与全部提交摘要，按依赖顺序仅还原本批改动的记录，最后逐行核对原始摘要。
// 不恢复进程或本机路径，不调用其他所有者，也不登记出站。任何差异都使整个补偿事务回滚。
func (a *ProjectsAdapter) compensateProjects(ctx context.Context, s *restoreSession) error {
	rows, err := s.readGuard(ctx)
	if err != nil {
		return errRestorePending
	}
	byKind := map[string][]syncer.ChangeRecord{}
	seen := make(snapshotIndex, len(s.owned))
	for _, row := range rows {
		if row.EntityType == "deployment" || row.EntityType == "deploy_environment" {
			continue
		}
		k := recovery.Key{Kind: row.EntityType, ID: row.EntityID}
		// 与保护时相同，必须在事务外复查原始字段和摘要。重复键经规范化后可能产生同一摘要，
		// 不能以此替代原件检查。外部所有者的记录不参与本机补偿，也不能补足缺失的项目行。
		if ctx.Err() != nil || row.Deleted || row.EntityType == "git_account" || seen.check(row, false) != nil || row.Hash != s.owned[k] {
			return errRestorePending
		}
		if row.Hash != s.committed[k] {
			byKind[row.EntityType] = append(byKind[row.EntityType], row)
		}
	}
	if len(seen) != len(s.owned) {
		return errRestorePending
	}
	tx, err := a.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var checkpoint string
	if err := tx.QueryRow("SELECT checkpoint FROM projects_restore_pending WHERE singleton=1").Scan(&checkpoint); err != nil || checkpoint != s.checkpoint {
		return errRestorePending
	}
	if err := a.checkRestoreBaseline(ctx, tx, s.committed); err != nil {
		return err
	}
	for _, kind := range []string{"group", "project", "release_plan", "run_profile", "workflow", "milestone", "iteration", "requirement", "task"} {
		for _, row := range byKind[kind] {
			// 此处仅允许还原本次写入前的原机凭据，已核对本机密文和原始摘要，不读取远端载荷。
			if err := a.st.restoreRecord(tx, row, true); err != nil {
				return err
			}
		}
	}
	if err := a.checkRestoreBaseline(ctx, tx, s.owned); err != nil {
		return err
	}
	return tx.Commit()
}
