// 迭代仓储只持有本模块的数据。迭代独立出站，当前归属随任务出站，里程碑不参与关闭事务。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/projects/domain/iteration"
	"dashbord/modules/projects/domain/lifecycle"
	"github.com/google/uuid"
)

// iterationPayload 保存可跨端还原的周期、逐项决定与回收历史，不携带本机并发令牌。
type iterationPayload struct {
	iteration.Content
	ProjectID string            `json:"project_id"`
	Ending    *iteration.Result `json:"ending,omitempty"`
	Life      *lifecycle.State  `json:"lifecycle,omitempty"`
}

// validate 接收 id（稳定标识），返回非法项目、日期、关闭清单或回收状态错误。弱引用按需解析，允许目标稍后同步。
func (p iterationPayload) validate(id string) error {
	if id == "" || p.ProjectID == "" || strings.TrimSpace(p.ProjectID) != p.ProjectID {
		return errors.New("迭代缺少有效项目或标识")
	}
	return errors.Join(p.Content.Validate(), p.Ending.Validate(id), p.Life.Validate())
}

// iterationRecord 将本机编辑时间与便携正文分离。关闭时使用原版本复核，不将设备时钟写入决议。
type iterationRecord struct {
	iterationPayload
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

const iterationSelect = `SELECT id,project_id,title,cadence,start_date,end_date,ending_json,lifecycle_json,updated_at FROM projects_iterations`

var errIterationConflict = errors.New("迭代、任务或下一期已有变化，请重新预览并确认")

// scanIteration 接收 r（单行或游标），返回完整记录或数据库、格式错误。损坏的决议不能被解释为仍可结转。
func scanIteration(r rowScanner) (iterationRecord, error) {
	var item iterationRecord
	var ending sql.NullString
	var life string
	if err := r.Scan(&item.ID, &item.ProjectID, &item.Title, &item.Cadence, &item.Start, &item.End, &ending, &life, &item.UpdatedAt); err != nil {
		return item, err
	}
	if ending.Valid {
		if err := decodePortable(json.RawMessage(ending.String), &item.Ending); err != nil {
			return item, err
		}
	}
	state, err := readLifecycle(life)
	if err != nil {
		return item, err
	}
	item.Life = state
	return item, item.validate(item.ID)
}

// readIterations 接收 db（连接池或事务）、project（可选项目）与 all（是否包括回收项），返回按日历顺序排列的迭代或读取错误。
// 普通读取以活动项目为可见边界。同步与恢复复用同一查询并保留回收项，一条语句无需额外锁。
func readIterations(db projectRows, project string, all bool) ([]iterationRecord, error) {
	q := iterationSelect + " WHERE 1=1"
	var args []any
	if project != "" {
		q += " AND project_id=?"
		args = append(args, project)
	}
	if !all {
		q += " AND recycled_at IS NULL AND project_id IN (SELECT id FROM projects_live_items)"
	}
	return iterationRows(db, q, args...)
}

// iterationRows 接收 db（当前连接或事务）、q（模块构造的查询语句）和 args（绑定值），返回按日期和标识排序的迭代或读取错误。
// 候选集与完整列表共用同一排序。结转预览不应读取往期的整份决议，避免累计历史拖慢新一期的预览与写入。
func iterationRows(db projectRows, q string, args ...any) ([]iterationRecord, error) {
	rows, err := db.Query(q+" ORDER BY start_date,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []iterationRecord{}
	for rows.Next() {
		item, err := scanIteration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// requireOpenIteration 接收 tx（任务写事务）、project、id（项目和目标迭代），返回不可分配或查询错误。
// 不给任务建立硬外键。只有新选中的目标必须仍在本项目且未结束，防止跨项目误认和提交到已关闭迭代。
func requireOpenIteration(tx *sql.Tx, project, id string) error {
	var ok bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_iterations WHERE id=? AND project_id=? AND recycled_at IS NULL AND ending_json IS NULL)", id, project).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errIterationConflict
	}
	return nil
}

// putIteration 接收 tx（当前事务）、item（完整迭代）及 local（是否本地修改），返回归属、内容或数据库错误。
// 冲突更新不能改变父项目。仅本地操作写入待登记时间，远端合入和快照恢复绝不重复发出。
func putIteration(tx *sql.Tx, item iterationRecord, local bool) error {
	if err := item.validate(item.ID); err != nil {
		return err
	}
	life, err := lifecycleJSON(item.Life)
	if err != nil {
		return err
	}
	var ending, pending any
	if item.Ending != nil {
		raw, err := json.Marshal(item.Ending)
		if err != nil {
			return err
		}
		ending = string(raw)
	}
	parent := "projects_items"
	if local {
		parent = "projects_live_items"
		pending = item.UpdatedAt
	}
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM "+parent+" WHERE id=?)", item.ProjectID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	res, err := tx.Exec(`INSERT INTO projects_iterations(id,project_id,title,cadence,start_date,end_date,ending_json,lifecycle_json,updated_at,recycle_pending_at)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,cadence=excluded.cadence,
 start_date=excluded.start_date,end_date=excluded.end_date,ending_json=excluded.ending_json,lifecycle_json=excluded.lifecycle_json,
 updated_at=excluded.updated_at,recycle_pending_at=excluded.recycle_pending_at WHERE projects_iterations.project_id=excluded.project_id`,
		item.ID, item.ProjectID, item.Title, item.Cadence, item.Start, item.End, ending, life, item.UpdatedAt, pending)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errIterationConflict
	}
	return nil
}

// iterationCommand 只接受用户可编辑的日历字段和乐观并发条件。关闭、回收均有独立入口。
type iterationCommand struct {
	iteration.Content
	ID        string     `json:"id"`
	Operation string     `json:"operation_id"`
	Expected  *time.Time `json:"expected_updated_at"`
}

// saveIteration 接收 ctx（上下文）、project（所属项目）和 cmd（编辑内容），返回规范记录、是否提交及校验、并发或登记错误。
// 创建按操作号和项目确定身份。确认与写入共用事务，重发相同内容只补登记，不能覆盖关闭结果或其他设备的新版本。
func (s *Store) saveIteration(ctx context.Context, project string, cmd iterationCommand) (iterationRecord, bool, error) {
	var zero iterationRecord
	if !validDraftTarget(cmd.Operation, project, cmd.ID, cmd.Expected) {
		return zero, false, errors.New("请核对迭代操作号和原版本")
	}
	cmd.Title = strings.TrimSpace(cmd.Title)
	period, err := iteration.Period(cmd.Cadence, cmd.Start, cmd.End)
	if err != nil {
		return zero, false, err
	}
	cmd.Window = period
	if err = cmd.Content.Validate(); err != nil {
		return zero, false, err
	}
	id := cmd.ID
	if id == "" {
		op, _ := uuid.Parse(cmd.Operation)
		id = uuid.NewSHA1(op, []byte("projects.iteration.v1/"+project)).String()
	}
	if err = s.beginProjectWrite(); err != nil {
		return zero, false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	current, err := scanIteration(tx.QueryRow(iterationSelect+" WHERE id=? AND project_id=? AND recycled_at IS NULL AND project_id IN (SELECT id FROM projects_live_items)", id, project))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return zero, false, err
	}
	if err == nil && current.Content == cmd.Content {
		if err = tx.Rollback(); err != nil {
			return zero, false, err
		}
		if err = s.recoverEntityReceipt("iteration", id); err != nil {
			return zero, false, errors.Join(errRecyclePending, err)
		}
		return current, false, nil
	}
	if cmd.ID != "" {
		if err != nil || current.Ending != nil || cmd.Expected == nil || !current.UpdatedAt.Equal(*cmd.Expected) {
			return zero, false, errIterationConflict
		}
	} else {
		// 被回收的同操作记录也占用身份。不能通过重试创建覆盖隐藏记录或清空历史。
		var used bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_iterations WHERE id=?)", id).Scan(&used); err != nil {
			return zero, false, err
		}
		if used {
			return zero, false, errIterationConflict
		}
	}
	current.ID, current.ProjectID, current.Content, current.UpdatedAt = id, project, cmd.Content, time.Now().UTC()
	if err = putIteration(tx, current, true); err != nil {
		return zero, false, err
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	if err = s.recoverEntityReceipt("iteration", id); err != nil {
		return zero, true, errors.Join(errRecyclePending, err)
	}
	return current, true, nil
}
