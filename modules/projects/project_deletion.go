// 整批清理只涉及项目自己的记录。每台设备先按本机部署和编辑状态核对，再在单个事务内提交清单和身份保护。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/tp-life/workbench/syncer"
)

const projectDeletionKind = "project_deletion"

// 对象通道同时限制原文及加密后的大小。保留头部与认证开销，超限时预检不签发确认。
const maxProjectDeletionBytes = (2 << 20) - 4096

// projectDeletionDigest 接收 tx（同一项目事务）与 scope（当前成员范围），返回脱敏摘要、含凭据时的账本摘要或读取错误。
// 账本可能使用两种导出授权，第二个摘要仅供本机核对，禁止进入设备基线。按项目批量读取，避免为每个任务单独查库。
func (s *Store) projectDeletionDigest(tx *sql.Tx, scope projectScope) (string, string, error) {
	row, err := s.scanProjectSyncRow(tx.QueryRow("SELECT "+projectSyncCols+" FROM projects_items WHERE id=?", scope.ID))
	if err != nil {
		return "", "", err
	}
	hashes := make(map[string]string, len(scope.Members)+1)
	tasks, err := readTasks(tx, TaskFilter{ProjectID: scope.ID}, true)
	if err != nil {
		return "", "", err
	}
	for _, t := range tasks {
		hash, err := syncer.CanonicalHash(toTaskPayload(t))
		if err != nil {
			return "", "", err
		}
		hashes["task/"+t.ID] = hash
	}
	iterations, err := readIterations(tx, scope.ID, true)
	if err != nil {
		return "", "", err
	}
	for _, r := range iterations {
		hash, err := syncer.CanonicalHash(r.iterationPayload)
		if err != nil {
			return "", "", err
		}
		hashes["iteration/"+r.ID] = hash
	}
	requirements, err := readRequirements(tx, scope.ID, true)
	if err != nil {
		return "", "", err
	}
	for _, r := range requirements {
		hash, err := syncer.CanonicalHash(r.requirementPayload)
		if err != nil {
			return "", "", err
		}
		hashes["requirement/"+r.ID] = hash
	}
	milestones, err := readMilestones(tx, scope.ID, true)
	if err != nil {
		return "", "", err
	}
	for _, m := range milestones {
		hash, err := syncer.CanonicalHash(toMilestonePayload(m))
		if err != nil {
			return "", "", err
		}
		hashes["milestone/"+m.ID] = hash
	}
	plans, err := readProjectPlans(tx, scope.ID, true)
	if err != nil {
		return "", "", err
	}
	for _, plan := range plans {
		if plan.ProjectID != scope.ID {
			return "", "", lifecycle.ErrDeletionConflict
		}
		hash, err := syncer.CanonicalHash(plan)
		if err != nil {
			return "", "", err
		}
		hashes["release_plan/"+plan.ID()] = hash
	}
	for _, kind := range []string{"run_profile", "workflow"} {
		versions, err := readRevisions(tx, scope.ID, "", kind)
		if err != nil {
			return "", "", err
		}
		for _, version := range versions {
			hash, err := syncer.CanonicalHash(version)
			if err != nil {
				return "", "", err
			}
			hashes[kind+"/"+version.ID()] = hash
		}
	}
	if len(hashes) != len(scope.Members) {
		return "", "", lifecycle.ErrChanged
	}
	for _, m := range scope.Members {
		if hashes[m.Kind+"/"+m.ID] == "" {
			return "", "", lifecycle.ErrChanged
		}
	}
	// 项目正文含脚本与回收关系，先生成无凭据的跨设备版本，再仅替换本机账本需要的一个摘要。
	key := "project/" + scope.ID
	hashes[key], err = syncer.CanonicalHash(toProjectPayload(*row, false))
	if err != nil {
		return "", "", err
	}
	public, err := syncer.CanonicalHash(hashes)
	if err != nil {
		return "", "", err
	}
	hashes[key], err = syncer.CanonicalHash(toProjectPayload(*row, true))
	if err != nil {
		return "", "", err
	}
	full, err := syncer.CanonicalHash(hashes)
	return public, full, err
}

// prepareProjectDeletion 用 tx（预检快照）、scope（已核对范围）和 ledger（已同步摘要）生成整批保护或冲突错误。
// 单个基线受传输通道上限约束。清理前预留加密开销，避免本机提交一份其他设备无法接收的基线。
func (s *Store) prepareProjectDeletion(tx *sql.Tx, scope projectScope, ledger string) (lifecycle.ProjectDeletion, error) {
	var d lifecycle.ProjectDeletion
	if scope.Batch == nil {
		return d, lifecycle.ErrChanged
	}
	public, full, err := s.projectDeletionDigest(tx, scope)
	if err != nil {
		return d, err
	}
	if ledger != public && ledger != full {
		return d, lifecycle.ErrDeletionConflict
	}
	d = lifecycle.ProjectDeletion{Kind: "project", Version: 1, Project: scope.ID, Batch: scope.Batch.Batch, Revision: scope.Batch.Revision, Digest: public, Members: make([][2]string, 0, len(scope.Members))}
	for _, m := range scope.Members {
		d.Members = append(d.Members, [2]string{m.Kind, m.ID})
	}
	if err = d.Matches(scope.ID, scope.Batch, scope.Members, public); err != nil {
		return d, err
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > maxProjectDeletionBytes {
		return d, errProjectBaselineSize
	}
	return d, nil
}

var errProjectBaselineSize = errors.New("清理清单超过设备传输上限")

// decodeProjectDeletion 接收 raw（设备消息）及 id（归档外层身份，独立通道为空），返回有效清单或身份错误。
// 基线不会携带项目配置、脚本、仓库路径或任何部署数据。
func decodeProjectDeletion(raw []byte, id string) (lifecycle.ProjectDeletion, error) {
	var d lifecycle.ProjectDeletion
	if len(raw) > maxProjectDeletionBytes || decodePortable(raw, &d) != nil || d.Validate() != nil || (id != "" && d.Project != id) {
		return d, lifecycle.ErrInvalid
	}
	return d, nil
}

// projectDeletionRecords 按 db（连接池或事务）及 id（项目标识，空表示全部）只读导出整批保护，返回归档记录或读取错误。
// 子项索引由本机触发器重建，只导出经身份校验的不可变原件。
func projectDeletionRecords(db projectRows, id string) ([]syncer.ChangeRecord, error) {
	query := "SELECT project_id,proof FROM projects_project_deletions"
	var args []any
	if id != "" {
		query += " WHERE project_id=?"
		args = append(args, id)
	}
	rows, err := db.Query(query+" ORDER BY project_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []syncer.ChangeRecord
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		d, err := decodeProjectDeletion(raw, key)
		if err != nil {
			return nil, err
		}
		rec, err := encodeProjectRecord(projectDeletionKind, key, d)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

// putProjectDeletion 接收 tx（写入事务）和 d（已核实的整批保护），返回存储或身份冲突错误。
// 首次插入由索引触发器拒绝现存同名实体，重复恢复只允许完全相同的内容。读回索引与每个成员，防止静默漏写。
func putProjectDeletion(tx *sql.Tx, d lifecycle.ProjectDeletion) error {
	if err := d.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(raw) > maxProjectDeletionBytes {
		return errProjectBaselineSize
	}
	if _, err = tx.Exec("INSERT INTO projects_project_deletions(project_id,proof) VALUES(?,?) ON CONFLICT(project_id) DO NOTHING", d.Project, string(raw)); err != nil {
		return err
	}
	var actual string
	if err = tx.QueryRow("SELECT proof FROM projects_project_deletions WHERE project_id=?", d.Project).Scan(&actual); err != nil {
		return err
	}
	if actual != string(raw) {
		return lifecycle.ErrDeletionConflict
	}
	rows, err := tx.Query("SELECT entity_type,entity_id FROM projects_deleted_members WHERE project_id=? ORDER BY entity_type,entity_id", d.Project)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var key [2]string
		if err = rows.Scan(&key[0], &key[1]); err != nil {
			return err
		}
		if n >= len(d.Members) || key != d.Members[n] {
			return lifecycle.ErrDeletionConflict
		}
		n++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if n != len(d.Members) {
		return lifecycle.ErrDeletionConflict
	}
	return nil
}

// consumeProjectDeletion 在 tx（调用者事务）内核对 ctx、d（整批保护）、required（本机确认）和 blocked（未决身份集合）。
// 返回本次真实删除清单或读取、版本、计数错误。没有正文的首次接入只建立身份保护，不能删除任何独立记录。
func (s *Store) consumeProjectDeletion(ctx context.Context, tx *sql.Tx, d lifecycle.ProjectDeletion, required bool, blocked map[[2]string]bool) ([]removalChange, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if blocked[[2]string{"project", d.Project}] {
		return nil, lifecycle.ErrDeletionConflict
	}
	for _, key := range d.Members {
		if blocked[key] {
			return nil, lifecycle.ErrDeletionConflict
		}
	}
	scope, err := s.scope(ctx, tx, d.Project)
	if errors.Is(err, ErrNotFound) && !required {
		return nil, putProjectDeletion(tx, d)
	}
	if err != nil {
		return nil, err
	}
	if len(scope.Unregistered) > 0 {
		return nil, lifecycle.ErrChanged
	}
	public, _, err := s.projectDeletionDigest(tx, scope)
	if err != nil {
		return nil, err
	}
	if err = d.Matches(scope.ID, scope.Batch, scope.Members, public); err != nil {
		return nil, err
	}
	at := time.Now().UTC()
	changes, err := deleteEnumeratedChildren(tx, d.Project, at)
	if err != nil {
		return nil, err
	}
	if len(changes) != len(d.Members) {
		return nil, lifecycle.ErrChanged
	}
	// 枚举按删除依赖排序，基线按身份排序。每一项都必须匹配，不能用相同数量抵消标识替换。
	expected := make(map[[2]string]bool, len(d.Members))
	for _, key := range d.Members {
		expected[key] = true
	}
	for _, c := range changes {
		key := [2]string{c.kind, c.id}
		if !expected[key] || !c.deleted {
			return nil, lifecycle.ErrChanged
		}
		delete(expected, key)
	}
	// 显式检查本项目没有剩余子项，防止触发器插入的新记录被父项外键静默带走。
	result, err := tx.ExecContext(ctx, `DELETE FROM projects_items WHERE id=?1 AND recycled_at IS NOT NULL AND recycle_pending_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_milestones WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_iterations WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_requirements WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_workflows WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_run_profiles WHERE project_id=?1)
 AND NOT EXISTS(SELECT 1 FROM projects_release_plans WHERE project_id=?1)`, d.Project)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, lifecycle.ErrChanged
	}
	if err = verifyRemoved(tx, "project", d.Project); err != nil {
		return nil, err
	}
	if err = putProjectDeletion(tx, d); err != nil {
		return nil, err
	}
	return append(changes, removalChange{kind: "project", id: d.Project, deleted: true, at: at}), nil
}

// retiredByProject 接收 db（连接或事务）、kind、id（原始身份），返回整批清理标志或查询错误。
// 在父记录已消失的情况下仍按成员索引判断迟到消息，不把其他项目的未知子项误报为已清理。
func retiredByProject(db projectSyncDB, kind, id string) (bool, error) {
	var gone bool
	var err error
	if kind == "project" {
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_project_deletions WHERE project_id=?)", id).Scan(&gone)
	} else {
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type=? AND entity_id=?)", kind, id).Scan(&gone)
	}
	return gone, err
}
