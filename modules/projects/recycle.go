// 项目计划回收与恢复的持久化边界。原行保存内容和关系，回收站只读展示可恢复项。
// 项目资料、里程碑普通增改与回收共用原实体的待登记时间，不改变生命周期。该时间仅在本机补登记，不同步或备份。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/hostkit/syncledger"
	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/lifecycle"
	"github.com/google/uuid"
)

var errRecyclePending = errors.New("本机已保存，部分同步登记将在重启后重试，请勿重复操作")

// recycleTable 将 kind（业务实体类型）映射到固定表名，返回表名或类型错误。禁止外部参数作为 SQL 标识符。
func recycleTable(kind string) (string, error) {
	switch kind {
	case "group":
		return "projects_groups", nil
	case "project":
		return "projects_items", nil
	case "task":
		return "projects_tasks", nil
	case "iteration":
		return "projects_iterations", nil
	case "requirement":
		return "projects_requirements", nil
	case "milestone":
		return "projects_milestones", nil
	default:
		return "", errors.New("不支持的回收类型")
	}
}

// readLifecycle 将 raw（本机 JSON 字符串）解码为已验证的生命周期。旧记录返回空状态，损坏或未知版本中止读取。
func readLifecycle(raw string) (*lifecycle.State, error) {
	if raw == "" {
		return nil, nil
	}
	var state lifecycle.State
	if json.Unmarshal([]byte(raw), &state) != nil {
		return nil, lifecycle.ErrInvalid
	}
	if err := state.Validate(); err != nil {
		return nil, err
	}
	return &state, nil
}

// lifecycleJSON 校验 state（领域状态），返回规范化 JSON 或错误。旧记录保持空值，避免无变化升级引发全量上传。
func lifecycleJSON(state *lifecycle.State) (string, error) {
	if state == nil {
		return "", nil
	}
	if err := state.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(state)
	return string(raw), err
}

// recycleReceipt 定位某次已提交的变更。对同一对象连续回收和恢复时只需发送最终状态。
type recycleReceipt struct {
	kind, id, raw string
	at            time.Time
}

// changeRecycle 接收请求上下文、kind 和 id（实体类型与标识）、expected（界面版本）及 batch（恢复批次，回收时为空）。
// 返回业务错误或已提交待登记错误。读取、核对和写入使用同一 SQLite 事务，写锁竞争时不自动重试过期确认。
func (s *Store) changeRecycle(ctx context.Context, kind, id string, expected removalVersion, batch string) error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	table, err := recycleTable(kind)
	if err != nil {
		return err
	}
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = expected.check(tx, kind, id); err != nil {
		return err
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT lifecycle_json FROM "+table+" WHERE id=?", id).Scan(&raw); err != nil {
		return err
	}
	old, err := readLifecycle(raw)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var next *lifecycle.State
	if batch == "" {
		next, err = old.Recycle(uuid.NewString(), now)
	} else {
		next, err = old.Restore(batch)
	}
	if err != nil {
		return err
	}
	encoded, err := lifecycleJSON(next)
	if err != nil {
		return err
	}
	// 里程碑归属在正常查询中投影。只有仍指向它的任务随可见性改变更新编辑版本，已经改绑的任务不变。
	res, err := tx.ExecContext(ctx, "UPDATE "+table+" SET lifecycle_json=?,updated_at=?,recycle_pending_at=? WHERE id=? AND project_id=? AND lifecycle_json=?", encoded, now, now, id, expected.project, raw)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errRemovalConflict
	}
	// 记录与回收批次同事务提交。回收中的历史不会出现在日常检索，恢复可见性后才能查看。
	switch kind {
	case "task":
		var iteration string
		if err = tx.QueryRowContext(ctx, "SELECT coalesce(iteration_id,'') FROM projects_tasks WHERE id=?", id).Scan(&iteration); err != nil {
			return err
		}
		err = recordPlanChange(tx, expected.project, id, "", iteration, iteration, now, board.RecycleChange(batch != ""))
	case "milestone":
		err = recordPlanChange(tx, expected.project, "", id, "", "", now, board.RecycleChange(batch != ""))
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 账本使用独立连接。提交成功后即使浏览器已关闭，也必须继续执行一次登记。
	if err = s.flushRecycle(recycleReceipt{kind, id, encoded, now}, nil); err != nil {
		return errors.Join(errRecyclePending, err)
	}
	return nil
}

// flushRecycle 接收 item（原实体版本）与 receipts（恢复时的内核回执快照），返回登记或确认错误。
// 仅按原版本清除标记，其他连接后续提交的变更必须保留。首次登记无需加载完整队列。
func (s *Store) flushRecycle(item recycleReceipt, receipts *syncledger.Receipts) error {
	table, err := recycleTable(item.kind)
	if err != nil {
		return err
	}
	// 普通编辑不改变生命周期，同一生命周期下还要核对写入时刻，迟到的回执不能清除下一次编辑的待办。
	condition := " WHERE id=? AND lifecycle_json=? AND recycle_pending_at=?"
	var exists bool
	if err = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM "+table+condition+")", item.id, item.raw, item.at).Scan(&exists); err != nil || !exists {
		return err
	}
	confirmed, err := receipts.Contains(item.kind, item.id, false, item.at)
	if err != nil {
		return err
	}
	if !confirmed {
		if err = s.RecordSyncChange(SyncModProjects, item.kind, item.id, false); err != nil {
			return err
		}
	}
	return confirmProjectReceipt(s.db.Exec("UPDATE "+table+" SET recycle_pending_at=NULL"+condition, item.id, item.raw, item.at))
}

// recoverEntityReceipt 接收 kind、id（需补登记的实体类型与标识），返回原操作的登记或账本错误。
// 调用方已持有本机登记锁。单行读取完成后才访问内核，只在确有未确认写入时读取回执避免重复出站。
func (s *Store) recoverEntityReceipt(kind, id string) error {
	table, err := recycleTable(kind)
	if err != nil {
		return err
	}
	item := recycleReceipt{kind: kind, id: id}
	err = s.db.QueryRow("SELECT lifecycle_json,recycle_pending_at FROM "+table+" WHERE id=? AND recycle_pending_at IS NOT NULL", id).Scan(&item.raw, &item.at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	receipts, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	return s.flushRecycle(item, receipts)
}

// recoverRecycles 无参数，启动时只扫描未确认的生命周期、项目组、项目资料和计划变更，返回读取或合并后的补登记错误。
// 与删除共用锁。先关闭只读游标再写账本，不对持久数据重新执行回收、恢复或删除操作。
func (s *Store) recoverRecycles() error {
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	var pending []recycleReceipt
	for _, kind := range []string{"group", "project", "iteration", "requirement", "milestone", "task"} {
		table, err := recycleTable(kind)
		if err != nil {
			return err
		}
		rows, err := s.db.Query("SELECT id,lifecycle_json,recycle_pending_at FROM " + table + " WHERE recycle_pending_at IS NOT NULL ORDER BY recycle_pending_at,id")
		if err != nil {
			return err
		}
		for rows.Next() {
			item := recycleReceipt{kind: kind}
			if err = rows.Scan(&item.id, &item.raw, &item.at); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, item)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	// 先补所有项目解绑，再补组墓碑。两者共享一次账本快照，避免按成员重复加载整个出站队列。
	deletions, err := s.pendingGroupDeletions()
	if err != nil {
		return err
	}
	if len(pending) == 0 && len(deletions) == 0 {
		return nil
	}
	receipts, err := syncledger.Load(s.wb.SyncTables, SyncModProjects)
	if err != nil {
		return err
	}
	var failure error
	for _, item := range pending {
		failure = errors.Join(failure, s.flushRecycle(item, receipts))
	}
	for _, d := range deletions {
		failure = errors.Join(failure, s.flushGroupDeletion(d.id, d.at, receipts))
	}
	return failure
}

// recycledItem 只向用户返回识别和恢复所需的摘要。没有正文、凭据、本机提醒或提交缓存。
type recycledItem struct {
	Kind      string           `json:"kind"`
	ID        string           `json:"id"`
	Title     string           `json:"title"`
	Number    int              `json:"number,omitempty"`
	UpdatedAt time.Time        `json:"updated_at"`
	State     *lifecycle.State `json:"lifecycle"`
}

// recycledPlan 按 ctx（上下文）、project（项目标识）与游标 after（回收时间、类型及标识）查询一页。
// 返回最多 51 条摘要或读取错误。第 51 条只用于判断下一页。单语句固定快照，按稳定标识处理同秒操作。
func (s *Store) recycledPlan(ctx context.Context, project string, after recycleCursor) ([]recycledItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind,id,title,number,updated_at,lifecycle_json FROM (
 SELECT 'task' kind,id,title,number,updated_at,lifecycle_json,recycled_at FROM projects_tasks WHERE project_id=? AND recycled_at IS NOT NULL AND project_id IN (SELECT id FROM projects_live_items)
 UNION ALL
 SELECT 'milestone' kind,id,title,0,updated_at,lifecycle_json,recycled_at FROM projects_milestones WHERE project_id=? AND recycled_at IS NOT NULL AND project_id IN (SELECT id FROM projects_live_items)
 UNION ALL
 SELECT 'iteration' kind,id,title,0,updated_at,lifecycle_json,recycled_at FROM projects_iterations WHERE project_id=? AND recycled_at IS NOT NULL AND project_id IN (SELECT id FROM projects_live_items)
 UNION ALL
 SELECT 'requirement' kind,id,title,0,updated_at,lifecycle_json,recycled_at FROM projects_requirements WHERE project_id=? AND recycled_at IS NOT NULL AND project_id IN (SELECT id FROM projects_live_items)
 ) WHERE ?='' OR (recycled_at,kind,id)<(?,?,?) ORDER BY recycled_at DESC,kind DESC,id DESC LIMIT 51`, project, project, project, project, after.at, after.at, after.kind, after.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []recycledItem{}
	for rows.Next() {
		var r recycledItem
		var raw string
		if err = rows.Scan(&r.Kind, &r.ID, &r.Title, &r.Number, &r.UpdatedAt, &raw); err != nil {
			return nil, err
		}
		r.State, err = readLifecycle(raw)
		if err != nil {
			return nil, err
		}
		if r.State == nil || r.State.RecycledAt == nil {
			return nil, lifecycle.ErrInvalid
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// recycleCursor 只定位上页最后一条可见记录，跨项目切换时不共享游标。
type recycleCursor struct{ at, kind, id string }
