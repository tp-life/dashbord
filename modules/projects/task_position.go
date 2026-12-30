// 本文件将看板的移动意图适配到项目自己的任务表，定位与写入共用同一事务。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/go-chi/chi/v5"
)

// taskPositionRequest 中 ID 和版本均来自拖动开始时的快照，目标为空列时可省略锚点。
type taskPositionRequest struct {
	OverrideReason string `json:"override_reason,omitempty"`
	// 旧请求不带目标列，按状态选择默认列。内部筛选值只由事务生成，不进入草稿摘要。
	FromColumn    string `json:"from_column,omitempty"`
	ToColumn      string `json:"to_column,omitempty"`
	scope         columnScope
	ID            string    `json:"id"`
	UpdatedAt     time.Time `json:"updated_at"`
	From          string    `json:"from"`
	To            string    `json:"to"`
	AnchorID      string    `json:"anchor_id"`
	AnchorVersion time.Time `json:"anchor_version"`
	After         bool      `json:"after"`
}

// valid 无参数，核对任务与目标锚点的版本是否成对提供，返回结构是否合法，无异常。
// 空列尾部没有锚点；非空定位必须有具体版本，以免旧草稿挪到同名新任务旁边。
func (in taskPositionRequest) valid() bool {
	return in.ID != "" && !in.UpdatedAt.IsZero() && validTaskStatus[in.From] && validTaskStatus[in.To] &&
		in.AnchorID != in.ID && (in.AnchorID == "") == in.AnchorVersion.IsZero() && (!in.After || in.AnchorID != "")
}

// handlePositionTask 读取 r（*http.Request）中的移动意图，向 w（http.ResponseWriter）返回更新数，无返回值。
// 请求缺字段返回 400，任务或锚点失效返回 409，数据库和同步登记故障返回 500。
func (m *Module) handlePositionTask(w http.ResponseWriter, r *http.Request) {
	var in taskPositionRequest
	if !decode(w, r, &in) {
		return
	}
	if !in.valid() {
		writeErr(w, http.StatusBadRequest, errors.New("任务、目标列或定位版本不完整"))
		return
	}
	changed, err := m.st.positionTask(r.Context(), chi.URLParam(r, "id"), in)
	if changed > 0 {
		m.planChanged("调整任务位置")
	}
	if err != nil {
		if errors.Is(err, errTaskConflict) || errors.Is(err, board.ErrUnfinished) || errors.Is(err, board.ErrBlocked) || errors.Is(err, board.ErrUnresolved) {
			storeErr(w, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"changed": changed})
}

// rightCards 在 ctx（context.Context）和 tx（*sql.Tx）内按 projectID（string）、in（移动请求）及
// order、number（int，锚点位置与编号）读取右邻。返回按需拉取的卡片流，查询错误随迭代传递。
// 仅供当前事务同步消费，提前停止也必须关闭游标，以免在同一连接上带着未完成的读取执行写入。
func rightCards(ctx context.Context, tx *sql.Tx, projectID string, in taskPositionRequest, order, number int) iter.Seq2[board.Card, error] {
	// yield（func(board.Card,error) bool）接收每一项或首个错误，返回 false 时停止，无返回值。
	return func(yield func(board.Card, error) bool) {
		if in.AnchorID == "" {
			return
		}
		// 选择锚点前的间隙时，锚点自身就是右邻。比较符仅来自固定常量，不拼接用户输入。
		op := ">="
		if in.After {
			op = ">"
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,sort_order FROM projects_live_tasks
    WHERE project_id=? AND id<>? AND `+columnFilter+` AND (sort_order,number) `+op+` (?,?)
    ORDER BY sort_order,number`, projectID, in.ID, in.scope.done, in.scope.id, in.scope.fallback, in.scope.ids, order, number)
		if err != nil {
			yield(board.Card{}, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var card board.Card
			if err := rows.Scan(&card.ID, &card.Order); err != nil {
				yield(board.Card{}, err)
				return
			}
			if !yield(card, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(board.Card{}, err)
		}
	}
}

// placement 按 ctx（context.Context）、tx（*sql.Tx）、projectID（string）、in（移动请求）和 moving（移动卡片）
// 从完整列的索引中定位左右邻居，返回需写入的卡片。锚点失效、位置越界或读取失败均中止事务。
func placement(ctx context.Context, tx *sql.Tx, projectID string, in taskPositionRequest, moving board.Card) ([]board.Card, error) {
	var left, order, number int
	if in.AnchorID != "" {
		var version time.Time
		err := tx.QueryRowContext(ctx, `SELECT updated_at,sort_order,number FROM projects_live_tasks
   WHERE id=? AND project_id=? AND `+columnFilter, in.AnchorID, projectID, in.scope.done, in.scope.id, in.scope.fallback, in.scope.ids).Scan(&version, &order, &number)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !version.Equal(in.AnchorVersion)) {
			return nil, errTaskConflict
		}
		if err != nil {
			return nil, err
		}
	}
	// 无锚点时追加到完整列尾。位于锚点后时直接沿用其位置，否则向前取一项，跳过移动项。
	if in.After {
		left = order
	} else {
		query := `SELECT sort_order FROM projects_live_tasks WHERE project_id=? AND id<>? AND ` + columnFilter
		args := []any{projectID, in.ID, in.scope.done, in.scope.id, in.scope.fallback, in.scope.ids}
		if in.AnchorID != "" {
			query += ` AND (sort_order,number) < (?,?)`
			args = append(args, order, number)
		}
		err := tx.QueryRowContext(ctx, query+` ORDER BY sort_order DESC,number DESC LIMIT 1`, args...).Scan(&left)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	writes, err := board.Place(left, moving, rightCards(ctx, tx, projectID, in, order, number))
	if errors.Is(err, board.ErrRange) {
		return nil, errTaskConflict
	}
	return writes, err
}

// positionTask 在 ctx（context.Context）下按 projectID（string）和 in（taskPositionRequest）移动一项。
// 返回已提交行数及冲突、读写或登记错误。SQLite 事务固定成员和顺序，写锁竞争不重放旧意图。
func (s *Store) positionTask(ctx context.Context, projectID string, in taskPositionRequest) (int, error) {
	return s.applyPosition(ctx, projectID, in, nil)
}

// applyPosition 接收请求上下文、原项目、移动意图和可选的本机回执，返回本次实际写入数及事务或补登记错误。
// 卡片、邻居、回执与待登记序号在一个短写事务提交，补领回执不重排、不重复发送刷新通知。
func (s *Store) applyPosition(ctx context.Context, projectID string, in taskPositionRequest, receipt *positionReceipt) (int, error) {
	if err := s.beginProjectWrite(); err != nil {
		return 0, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if receipt != nil {
		// 先按操作身份核对上次结果。跨列后原列已变，若先查原列会把已成功的请求误判为冲突。
		found, err := receipt.lookup(ctx, tx, projectID, in.ID)
		if err != nil {
			return 0, err
		}
		if found {
			if err = tx.Rollback(); err != nil {
				return 0, err
			}
			if receipt.changed > 0 {
				if err = s.flushPendingChanges("", receipt.first, receipt.last); err != nil {
					return 0, errPositionPending
				}
			}
			return 0, nil
		}
	}
	moving := board.Card{ID: in.ID}
	var version time.Time
	var current board.Location
	// 复用移动前的快照读取标记与迭代。只需要当前卡片的最小状态，避免重排时读取所有邻居明细。
	prior := board.TaskState{Status: in.From}
	err = tx.QueryRowContext(ctx, `SELECT updated_at,sort_order,column_id,return_column_id,return_semantic,end_reason,
    coalesce(iteration_id,''),coalesce(json_extract(work_json,'$.blocked'),0),coalesce(json_extract(work_json,'$.waiting'),0)
    FROM projects_live_tasks WHERE id=? AND project_id=? AND status=?`, in.ID, projectID, in.From).Scan(&version, &moving.Order, &current.ColumnID, &current.ReturnID, &current.ReturnSemantic, &prior.EndReason, &prior.Iteration, &prior.Blocked, &prior.Waiting)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errTaskConflict
	}
	if err != nil {
		return 0, err
	}
	if !version.Equal(in.UpdatedAt) {
		return 0, errTaskConflict
	}

	// 同一粗粒度状态可以包含多列。按写入时的配置复核两边，不能向刚删除的列追加卡片。
	layout, err := readBoard(tx, projectID)
	if err != nil {
		return 0, err
	}
	source := layout.Resolve(current.ColumnID, in.From)
	if in.FromColumn != "" && in.FromColumn != source.ID {
		return 0, errTaskConflict
	}
	next, err := layout.Move(current, in.From, in.To, in.ToColumn)
	if err != nil {
		return 0, errTaskConflict
	}
	dest := layout.Resolve(next.ColumnID, in.To)
	// 跨列拖动必须使用目标语义。同列排序允许保留合并工作列中每张卡原有的兼容状态。
	if in.ToColumn != "" && in.To != dest.Status() && (source.ID != dest.ID || in.From != in.To) {
		return 0, errTaskConflict
	}
	in.scope, err = scopeForColumn(layout, dest)
	if err != nil {
		return 0, err
	}
	// 同状态的语义前进也要复核。例外只对当前移动有效，不能代替未完成检查项的单独确认。
	var work any
	if board.Advances(source, dest, in.From, in.To) {
		task, err := scanTask(tx.QueryRowContext(ctx, taskSelect(false)+" WHERE id=? AND project_id=?", in.ID, projectID))
		if err != nil {
			return 0, err
		}
		if in.To == TaskDone {
			if err = confirmTaskDone(tx, task); err != nil {
				return 0, err
			}
		}
		work, err = encodeTransition(tx, task, task.details().Constraints, source, dest, true, in.OverrideReason)
		if err != nil {
			return 0, err
		}
	}
	writes, err := placement(ctx, tx, projectID, in, moving)
	if err != nil {
		return 0, err
	}
	if in.From == in.To && source.ID == dest.ID && len(writes) == 1 && moving.Order == writes[0].Order {
		// 无变化的移动也固定回执。否则之后插入相邻项，原本无效的操作重试时可能产生新位移。
		if receipt == nil {
			return 0, nil
		}
		if err = receipt.save(ctx, tx, in.ID, version, nil); err != nil {
			return 0, err
		}
		return 0, tx.Commit()
	}
	now := time.Now().UTC()
	if now.Equal(version) {
		now = now.Add(time.Nanosecond)
	}
	pending := make([]removalChange, 0, len(writes))
	for _, card := range writes {
		// 同列重排保留完成时间和历史关闭来源。只有移动项能跨列，进入完成列盖时间，重开清除原关闭信息。
		var res sql.Result
		if card.ID != in.ID {
			// 一列可以同时容纳待办和进行中。挤压重排只写邻居位置，不能把它们改成移动项的状态。
			res, err = tx.ExecContext(ctx, `UPDATE projects_tasks SET sort_order=?,updated_at=? WHERE id=? AND project_id=? AND recycled_at IS NULL`, card.Order, now, card.ID, projectID)
		} else {
			// 同列排序保留取消依据。重开时和状态一起清除，防止进度读到工作中却仍被排除的任务。
			res, err = tx.ExecContext(ctx, `UPDATE projects_tasks SET sort_order=?,updated_at=?,column_id=?,return_column_id=?,return_semantic=?,work_json=coalesce(?,work_json),
    end_reason=CASE WHEN ?='done' THEN end_reason ELSE '' END,
    done_at=CASE WHEN status=? THEN done_at WHEN ?='done' THEN ? ELSE NULL END,
    closed_by_commit=CASE WHEN status=? THEN closed_by_commit ELSE '' END,status=?
    WHERE id=? AND project_id=? AND recycled_at IS NULL`, card.Order, now, next.ColumnID, next.ReturnID, next.ReturnSemantic, work, in.To, in.To, in.To, now, in.To, in.To, card.ID, projectID)
		}
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, errTaskConflict
		}
		pending = append(pending, removalChange{kind: "task", id: card.ID, at: now})
	}
	// 只有移动项离开原列或改变状态才产生事件，邻居位置调整和同列重排不产生历史。
	updated := prior
	updated.Status = in.To
	if in.To != TaskDone {
		updated.EndReason = ""
	}
	change := board.TaskChange(&prior, updated, false, source.ID != dest.ID)
	if err = recordPlanChange(tx, projectID, in.ID, "", prior.Iteration, updated.Iteration, now, change); err != nil {
		return 0, err
	}
	if err = stageRemovals(tx, pending); err != nil {
		return 0, err
	}
	if receipt != nil {
		if err = receipt.save(ctx, tx, in.ID, now, pending); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	// 同步内核使用独立连接，失败保留尚未确认的序号。启动恢复或原操作重试只补登未完成的部分。
	if err = s.flushRemovals(pending, nil); err != nil {
		return len(writes), errPositionPending
	}
	return len(writes), nil
}

// columnScope 保存目标列、同一完成状态的有效标识，以及只能按兼容状态定位的旧卡片去向。
type columnScope struct {
	id, ids, fallback string
	done              bool
}

// 三个邻居查询共用参数化条件。优先按标识定位，缺列时才按状态回退，混合工作列也不能包含已完成任务。
const columnFilter = `((status='done')=? AND (column_id=? OR (status IN (SELECT value FROM json_each(?)) AND column_id NOT IN (SELECT value FROM json_each(?)))))`

// scopeForColumn 接收 layout（事务内布局）、dest（目标列），返回 SQL 绑定值或编码错误。
// 用领域规则逐一解析每种状态的默认去向，合并工作列后不依赖显示名称判断归属。
func scopeForColumn(layout board.Layout, dest board.Column) (columnScope, error) {
	ids, fallback := []string{}, []string{}
	done := dest.Status() == TaskDone
	for _, c := range layout.Columns() {
		if (c.Status() == TaskDone) == done {
			ids = append(ids, c.ID)
		}
	}
	for _, status := range []string{TaskTodo, TaskDoing, TaskDone} {
		if layout.Resolve("", status).ID == dest.ID {
			fallback = append(fallback, status)
		}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return columnScope{}, err
	}
	missing, err := json.Marshal(fallback)
	return columnScope{id: dest.ID, done: done, ids: string(raw), fallback: string(missing)}, err
}

// nextColumnOrder 接收 tx（当前任务事务）、layout（同一快照中的列）和 task（目标任务），返回列尾位置或读取错误。
// 与拖动共用实际列边界，合并工作列后旧状态不同的卡片也要参与列尾计算，避免保存后插入可见列表中间。
func nextColumnOrder(tx *sql.Tx, layout board.Layout, task Task) (int, error) {
	scope, err := scopeForColumn(layout, layout.Resolve(task.ColumnID, task.Status))
	if err != nil {
		return 0, err
	}
	var order int
	err = tx.QueryRow(`SELECT COALESCE(MAX(sort_order),0)+? FROM projects_live_tasks WHERE project_id=? AND `+columnFilter,
		board.Step, task.ProjectID, scope.done, scope.id, scope.fallback, scope.ids).Scan(&order)
	return order, err
}
