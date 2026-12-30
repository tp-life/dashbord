// 迭代关闭用一次事务核对预览、创建可选后继、更新任务归属并写入逐项决定。所有写入均限于项目模块。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/iteration"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// closeCommand 预览时仅提供打开面板时的迭代版本。确认还要提交预览摘要及逐项选择，不能以漏传表示保留。
type closeCommand struct {
	Expected time.Time        `json:"expected_updated_at"`
	Confirm  string           `json:"confirm,omitempty"`
	Result   iteration.Result `json:"result"`
}

// closeTask 只向用户展示核对所需的内容，版本包含其他字段修改，避免遗漏跨端更新。
type closeTask struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Number  int       `json:"number"`
	Version time.Time `json:"updated_at"`
}

// closePreview 的后继候选来自同一读取快照。后继可选现有开放迭代，也可按本期周期生成。
type closePreview struct {
	Open      []closeTask       `json:"open"`
	Targets   []iterationRecord `json:"targets"`
	Generated *iterationRecord  `json:"generated,omitempty"`
	Token     string            `json:"token,omitempty"`
	Closed    bool              `json:"closed"`
}

// previewClose 接收 tx（确认或预览事务）及 source（开放迭代），返回未完成清单、可选后继与版本摘要或读取错误。
// 摘要覆盖已完成成员，完成后又重开的卡片、加入和移出的任务、目标迭代变更都会使旧令牌失效。
func previewClose(tx *sql.Tx, source iterationRecord) (closePreview, error) {
	out := closePreview{Open: []closeTask{}}
	rows, err := tx.Query(`SELECT id,title,number,updated_at,status FROM projects_live_tasks WHERE project_id=? AND iteration_id=? ORDER BY id`, source.ProjectID, source.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var versions []closeTask
	for rows.Next() {
		var task closeTask
		var status string
		if err = rows.Scan(&task.ID, &task.Title, &task.Number, &task.Version, &status); err != nil {
			return out, err
		}
		versions = append(versions, task)
		if status != TaskDone {
			out.Open = append(out.Open, task)
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	// 当前迭代已在本事务核对项目可见性，只需读取同项目、严格晚于本期且仍可分配的目标。
	out.Targets, err = iterationRows(tx, iterationSelect+` WHERE project_id=? AND recycled_at IS NULL
 AND ending_json IS NULL AND start_date>?`, source.ProjectID, source.End)
	if err != nil {
		return out, err
	}
	// 同一来源的下一期具有稳定身份。两台设备分别关闭时指向同一记录，禁止按名称或设备时钟创建副本。
	if period, e := source.Window.Next(); e == nil {
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("projects.iteration.next.v1/"+source.ID)).String()
		var occupied bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_iterations WHERE id=?1)
 OR EXISTS(SELECT 1 FROM projects_plan_deletions WHERE entity_type='iteration' AND entity_id=?1)
 OR EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='iteration' AND entity_id=?1)`, id).Scan(&occupied); err != nil {
			return out, err
		}
		if !occupied {
			out.Generated = &iterationRecord{ID: id, iterationPayload: iterationPayload{ProjectID: source.ProjectID, Content: iteration.Content{Title: period.Start + " 迭代", Window: period}}}
		}
	}
	out.Token, err = syncer.CanonicalHash([]any{source, versions, out.Open, out.Targets, out.Generated})
	return out, err
}

// closeIteration 接收 ctx（上下文）、project、id（项目与迭代标识）及 cmd（预览或确认命令）。
// 返回预览或关闭回执、是否实际提交及业务或并发错误。重试已提交的同一决议只补登记，绝不再次移动任务。
func (s *Store) closeIteration(ctx context.Context, project, id string, cmd closeCommand) (closePreview, bool, error) {
	var zero closePreview
	if err := s.beginProjectWrite(); err != nil {
		return zero, false, err
	}
	defer s.endProjectWrite()
	// 预览保留整机恢复保护，在只读快照内核对成员，无需与回收登记串行。
	// 确认或补发回执才持有互斥锁，防止另一操作覆盖使用同一标识的待登记记录。
	previewOnly := cmd.Confirm == ""
	if !previewOnly {
		s.removalMu.Lock()
		defer s.removalMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: previewOnly})
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	source, err := scanIteration(tx.QueryRow(iterationSelect+" WHERE id=? AND project_id=? AND recycled_at IS NULL AND project_id IN (SELECT id FROM projects_live_items)", id, project))
	if errors.Is(err, sql.ErrNoRows) {
		return zero, false, errIterationConflict
	}
	if err != nil {
		return zero, false, err
	}
	if source.Ending != nil {
		if previewOnly || cmd.Result.Decisions == nil || source.Ending.NextID != cmd.Result.NextID || !maps.Equal(source.Ending.Decisions, cmd.Result.Decisions) {
			return zero, false, errIterationConflict
		}
		if err = tx.Rollback(); err != nil {
			return zero, false, err
		}
		// 原事务可能在出站登记中途退出。仅处理本次涉及的标识，不按旧决定重写已经被用户再次修改的归属。
		err = s.recoverEntityReceipt("iteration", id)
		if source.Ending.NextID != "" {
			err = errors.Join(err, s.recoverEntityReceipt("iteration", source.Ending.NextID))
		}
		for task, choice := range source.Ending.Decisions {
			if choice != "keep" {
				err = errors.Join(err, s.flushPendingChanges(task, 0, 0))
			}
		}
		if err != nil {
			return zero, false, errors.Join(errRecyclePending, err)
		}
		return closePreview{Closed: true}, false, nil
	}
	if !cmd.Expected.Equal(source.UpdatedAt) {
		return zero, false, errIterationConflict
	}
	preview, err := previewClose(tx, source)
	if err != nil || previewOnly {
		return preview, false, err
	}
	if cmd.Confirm != preview.Token {
		return zero, false, errIterationConflict
	}
	ids := make([]string, 0, len(preview.Open))
	for _, task := range preview.Open {
		ids = append(ids, task.ID)
	}
	moves, err := iteration.Close(id, ids, cmd.Result)
	if err != nil {
		return zero, false, err
	}
	now := time.Now().UTC()
	generated := preview.Generated != nil && cmd.Result.NextID == preview.Generated.ID
	if generated {
		preview.Generated.UpdatedAt = now
		if err = putIteration(tx, *preview.Generated, true); err != nil {
			return zero, false, err
		}
	} else if cmd.Result.NextID != "" {
		found := false
		for _, item := range preview.Targets {
			if item.ID == cmd.Result.NextID {
				found = true
				break
			}
		}
		if !found {
			return zero, false, errIterationConflict
		}
	}
	pending := make([]removalChange, 0, len(moves))
	for _, task := range preview.Open {
		next, ok := moves[task.ID]
		if !ok {
			continue
		}
		// 只改归属，不重置状态、看板顺序、里程碑、关闭依据或其他明细。归入待规划即解除迭代，不强制退回工作流。
		res, err := tx.Exec(`UPDATE projects_tasks SET work_json=CASE WHEN ?1='' THEN json_remove(work_json,'$.iteration_id')
 ELSE json_set(work_json,'$.iteration_id',?1) END,updated_at=?2
 WHERE project_id=?3 AND iteration_id=?4 AND id=?5 AND status<>'done' AND recycled_at IS NULL AND recycle_pending_at IS NULL`,
			next, now, project, id, task.ID)
		if err != nil {
			return zero, false, err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return zero, false, errIterationConflict
		}
		// 关闭决议保留两端迭代标识，便于按发生时的归属复盘。未移动项和重复确认不写事件。
		if err = recordPlanChange(tx, project, task.ID, "", id, next, now, board.CarryChange(next != "")); err != nil {
			return zero, false, err
		}
		pending = append(pending, removalChange{kind: "task", id: task.ID, at: now})
	}
	source.Ending, source.UpdatedAt = &cmd.Result, now
	if err = putIteration(tx, source, true); err != nil {
		return zero, false, err
	}
	if err = stageRemovals(tx, pending); err != nil {
		return zero, false, err
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	// 提交后再访问内核账本，避免独立连接和写事务争用。登记中断由持久水位和启动补偿接手。
	if generated {
		err = s.recoverEntityReceipt("iteration", cmd.Result.NextID)
	}
	err = errors.Join(err, s.recoverEntityReceipt("iteration", id), s.flushRemovals(pending, nil))
	if err != nil {
		return zero, true, errors.Join(errRecyclePending, err)
	}
	return closePreview{Closed: true}, true, nil
}
