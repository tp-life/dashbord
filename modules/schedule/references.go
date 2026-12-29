// 日程与待办关联查询只在本模块内解析弱引用。结果为请求级投影，不写入同步、备份或磁盘缓存。
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// referenceLookupV1 的调用方只持有标识，不得通过查询获取正文、配置或凭据。
const referenceLookupV1 = "schedule.references.v1"

// lookupReferences 接收 ctx（context.Context）、caller（broker.Caller）和 arg（any，须为含查询类型和标识的 json.RawMessage）。
// 返回日程与待办摘要数组或鉴权、参数、存储错误。只认可总线认证的内置索引，不能用请求体伪造身份。
func (m *Module) lookupReferences(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "refs" {
		return nil, broker.ErrCapabilityDenied
	}
	var query struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, &query) != nil || strings.TrimSpace(query.ID) == "" {
		return nil, errors.New("无效的关联目标")
	}
	if m.st == nil || m.st.wb == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	return m.st.referenceItems(ctx, query.Kind, query.ID)
}

// scheduleReference 保留索引所需标题和时间摘要，不读取描述、地点、提醒或重复规则。
type scheduleReference struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	ProjectID string `json:"project_id,omitempty"`
	NoteID    string `json:"note_id,omitempty"`
}

// referenceItems 接收 ctx（context.Context）、kind（string，关联对象类型）与 id（string，目标标识）。
// 返回未删除的事件与待办，类型无效、查询或扫描失败时返回错误。
func (s *scheduleStore) referenceItems(ctx context.Context, kind, id string) ([]scheduleReference, error) {
	// 列名和表名只取自固定模板。两种来源共用一条只读语句，确保拿到同一快照，不持有跨模块事务或写锁。
	event := `SELECT 'event' AS kind,id,title,'日程 · ' || start_at,coalesce(project_id,''),coalesce(note_id,'') FROM schedule_events WHERE deleted_at IS NULL AND `
	todo := `SELECT 'todo' AS kind,id,title,CASE WHEN done<>0 THEN '待办 · 已完成' ELSE '待办' END,coalesce(project_id,''),coalesce(note_id,'') FROM schedule_todos WHERE deleted_at IS NULL AND `
	var sqlText string
	args := []any{id}
	switch kind {
	case "event":
		sqlText = event + "id=?"
	case "todo":
		sqlText = todo + "id=?"
	case "project", "note":
		predicate := kind + "_id=?"
		sqlText = event + predicate + " UNION ALL " + todo + predicate
		args = append(args, id)
	default:
		return nil, errors.New("无效的日程关联类型")
	}
	rows, err := s.db().QueryContext(ctx, sqlText+" ORDER BY kind,id LIMIT 100", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []scheduleReference{}
	for rows.Next() {
		var item scheduleReference
		if err := rows.Scan(&item.Kind, &item.ID, &item.Title, &item.Subtitle, &item.ProjectID, &item.NoteID); err != nil {
			return nil, err
		}
		// 反查只带回当前目标标识。不能通过项目反查同时取得关联笔记标识，反向亦然。
		if kind == "project" {
			item.NoteID = ""
		}
		if kind == "note" {
			item.ProjectID = ""
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
