// 项目看板的持久化和配置命令。列随项目同步，卡片位置随任务同步，删除映射预览不写入本机或远端。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// 模块迁移在独占事务中运行。现存项目保留空配置与原有摘要，迁移后本机新建项目使用五列。
// 备份、同步插入始终显式写入来源布局。旧任务的空列标识按原状态解析，不回写时间或批量上传。
const boardSchema = `
ALTER TABLE projects_items ADD COLUMN board_json TEXT NOT NULL DEFAULT '[{"id":"todo","name":"待规划","semantic":"backlog"},{"id":"ready","name":"待开始","semantic":"ready"},{"id":"doing","name":"进行中","semantic":"doing"},{"id":"verify","name":"待验证","semantic":"verify"},{"id":"done","name":"已完成","semantic":"done"}]' CHECK(json_valid(board_json));
UPDATE projects_items SET board_json='null';
ALTER TABLE projects_tasks ADD COLUMN column_id TEXT NOT NULL DEFAULT '';
ALTER TABLE projects_tasks ADD COLUMN return_column_id TEXT NOT NULL DEFAULT '';
ALTER TABLE projects_tasks ADD COLUMN return_semantic TEXT NOT NULL DEFAULT '';
CREATE INDEX projects_column_position ON projects_tasks(project_id,status,column_id,sort_order,number) WHERE recycled_at IS NULL;`

// decodeBoard 接收 raw（持久化配置），返回只读列及解码或语义错误。损坏的配置不可默认为空看板。
func decodeBoard(raw string) (board.Layout, error) {
	if raw == "null" {
		return nil, nil
	}
	var layout board.Layout
	if err := decodePortable(json.RawMessage(raw), &layout); err != nil {
		return nil, err
	}
	return layout, layout.Validate()
}

// encodeBoard 接收 layout（项目便携列定义），返回数据库文本或校验、编码错误。历史零值保持为 null。
func encodeBoard(layout board.Layout) (string, error) {
	if err := layout.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(layout)
	return string(raw), err
}

// readBoard 接收 db（只读连接或当前事务）与 project（项目 ID），返回列定义或不可见、读取错误。
// 保存和移动必须复用写事务。普通页面只读，不持有额外锁，写回时再核对配置。
func readBoard(db projectSyncDB, project string) (board.Layout, error) {
	var raw string
	err := db.QueryRow("SELECT board_json FROM projects_live_items WHERE id=?", project).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeBoard(raw)
}

// boardCommand 每次只提交看板定义、移除去向和服务端预览摘要，不接受任务编号列表代替完整列扫描。
type boardCommand struct {
	Expected board.Layout      `json:"expected"`
	Columns  board.Layout      `json:"columns"`
	Mapping  map[string]string `json:"mapping"`
	Confirm  string            `json:"confirm"`
}

// boardTransfer 只用于事务内复核。回收任务也保留列位置，恢复时不应突然出现在另一个列。
type boardTransfer struct {
	ID, From, To string
	Version      time.Time
	// 事件沿用当时的迭代标识，隐藏任务不产生用户可见活动。字段不改变已有确认摘要格式。
	iteration string
	visible   bool
}

// boardResult 返回各来源的迁移数量及确认令牌。只在提交成功后返回 Saved。
type boardResult struct {
	Counts map[string]int `json:"counts"`
	Token  string         `json:"token,omitempty"`
	Saved  bool           `json:"saved"`
}

// planBoardTransfers 接收 tx（当前事务）、project（项目标识）、layout（原布局）和 cmd（目标配置）。
// 返回按稳定标识排序的迁移列表、预览结果及查询或编码错误。无筛选读取，确保隐藏任务也参与确认。
func planBoardTransfers(tx *sql.Tx, project string, layout board.Layout, cmd boardCommand) ([]boardTransfer, boardResult, error) {
	out := boardResult{Counts: map[string]int{}}
	var changes []boardTransfer
	var advancing []Task
	rows, err := tx.Query("SELECT id,column_id,status,updated_at,work_json,recycled_at IS NULL,coalesce(iteration_id,'') FROM projects_tasks WHERE project_id=? ORDER BY id", project)
	if err != nil {
		return nil, out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item boardTransfer
		var id, status, work string
		var active bool
		if err := rows.Scan(&item.ID, &id, &status, &item.Version, &work, &active, &item.iteration); err != nil {
			return nil, out, err
		}
		item.visible = active
		item.From = layout.Resolve(id, status).ID
		item.To = cmd.Mapping[item.From]
		// 原任务可能只携带旧状态。换位、增列不能把它们移入新默认列，必要时固化此前解析出的标识。
		if item.To == "" {
			if cmd.Columns.Resolve(id, status).ID == item.From {
				continue
			}
			item.To = item.From
		}
		// 映射只能改变位置。若目标语义前进，必须与单张卡片一样检查阻塞；批量确认不能代写人工理由。
		if active && board.Advances(layout.Find(item.From), cmd.Columns.Find(item.To), status, status) {
			task := Task{ID: item.ID, Status: status}
			if err := task.decodeWork(work); err != nil {
				return nil, out, err
			}
			advancing = append(advancing, task)
		}
		changes = append(changes, item)
		out.Counts[item.From]++
	}
	if err = rows.Err(); err != nil {
		return nil, out, err
	}
	// 同一事务一次读取所有相关前置，预览和最终确认各自核对，避免目标任务在两次请求之间被回收。
	if len(advancing) > 0 {
		tasks, err := projectGates(tx, advancing, false)
		if err != nil {
			return nil, out, err
		}
		for _, task := range tasks {
			if task.Gate != nil {
				if task.Gate.Unknown {
					return nil, out, board.ErrUnresolved
				}
				return nil, out, board.ErrBlocked
			}
		}
	}
	out.Token, err = syncer.CanonicalHash([]any{project, layout.Columns(), cmd.Columns, cmd.Mapping, changes})
	return changes, out, err
}

// changeBoard 接收 project（项目标识）和 cmd（列编辑意图），返回预览或已保存回执，版本变化和登记失败均明确报错。
// 预览仅返回一次查询结果。确认在新事务重新计算所有受影响任务，任一任务或映射改变都必须重新预览。
func (s *Store) changeBoard(project string, cmd boardCommand) (boardResult, error) {
	var empty boardResult
	if err := s.beginProjectWrite(); err != nil {
		return empty, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	layout, err := readBoard(tx, project)
	if err != nil {
		return empty, err
	}
	if !slices.Equal(cmd.Expected, layout.Columns()) {
		return empty, errTaskConflict
	}
	if err = layout.Replacement(cmd.Columns, cmd.Mapping); err != nil {
		return empty, err
	}
	changes, result, err := planBoardTransfers(tx, project, layout, cmd)
	if err != nil {
		return empty, err
	}
	if cmd.Confirm == "" {
		return result, nil
	}
	if cmd.Confirm != result.Token {
		return empty, errTaskConflict
	}
	raw, err := encodeBoard(cmd.Columns)
	if err != nil {
		return empty, err
	}
	now := time.Now().UTC()
	// 项目的普通编辑使用项目行上的待登记标记，任务的普通编辑使用独立序号。两者必须与业务内容同时提交。
	receipt := recycleReceipt{kind: "project", id: project, at: now}
	err = tx.QueryRow("UPDATE projects_items SET board_json=?,updated_at=?,recycle_pending_at=? WHERE id=? AND recycle_pending_at IS NULL RETURNING lifecycle_json", raw, now, now, project).Scan(&receipt.raw)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, errTaskConflict
	}
	if err != nil {
		return empty, err
	}
	pending := make([]removalChange, 0, len(changes))
	// 同一事务仅触碰实际受影响的任务。不重建完成时间、回收批次、排序值或上次工作列。
	for _, item := range changes {
		res, err := tx.Exec("UPDATE projects_tasks SET column_id=?,updated_at=? WHERE project_id=? AND id=? AND recycle_pending_at IS NULL", item.To, now, project, item.ID)
		if err != nil {
			return empty, err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return empty, errTaskConflict
		}
		// 只有活动卡片真正换列才记一次变化，兼容旧布局时补齐原列标识不算移动。
		if item.visible && item.From != item.To {
			if err = recordPlanChange(tx, project, item.ID, "", item.iteration, item.iteration, now, board.PlanChange{Summary: "看板布局调整 · 迁移任务列"}); err != nil {
				return empty, err
			}
		}
		pending = append(pending, removalChange{kind: "task", id: item.ID, at: now})
	}
	if err = stageRemovals(tx, pending); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	result.Saved = true
	if err = errors.Join(s.flushRecycle(receipt, nil), s.flushRemovals(pending, nil)); err != nil {
		return result, errors.Join(errRecyclePending, err)
	}
	return result, nil
}

// handleBoardColumns 接收 w（HTTP 响应）和 r（含项目标识、列定义与可选确认令牌的请求），无返回值。
// 只有已提交的写入才发出刷新事件，版本错误返回冲突并保留客户端编辑。
func (m *Module) handleBoardColumns(w http.ResponseWriter, r *http.Request) {
	var cmd boardCommand
	if !decode(w, r, &cmd) {
		return
	}
	result, err := m.st.changeBoard(chi.URLParam(r, "id"), cmd)
	if result.Saved {
		m.planChanged("调整看板列")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
