// 本文件负责项目自有记录的删除与本机补登记。同步通道仍使用原实体及稳定标识，
// 待办仅描述登记工作，不含内容、凭据或跨模块资源，不参与模块快照和多端同步。
package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/modules/hostkit/syncledger"
)

// errRemovalPending 表示业务删除已经提交。调用者必须刷新页面，不能将此错误解释为可重复删除。
var errRemovalPending = errors.New("删除已在本机完成，部分同步登记将在重启后重试，请勿重复删除")

// removalChange 是一个已提交或将要提交的变更。序号只在本机有效，避免延迟确认删除同一实体的新待办。
type removalChange struct {
	seq      int64
	kind, id string
	deleted  bool
	at       time.Time
}

// removalVersion 保存用户确认时看到的父项目和行版本，跨项目同名对象不能复用确认。
type removalVersion struct {
	project string
	updated time.Time
}

// errRemoteChildren 表示父墓碑先到，或本机仍有独立新增、冲突保留的子项，不能用父墓碑代替子项决议。
var errRemoteChildren = errors.New("项目仍有子项，等待逐项同步后重试删除")

var errRemovalConflict = errors.New("记录已变更，请刷新并重新确认删除")

// check 接收 tx（删除事务）、kind（任务或里程碑）和 id（目标标识），返回缺失、版本冲突或读取错误。
// 在同一数据库快照核对实际时刻，兼容旧库不含时区后缀的时间文本。后续写冲突由事务整体回滚。
func (v removalVersion) check(tx *sql.Tx, kind, id string) error {
	var query string
	switch kind {
	case "task":
		query = "SELECT project_id,updated_at FROM projects_tasks WHERE id=? AND project_id IN (SELECT id FROM projects_live_items)"
	case "iteration":
		query = "SELECT project_id,updated_at FROM projects_iterations WHERE id=? AND project_id IN (SELECT id FROM projects_live_items)"
	case "requirement":
		query = "SELECT project_id,updated_at FROM projects_requirements WHERE id=? AND project_id IN (SELECT id FROM projects_live_items)"
	case "milestone":
		query = "SELECT project_id,updated_at FROM projects_milestones WHERE id=? AND project_id IN (SELECT id FROM projects_live_items)"
	default:
		return errRemovalConflict
	}
	var project string
	var updated time.Time
	err := tx.QueryRow(query, id).Scan(&project, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if project != v.project || !updated.Equal(v.updated) {
		return errRemovalConflict
	}
	return nil
}

// removalSource 区分用户请求、冲突决议和远端重放。只有前两者有权登记本机出站。
type removalSource uint8

const (
	localRemoval removalSource = iota
	conflictRemoval
	remoteRemoval
)

// errProtectedParent 表示父项目已有批次历史，旧协议不能清理关联对象。远端合入时需保留冲突和本机版本。
var errProtectedParent = errors.New("项目有回收记录，不能用旧删除操作清除子项")

// protectedParent 在 tx（删除事务）内按 kind、id（实体类型和标识）复核所属项目，返回保护标记或查询错误。
// 只接受明确列出的自有表名。恢复后仍保留批次版本，防止晚到的旧墓碑绕过保护。
func protectedParent(tx *sql.Tx, kind, id string) (bool, error) {
	table := map[string]string{"task": "projects_tasks", "iteration": "projects_iterations", "requirement": "projects_requirements", "milestone": "projects_milestones", "release_plan": "projects_release_plans", "run_profile": "projects_run_profiles", "workflow": "projects_workflows"}[kind]
	if table == "" {
		return false, errors.New("无法识别的子项类型")
	}
	var protected bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM "+table+" c JOIN projects_items p ON p.id=c.project_id WHERE c.id=? AND p.lifecycle_json<>'')", id).Scan(&protected)
	return protected, err
}

// removeOwned 处理 kind（实体类型）、id（稳定标识）、source（删除来源）。
// 返回缺失、枚举、写入或提交后的登记错误。仅冲突决议允许本机已不存在时仍明确选择删除。
// 持有仓储锁直到登记完毕。事务只访问本模块，遇到并发写冲突直接回滚，禁止使用过期子项清单重试。
func (s *Store) removeOwned(kind, id string, source removalSource) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	if strings.TrimSpace(id) == "" {
		return ErrNotFound
	}
	// 事务回滚和仓储解锁必须先于事件发布，订阅者可能同步回调本仓储。仅在提交成功后安排一次通知。
	notify := false
	defer func() {
		if notify {
			s.notifyDeleted(id, source == remoteRemoval)
		}
	}()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 旧兼容方法没有永久清理授权和批次参数，不能越过已经启用的回收保护。
	if kind != "project" {
		protected, err := protectedParent(tx, kind, id)
		if err != nil {
			return err
		}
		if protected {
			return errProtectedParent
		}
	}
	if kind == "iteration" || kind == "requirement" || kind == "milestone" || kind == "task" {
		table, err := recycleTable(kind)
		if err != nil {
			return err
		}
		// 冲突中心只有在目标已经不存在时才允许补发旧墓碑。复核和删除共用事务，
		// 避免第一次查询后同标识的记录刚被快照重建，又被过期决议永久移除。
		var raw string
		err = tx.QueryRow("SELECT lifecycle_json FROM "+table+" WHERE id=?", id).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && source == conflictRemoval {
			return errRemovalConflict
		}
		err = nil
		if raw != "" {
			return errors.New("此记录已启用回收保护，不能通过旧接口永久移除")
		}
	}
	at := time.Now().UTC()
	var changes []removalChange
	var statement string
	switch kind {
	case "project":
		// 旧删除请求不含项目批次和授权。即使批次内没有任务，也不得清除回收或已恢复的项目。
		var protected bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_items WHERE id=? AND (lifecycle_json<>'' OR ?))", id, source == conflictRemoval).Scan(&protected); err != nil {
			return err
		}
		if protected {
			return errRemovalConflict
		}
		statement = "DELETE FROM projects_items WHERE id=?"
		if source == remoteRemoval {
			// 内核按逻辑时钟投递，父墓碑不保证在所有子项之后到达。判断和删除必须处于同一事务，
			// 否则另一个窗口在检查后建立的任务可能被外键级联带走。由各子项自己的合并规则决定去留。
			var pending bool
			err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=?)
 OR EXISTS(SELECT 1 FROM projects_iterations WHERE project_id=?1)
 OR EXISTS(SELECT 1 FROM projects_requirements WHERE project_id=?1)
 OR EXISTS(SELECT 1 FROM projects_milestones WHERE project_id=?)
 OR EXISTS(SELECT 1 FROM projects_workflows WHERE project_id=?1)
 OR EXISTS(SELECT 1 FROM projects_run_profiles WHERE project_id=?1)
 OR EXISTS(SELECT 1 FROM projects_release_plans WHERE project_id=?)`, id, id, id).Scan(&pending)
			if err == nil && pending {
				return errRemoteChildren
			}
		} else {
			changes, err = removeProjectChildren(tx, id, at)
		}
	case "milestone":
		statement = "DELETE FROM projects_milestones WHERE id=?"
		var ids []string
		ids, err = detachMilestone(tx, id, at)
		for _, tid := range ids {
			changes = append(changes, removalChange{kind: "task", id: tid, at: at})
		}
	case "task":
		statement = "DELETE FROM projects_tasks WHERE id=?"
	case "workflow":
		statement = "DELETE FROM projects_workflows WHERE id=?"
	case "run_profile":
		statement = "DELETE FROM projects_run_profiles WHERE id=?"
	case "release_plan":
		statement = "DELETE FROM projects_release_plans WHERE id=?"
	default:
		return errors.New("无法识别的项目删除类型")
	}
	if err != nil {
		return err
	}
	result, err := tx.Exec(statement, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		if source == localRemoval {
			return ErrNotFound
		}
		// 触发器可忽略删除。冲突处理也不能为仍存在的实体签发墓碑。
		if err = verifyRemoved(tx, kind, id); err != nil {
			return err
		}
	}
	// 远端重放只更新业务数据。冲突决议来自用户操作，即使本地已无该项也要传播选择。
	if source != remoteRemoval {
		changes = append(changes, removalChange{kind: kind, id: id, deleted: true, at: at})
		if err = stageDeletionBatch(tx, changes); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}

	// 提交后再使用内核账本，不让单连接库在事务内自锁。恢复仅重放登记，不重复发送旧版删除事件。
	if source != remoteRemoval {
		err = s.flushRemovals(changes, nil)
	}
	notify = kind == "project" && n == 1
	if err != nil {
		return errors.Join(errRemovalPending, err)
	}
	return nil
}

// verifyRemoved 接收 tx（写事务）、kind（已知实体类型）和 id（稳定标识），返回仍存在或查询错误。
// 固定表名由模块独占，用户提供的标识始终通过绑定参数传入。
func verifyRemoved(tx *sql.Tx, kind, id string) error {
	tables := map[string]string{"group": "projects_groups", "project": "projects_items", "iteration": "projects_iterations", "requirement": "projects_requirements", "milestone": "projects_milestones", "task": "projects_tasks", "release_plan": "projects_release_plans", "run_profile": "projects_run_profiles", "workflow": "projects_workflows"}
	table, ok := tables[kind]
	if !ok {
		return errors.New("未知项目实体")
	}
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM "+table+" WHERE id=?)", id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errors.New("项目记录未删除")
	}
	return nil
}

// removeProjectChildren 接收 tx（删除事务）、id（项目标识）和 at（操作时间），返回已清理的子项墓碑或读写错误。
// 历史库的里程碑外键不含项目维度。若发现别的项目引用本项目里程碑，先拒绝清理，防止级联改写未选项目。
func removeProjectChildren(tx *sql.Tx, id string, at time.Time) ([]removalChange, error) {
	// 已经删除的父项可能被重复投递，不能据此清理尚未完成关联的孤立子项。
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_items WHERE id=?)", id).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	// 项目冲突决议也不能替代独立子项的清理预检。用户需先核对回收批次，防止原始关联被级联带走。
	var protected bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=? AND lifecycle_json<>'')
 OR EXISTS(SELECT 1 FROM projects_iterations WHERE project_id=?1 AND lifecycle_json<>'')
 OR EXISTS(SELECT 1 FROM projects_requirements WHERE project_id=?1 AND lifecycle_json<>'')
 OR EXISTS(SELECT 1 FROM projects_milestones WHERE project_id=? AND lifecycle_json<>'')`, id, id).Scan(&protected); err != nil {
		return nil, err
	}
	if protected {
		return nil, errors.New("项目含受回收保护的计划，请先核对回收批次")
	}
	return deleteEnumeratedChildren(tx, id, at)
}

// deleteEnumeratedChildren 接收 tx（项目写事务）、id（项目标识）与 at（统一变更时间），返回逐项清单或查询、计数错误。
// 仅在旧路径确认无受保护历史或新路径已匹配整批删除基线后调用。复核跨项目引用，先完整枚举再执行删除。
func deleteEnumeratedChildren(tx *sql.Tx, id string, at time.Time) ([]removalChange, error) {
	var foreign bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_tasks t JOIN projects_milestones m ON m.id=t.milestone_id
 WHERE m.project_id=? AND t.project_id<>m.project_id)`, id).Scan(&foreign); err != nil {
		return nil, err
	}
	if foreign {
		return nil, errors.New("其他项目的任务仍引用此项目的里程碑，请先修复归属")
	}
	var changes []removalChange
	// 表名全部固定。先完整枚举，再依次删除计划、任务和里程碑，旧库即使未启用级联也不会遗留这些子项。
	children := []struct {
		kind, table string
		count       int64
	}{
		{kind: "workflow", table: "projects_workflows"},
		{kind: "run_profile", table: "projects_run_profiles"},
		{kind: "release_plan", table: "projects_release_plans"},
		{kind: "task", table: "projects_tasks"},
		{kind: "iteration", table: "projects_iterations"},
		{kind: "requirement", table: "projects_requirements"},
		{kind: "milestone", table: "projects_milestones"},
	}
	for i, child := range children {
		ids, err := childIDs(tx, "SELECT id FROM "+child.table+" WHERE project_id=? ORDER BY id", id)
		if err != nil {
			return nil, err
		}
		children[i].count = int64(len(ids))
		for _, cid := range ids {
			changes = append(changes, removalChange{kind: child.kind, id: cid, deleted: true, at: at})
		}
	}
	for _, child := range children {
		result, err := tx.Exec("DELETE FROM "+child.table+" WHERE project_id=?", id)
		if err != nil {
			return nil, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n != child.count {
			return nil, errors.New("项目子项清理数量与预检不一致")
		}
	}
	return changes, nil
}

// detachMilestone 在 tx（删除事务）内按 id（里程碑标识）解除任务归属，at 是本机变更时间。
// 返回全部受影响的任务标识或查询、更新、计数错误。显式推进版本使旧编辑器不能覆盖解绑结果。
// 仅更新同项目的关联，发现跨项目坏数据时受影响行数不符，调用方回滚整批。
func detachMilestone(tx *sql.Tx, id string, at time.Time) ([]string, error) {
	ids, err := childIDs(tx, "SELECT id FROM projects_tasks WHERE milestone_id=? ORDER BY id", id)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	result, err := tx.Exec(`UPDATE projects_tasks SET milestone_id=NULL,updated_at=?
 WHERE milestone_id=? AND project_id=(SELECT project_id FROM projects_milestones WHERE id=?)`, at, id, id)
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != int64(len(ids)) {
		return nil, errors.New("里程碑关联任务不完整，请先核对任务归属")
	}
	return ids, nil
}

// stageRemovals 接收 tx（业务事务）和 changes（按顺序排列的变更），回填各条本机序号，返回写入错误。
// 先按类型与稳定标识合并旧意图，再分配新序号。任何一步失败必须由调用方回滚全部业务变更。
func stageRemovals(tx *sql.Tx, changes []removalChange) error {
	stmt, err := tx.Prepare(`INSERT INTO projects_pending_removals(entity_type,entity_id,deleted,changed_at) VALUES(?,?,?,?)
 ON CONFLICT(entity_type,entity_id) DO UPDATE SET seq=excluded.seq,deleted=excluded.deleted,changed_at=excluded.changed_at
 RETURNING seq`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i := range changes {
		c := &changes[i]
		if err := stmt.QueryRow(c.kind, c.id, c.deleted, c.at).Scan(&c.seq); err != nil {
			return err
		}
	}
	return nil
}

// stageDeletionBatch 以 tx（*sql.Tx，删除事务）保存 changes（[]removalChange，墓碑及解绑清单）。
// 返回写入、回读或清单不一致错误，调用者必须回滚。只在物理删除时复核，普通看板移动不增加这次查询。
func stageDeletionBatch(tx *sql.Tx, changes []removalChange) error {
	if len(changes) == 0 {
		return errors.New("删除缺少同步登记清单")
	}
	if err := stageRemovals(tx, changes); err != nil {
		return err
	}
	// SQLite 的 RETURNING 早于 AFTER 触发器。正文即将永久消失，不能只凭返回的序号假定待办仍在。
	// 本事务独占写入，同一批的新序号递增。一次范围查询逐项比对，不扫描历史待办，也不依赖序号连续。
	rows, err := tx.Query(`SELECT seq,entity_type,entity_id,deleted,changed_at FROM projects_pending_removals
 WHERE seq BETWEEN ? AND ? ORDER BY seq`, changes[0].seq, changes[len(changes)-1].seq)
	if err != nil {
		return err
	}
	defer rows.Close()
	mismatch := errors.New("删除同步登记与本次清理范围不一致")
	for _, want := range changes {
		if !rows.Next() {
			return errors.Join(mismatch, rows.Err())
		}
		var got removalChange
		if err := rows.Scan(&got.seq, &got.kind, &got.id, &got.deleted, &got.at); err != nil {
			return err
		}
		if got.seq != want.seq || got.kind != want.kind || got.id != want.id || got.deleted != want.deleted || !got.at.Equal(want.at) {
			return mismatch
		}
	}
	if rows.Next() {
		return mismatch
	}
	return rows.Err()
}

// confirmProjectReceipt 核对 result（sql.Result，按原序号或版本清除标记的结果）与 err（error，执行错误）。
// 返回数据库或确认失败错误。此时业务已提交，不能重做删除。旧回执未命中时也不能放宽条件清除较新的待办。
func confirmProjectReceipt(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("未能确认原版本的项目同步登记")
	}
	return nil
}

// RecoverRemovals 无参数，启动时按原顺序重放尚未确认的删除、任务增改和解绑，返回扫描、账本或确认错误。
// 只在确有待办时加载队列快照。读完游标再访问账本，避免争用同一个 SQLite 连接。
func (s *Store) RecoverRemovals() error {
	return s.recoverPendingChanges("")
}

// recoverPendingChanges 接收 taskID（空表示启动时全量恢复，非空仅补该任务的普通写入），返回登记或存储错误。
// 补领任务回执不能触发其他任务的出站或删除，也不能因不相关的待办失败而阻塞。扫描和登记需与本地写入串行。
func (s *Store) recoverPendingChanges(taskID string) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	if err := s.flushPendingChanges(taskID, 0, 0); err != nil || taskID != "" {
		return err
	}
	// 冷启动才补登已提交但尚未进入账本的不可变定义。单项任务重试不触及其他实体。
	for _, kind := range []string{"run_profile", "workflow"} {
		if err := s.flushDefinitionReceipts(kind, "", ""); err != nil {
			return err
		}
	}
	return nil
}

// flushPendingChanges 以 taskID（单项）或 first、last（同一移动事务的本机序号区间）补登记，返回读取或账本错误。
// 仅启动恢复允许三个参数均为空。调用者已取得仓储写入许可及登记锁，扫描前必须释放原业务事务。
func (s *Store) flushPendingChanges(taskID string, first, last int64) error {
	query := "SELECT seq,entity_type,entity_id,deleted,changed_at FROM projects_pending_removals"
	var args []any
	if first > 0 {
		query += " WHERE entity_type='task' AND deleted=0 AND seq BETWEEN ? AND ?"
		args = append(args, first, last)
	} else if taskID != "" {
		query += " WHERE entity_type='task' AND entity_id=? AND deleted=0"
		args = append(args, taskID)
	}
	rows, err := s.db.Query(query+" ORDER BY seq", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes []removalChange
	for rows.Next() {
		var c removalChange
		if err := rows.Scan(&c.seq, &c.kind, &c.id, &c.deleted, &c.at); err != nil {
			return err
		}
		changes = append(changes, c)
	}
	if err = rows.Err(); err != nil || len(changes) == 0 {
		return err
	}
	receipts, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	return s.flushRemovals(changes, receipts)
}

// flushRemovals 接收 changes（提交后的变更）及 receipts（恢复时的账本快照，首次登记为空）。
// 返回合并后的登记或清理错误。部分失败不丢弃其他记录，下一轮仅处理未完成的序号。
// 同步恢复或后续操作可能已替换待办，登记前核对序号，确认时再次限定该版本。
func (s *Store) flushRemovals(changes []removalChange, receipts *syncledger.Receipts) error {
	var failed error
	for _, c := range changes {
		var pending bool
		if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_pending_removals WHERE seq=?)", c.seq).Scan(&pending); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if !pending {
			continue
		}
		recorded, err := receipts.Contains(c.kind, c.id, c.deleted, c.at)
		if err == nil && !recorded {
			err = s.RecordSyncChange(SyncModProjects, c.kind, c.id, c.deleted)
		}
		if err == nil {
			err = confirmProjectReceipt(s.db.Exec("DELETE FROM projects_pending_removals WHERE seq=?", c.seq))
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("登记项目变更 %s/%s 失败：%w", c.kind, c.id, err))
		}
	}
	return failed
}
