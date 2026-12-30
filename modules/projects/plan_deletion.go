// 项目及其成员的墓碑按原身份走普通同步。删除基线属于同一模块的协议元数据，独立保存，防止日志压缩和账本恢复丢失保护。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/tp-life/workbench/syncer"
)

const (
	groupDeletionKind       = "group_deletion"
	taskDeletionKind        = "task_deletion"
	iterationDeletionKind   = "iteration_deletion"
	requirementDeletionKind = "requirement_deletion"
	milestoneDeletionKind   = "milestone_deletion"
)

// isPlanDeletion 接收 kind（备份实体类型），返回是否为项目或计划清理基线，无错误。未知类型不能借后缀绕过协议识别。
func isPlanDeletion(kind string) bool {
	return kind == groupDeletionKind || kind == projectDeletionKind || kind == taskDeletionKind || kind == iterationDeletionKind || kind == requirementDeletionKind || kind == milestoneDeletionKind
}

// decodeDeletion 接收 raw（基线消息）和 kind、id（外层实体类型及标识，独立通道为空），返回校验后的版本或身份错误。
// 元数据没有正文。不允许将一个对象的基线改名后套到另一个对象。
func decodeDeletion(raw []byte, kind, id string) (lifecycle.PlanDeletion, error) {
	var d lifecycle.PlanDeletion
	if decodePortable(raw, &d) != nil || d.Validate() != nil || (id != "" && d.ID != id) || (kind != "" && d.Kind != kind) {
		return d, lifecycle.ErrInvalid
	}
	return d, nil
}

// deletionRecords 以 db（连接池或事务）和 kind、id（备份类型和原始标识，空表示全部）读取备份用的基线记录。
// 返回按稳定标识排序的记录或首个读取错误。单条导出用主键查找，不需要加载所有已删除任务。
func deletionRecords(db projectRows, kind, id string) ([]syncer.ChangeRecord, error) {
	if kind == projectDeletionKind {
		return projectDeletionRecords(db, id)
	}
	query := "SELECT entity_type,entity_id,proof FROM projects_individual_deletions"
	var args []any
	if id != "" {
		query += " WHERE entity_type=? AND entity_id=?"
		args = append(args, strings.TrimSuffix(kind, "_deletion"), id)
	}
	rows, err := db.Query(query+" ORDER BY entity_type,entity_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []syncer.ChangeRecord
	for rows.Next() {
		var entity, key string
		var raw []byte
		if err := rows.Scan(&entity, &key, &raw); err != nil {
			return nil, err
		}
		d, err := decodeDeletion(raw, entity, key)
		if err != nil {
			return nil, err
		}
		rec, err := encodeProjectRecord(entity+"_deletion", key, d)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if kind != "" {
		return out, nil
	}
	// 单连接宿主需要先释放上一个游标，再读取项目级基线。单条导出不能带入无关记录。
	projects, err := projectDeletionRecords(db, "")
	if err != nil {
		return nil, err
	}
	return append(out, projects...), nil
}

// putDeletion 接收 tx（调用者写事务）和 d（已核对的删除事实），返回存储或版本冲突错误。
// 只允许插入或完全相同的重放。触发器阻止对仍有正文的记录添加标志，读回防止静默跳过。
func putDeletion(tx *sql.Tx, d lifecycle.PlanDeletion) error {
	if err := d.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	// 组表附带仅本机持有的墓碑待登记时间。远端与备份只写可移植基线，绝不回填该时间。
	if d.Kind == "group" {
		_, err = tx.Exec("INSERT INTO projects_group_deletions(entity_id,proof) VALUES(?,?) ON CONFLICT(entity_id) DO NOTHING", d.ID, string(raw))
	} else {
		_, err = tx.Exec("INSERT INTO projects_plan_deletions(entity_type,entity_id,proof) VALUES(?,?,?) ON CONFLICT(entity_type,entity_id) DO NOTHING", d.Kind, d.ID, string(raw))
	}
	if err != nil {
		return err
	}
	var stored string
	if err = tx.QueryRow("SELECT proof FROM projects_individual_deletions WHERE entity_type=? AND entity_id=?", d.Kind, d.ID).Scan(&stored); err != nil {
		return err
	}
	if stored != string(raw) {
		return lifecycle.ErrDeletionConflict
	}
	return nil
}

// consumeDeletion 接收 tx（业务事务）、d（已确认的清理基线）、required（本机操作必须有正文）和 blocked（本机未决修改）。
// 返回本次实际修改清单或版本、关联、持久化错误。仅本机主动操作登记清单，远端使用清单判断是否刷新。
func consumeDeletion(tx *sql.Tx, d lifecycle.PlanDeletion, required bool, blocked map[[2]string]bool) ([]removalChange, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if blocked[[2]string{d.Kind, d.ID}] {
		return nil, lifecycle.ErrDeletionConflict
	}
	if d.Kind == "group" {
		return consumeGroupDeletion(tx, d, required, blocked)
	}
	local, err := localPlan(tx, d.Kind, d.ID)
	if err != nil {
		return nil, err
	}
	if local == nil {
		if required {
			return nil, lifecycle.ErrChanged
		}
		return nil, putDeletion(tx, d)
	}
	rec, err := local.record(local.life)
	if err != nil {
		return nil, err
	}
	// 当本地仍有旧正文时，核对保留的号码集合与其完全一致，避免错误凭证占用无关编号。
	if len(d.TaskNumbers) > 0 && !slices.Equal(d.TaskNumbers, local.task.PreviousNumbers.Merge([]int{local.task.Number})) {
		return nil, lifecycle.ErrDeletionConflict
	}
	if err = d.Matches(local.project, local.kind, local.id, local.life, rec.Hash); err != nil {
		return nil, err
	}
	at := time.Now().UTC()
	var changes []removalChange
	if d.Kind == "milestone" {
		// 先显式解绑并核对计数。在同一事务中发现任何独立修改就回滚，不能让外键级联绕开任务的同步登记。
		ids, err := detachMilestone(tx, d.ID, at)
		if err != nil {
			return nil, err
		}
		digest, err := syncer.CanonicalHash(ids)
		if err != nil {
			return nil, err
		}
		if digest != d.Links {
			return nil, lifecycle.ErrDeletionConflict
		}
		for _, id := range ids {
			if blocked[[2]string{"task", id}] {
				return nil, lifecycle.ErrDeletionConflict
			}
			changes = append(changes, removalChange{kind: "task", id: id, at: at})
		}
	}
	// 表名只由已知类型映射。父项目已隐藏或本机尚未完成回收登记时禁止改变已确认的批次。
	table, err := recycleTable(d.Kind)
	if err != nil {
		return nil, err
	}
	result, err := tx.Exec("DELETE FROM "+table+` WHERE id=? AND project_id=? AND recycle_pending_at IS NULL
 AND project_id IN (SELECT id FROM projects_live_items WHERE recycle_pending_at IS NULL)`, d.ID, d.Project)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, lifecycle.ErrDeletionConflict
	}
	if err = verifyRemoved(tx, d.Kind, d.ID); err != nil {
		return nil, err
	}
	if err = putDeletion(tx, d); err != nil {
		return nil, err
	}
	return append(changes, removalChange{kind: d.Kind, id: d.ID, deleted: true, at: at}), nil
}

// DatasetBaselinesV1 接收 ctx（同步请求），返回所有不可变的协议元数据或读取错误。恢复与未登记期间拒绝发布。
// 只在普通同步拉取之前交给宿主加密通道，旧端读取不到。记录无时间戳，内容相同不重复上传。
func (a *registeredProjectsAdapter) DatasetBaselinesV1(ctx context.Context) ([][]byte, error) {
	// 与清理确认共用本机锁，释放后才访问对象存储。防止本轮读不到基线却推送刚登记的墓碑。
	a.st.removalMu.Lock()
	defer a.st.removalMu.Unlock()
	if err := a.requireRestoreComplete(ctx); err != nil {
		return nil, err
	}
	if err := a.st.requireRemovalReceipts(); err != nil {
		return nil, err
	}
	rows, err := deletionRecords(a.st.db, "", "")
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Payload)
	}
	return out, ctx.Err()
}

// splitDeletions 接收 incoming（已认证的基线消息），返回单项和整批两组已校验的指令或版本错误。
// 先识别全部协议，再进入业务事务。独立单项可能早于整批清理发生，不能按对象存储的列举顺序决定执行顺序。
func splitDeletions(incoming [][]byte) ([]lifecycle.PlanDeletion, []lifecycle.ProjectDeletion, error) {
	var plans []lifecycle.PlanDeletion
	var projects []lifecycle.ProjectDeletion
	for _, raw := range incoming {
		var header struct {
			Kind string `json:"entity_type"`
		}
		if json.Unmarshal(raw, &header) != nil {
			return nil, nil, lifecycle.ErrInvalid
		}
		if header.Kind == "project" {
			d, err := decodeProjectDeletion(raw, "")
			if err != nil {
				return nil, nil, err
			}
			projects = append(projects, d)
		} else {
			d, err := decodeDeletion(raw, "", "")
			if err != nil {
				return nil, nil, err
			}
			plans = append(plans, d)
		}
	}
	return plans, projects, nil
}

// IsDatasetBaselineConflictV1 接收 err（合入错误），返回是否已确认本机状态与永久清理冲突，无副作用。
// 只认领域错误及其包装。格式不兼容、账本不可读和提交结果不明时，不能承诺已经保留本机内容。
func (a *registeredProjectsAdapter) IsDatasetBaselineConflictV1(err error) bool {
	return errors.Is(err, lifecycle.ErrDeletionConflict)
}

// MergeDatasetBaselinesV1 接收 ctx（同步请求）及 incoming（本机尚未持有的已认证消息），返回是否更新正文及错误。
// 在业务事务外读取账本，事务内复查记录与版本。存在未上传的计划项、冲突副本或无法确认的本机内容时整批停止。
// 远端处理不登记出站，也不触发部署或其他业务模块的删除流程。
func (a *registeredProjectsAdapter) MergeDatasetBaselinesV1(ctx context.Context, incoming [][]byte) (bool, error) {
	if len(incoming) == 0 {
		return false, nil
	}
	s := a.st
	if err := s.beginCleanupWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	if err := a.requireRestoreComplete(ctx); err != nil {
		return false, err
	}
	if err := s.requireRemovalReceipts(); err != nil {
		return false, err
	}
	plans, projects, err := splitDeletions(incoming)
	if err != nil {
		return false, err
	}
	// 先确认原项目已回收，再到部署所有者核对本机状态。冷启动没有项目正文时仅登记保护，
	// 后续事务若发现核对期间新增了正文，必须停止，不得借用这个免检结论删除它。
	absent := map[string]bool{}
	for _, d := range projects {
		var recycled bool
		err = s.db.QueryRowContext(ctx, "SELECT recycled_at IS NOT NULL FROM projects_items WHERE id=?", d.Project).Scan(&recycled)
		if errors.Is(err, sql.ErrNoRows) {
			absent[d.Project] = true
			continue
		}
		if err != nil {
			return false, err
		}
		if !recycled {
			return false, lifecycle.ErrDeletionConflict
		}
		// 无法读取部署摘要时同样停止清理，但不能据此断言设备上确有冲突。
		if err := a.owner.checkProjectPurge(ctx, d.Project); err != nil {
			return false, err
		}
	}
	blocked := map[[2]string]bool{}
	pending, err := s.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		return false, err
	}
	for _, it := range pending {
		blocked[[2]string{it.EntityType, it.EntityID}] = true
	}
	conflicts, err := s.requiredConflicts(ctx)
	if err != nil {
		return false, err
	}
	for _, it := range conflicts {
		blocked[[2]string{it.EntityType, it.EntityID}] = true
		blocked[[2]string{it.EntityType, it.CopyID}] = true
	}
	states, err := s.wb.ListSyncStates(SyncModProjects)
	if err != nil {
		return false, err
	}
	for _, it := range states {
		if it.LocalDirty {
			blocked[[2]string{it.EntityType, it.EntityID}] = true
		}
	}
	// 新组或新成员可能仅写入出站队列，尚未建立同步状态。远端清理不得把这段窗口误判为没有本地修改。
	// 在业务事务外读取，避免与同连接池的账本嵌套。仅在收到组凭证时增加这次扫描。
	for _, d := range plans {
		if d.Kind != "group" {
			continue
		}
		pending, err := s.wb.ListSyncOutbox(SyncModProjects)
		if err != nil {
			return false, err
		}
		for _, r := range pending {
			if r.EntityType == "group" || r.EntityType == "project" {
				blocked[[2]string{r.EntityType, r.EntityID}] = true
			}
		}
		break
	}
	// 部署核对期间不持有项目操作锁。提交前再核对本机运行器，锁定到事务结束，防止旧窗口延迟启动。
	if a.owner != nil && len(projects) > 0 {
		a.owner.opMu.Lock()
		defer a.owner.opMu.Unlock()
		for _, d := range projects {
			if a.owner.activeProjectOps(d.Project) != 0 {
				return false, lifecycle.ErrDeletionConflict
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed := false
	for _, d := range plans {
		changes, err := consumeDeletion(tx, d, false, blocked)
		if err != nil {
			return false, err
		}
		changed = changed || len(changes) > 0
	}
	for _, d := range projects {
		changes, err := s.consumeProjectDeletion(ctx, tx, d, false, blocked)
		if err != nil {
			return false, err
		}
		if len(changes) > 0 && absent[d.Project] {
			return false, lifecycle.ErrDeletionConflict
		}
		changed = changed || len(changes) > 0
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

// ConfirmLocalDelete 接收 ctx（同步上下文）、kind 和 id（实体类型及标识），返回是否允许内核推断缺项删除。
// 本机确认清理有显式墓碑，内核会直接处理。远端基线导致的缺项不能反向推送，查询失败也禁止猜测。
func (a *registeredProjectsAdapter) ConfirmLocalDelete(ctx context.Context, kind, id string) bool {
	if isPlanDeletion(kind) || ctx.Err() != nil {
		return false
	}
	switch kind {
	case "group", "iteration", "requirement":
		// 组、迭代与需求清理必须有明确的本机墓碑，不从缺项推断。
		return false
	case "task", "milestone":
		retired, err := retiredPlan(a.st.db, kind, id)
		return err == nil && !retired
	case "project", "release_plan", "run_profile", "workflow":
		retired, err := retiredByProject(a.st.db, kind, id)
		return err == nil && !retired
	default:
		return true
	}
}

// retiredPlan 在 tx（连接池或当前合入事务）中核对 kind、id（类型和标识），返回是否永久清理及查询错误。
// 用同一快照保护后续写入，禁止将未知状态当成可以重新创建的空记录。
func retiredPlan(tx projectSyncDB, kind, id string) (bool, error) {
	var raw []byte
	// 单条同步已知实体类型，直接走所属表的主键。联合视图仅用于整批导出，避免每次都启动两个分支再扫描中间结果。
	var err error
	if kind == "group" {
		err = tx.QueryRow("SELECT proof FROM projects_group_deletions WHERE entity_id=?", id).Scan(&raw)
	} else {
		err = tx.QueryRow("SELECT proof FROM projects_plan_deletions WHERE entity_type=? AND entity_id=?", kind, id).Scan(&raw)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if kind == "group" {
			return false, nil
		}
		return retiredByProject(tx, kind, id)
	}
	if err != nil {
		return false, err
	}
	_, err = decodeDeletion(raw, kind, id)
	return err == nil, err
}

// CheckRestoreBaselinesV1 接收 ctx（恢复请求）、rows（待写记录）和 proofs（宿主认证的远端基线）。
// 只读比较，返回取消、无效版本或身份冲突。旧快照即使早于设备首次同步，也不能重建清理过的身份。
func (a *registeredProjectsAdapter) CheckRestoreBaselinesV1(ctx context.Context, rows []syncer.ChangeRecord, proofs [][]byte) error {
	plans, projects, err := splitDeletions(proofs)
	if err != nil {
		return err
	}
	// 项目和子项的原身份均被占用。即使备份中将子项改绑到了其他项目，也不能借此重建。
	goneProjects := map[string]string{}
	members := map[[2]string]string{}
	for _, d := range projects {
		hash, err := syncer.CanonicalHash(d)
		if err != nil {
			return err
		}
		if prev := goneProjects[d.Project]; prev != "" && prev != hash {
			return lifecycle.ErrDeletionConflict
		}
		goneProjects[d.Project] = hash
		for _, key := range d.Members {
			if prev := members[key]; prev != "" && prev != d.Project {
				return lifecycle.ErrDeletionConflict
			}
			members[key] = d.Project
		}
	}
	retired := make(map[[2]string]lifecycle.PlanDeletion, len(plans))
	for _, d := range plans {
		if old, ok := retired[[2]string{d.Kind, d.ID}]; ok && !old.Same(d) {
			return lifecycle.ErrDeletionConflict
		}
		retired[[2]string{d.Kind, d.ID}] = d
	}
	for _, row := range rows {
		if row.Deleted {
			continue
		}
		if members[[2]string{row.EntityType, row.EntityID}] != "" {
			return lifecycle.ErrDeletionConflict
		}
		switch row.EntityType {
		case "project":
			var item struct {
				GroupID string `json:"group_id"`
			}
			if json.Unmarshal(row.Payload, &item) != nil {
				return lifecycle.ErrInvalid
			}
			if _, gone := retired[[2]string{"group", item.GroupID}]; gone {
				return lifecycle.ErrDeletionConflict
			}
			if goneProjects[row.EntityID] != "" {
				return lifecycle.ErrDeletionConflict
			}
		case projectDeletionKind:
			d, err := decodeProjectDeletion(row.Payload, row.EntityID)
			if err != nil {
				return err
			}
			hash, err := syncer.CanonicalHash(d)
			if err != nil {
				return err
			}
			if prev := goneProjects[d.Project]; prev != "" && prev != hash {
				return lifecycle.ErrDeletionConflict
			}
			for _, key := range d.Members {
				if prev := members[key]; prev != "" && prev != d.Project {
					return lifecycle.ErrDeletionConflict
				}
			}
		case "task", "iteration", "requirement", "milestone", "release_plan", "run_profile", "workflow":
			var child struct {
				Project string `json:"project_id"`
			}
			if json.Unmarshal(row.Payload, &child) != nil {
				return lifecycle.ErrInvalid
			}
			if goneProjects[child.Project] != "" {
				return lifecycle.ErrDeletionConflict
			}
		}
		// 单项恢复可复用本机父里程碑，来源中未必有对应的父记录。未同步的新设备也要核对这个引用。
		if row.EntityType == "task" {
			var task projectTaskPayload
			if json.Unmarshal(row.Payload, &task) != nil {
				return lifecycle.ErrInvalid
			}
			if _, gone := retired[[2]string{"milestone", task.MilestoneID}]; gone || members[[2]string{"milestone", task.MilestoneID}] != "" {
				return lifecycle.ErrDeletionConflict
			}
		}
		proof, ok := retired[[2]string{strings.TrimSuffix(row.EntityType, "_deletion"), row.EntityID}]
		if !ok {
			continue
		}
		switch row.EntityType {
		case "group", "task", "iteration", "requirement", "milestone":
			return lifecycle.ErrDeletionConflict
		case groupDeletionKind, taskDeletionKind, iterationDeletionKind, requirementDeletionKind, milestoneDeletionKind:
			d, err := decodeDeletion(row.Payload, proof.Kind, row.EntityID)
			if err != nil || !d.Same(proof) {
				return lifecycle.ErrDeletionConflict
			}
		}
	}
	return ctx.Err()
}
