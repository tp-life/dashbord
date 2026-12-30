// 任务抽屉只读取同一项目的直接子项和一级父任务摘要。可见性、搜索页和确认依据只在本机临时使用，不同步或备份。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// familyTask 标识可选的一级父任务。编号只用于搜索和显示，持久关系始终使用稳定标识。
type familyTask struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// familyChild 是完成前要核对的直接子项。版本使用与写事务相同的 UTC 表示，保留纳秒精度。
type familyChild struct {
	familyTask
	Status    string    `json:"status"`
	EndReason string    `json:"end_reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// taskFamily 只展示可见子项。回收中的子项仍占用层级，不能从可见数量推断当前任务可挂到父任务下。
type taskFamily struct {
	Parent    *familyTask   `json:"parent,omitempty"`
	Children  []familyChild `json:"children"`
	CanAttach bool          `json:"can_attach"`
}

// parentSearch 是单项目候选页的检索条件，搜索词通过请求体传输，避免保存在浏览历史中。
type parentSearch struct {
	Self  string `json:"self,omitempty"`
	Query string `json:"query,omitempty"`
	After int    `json:"after,omitempty"`
}

// parentPage 按项目内唯一的任务编号翻页。重新同步可能调整编号，页面收到项目变动时重新从首页查询。
type parentPage struct {
	Items []familyTask `json:"items"`
	Next  int          `json:"next,omitempty"`
}

// handleTaskFamily 接收 w（HTTP 响应）和 r（关系读取或候选搜索请求），无返回值。
// 两个只读入口共用来源检查。失效项目、任务和跨项目请求返回相同提示，不向客户端返回数据库错误。
func (m *Module) handleTaskFamily(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var req parentSearch
	var parent string
	search := r.Method == http.MethodPost
	if search {
		if !decode(w, r, &req) {
			return
		}
	} else {
		req.Self, parent = r.URL.Query().Get("task"), r.URL.Query().Get("parent")
	}
	if len(req.Self) > 256 || len(parent) > 256 || req.After < 0 || utf8.RuneCountInString(req.Query) > 200 || strings.ContainsRune(req.Query, 0) {
		writeErr(w, http.StatusBadRequest, errors.New("请重新核对任务关系范围"))
		return
	}
	result, err := m.st.loadTaskFamily(r.Context(), chi.URLParam(r, "id"), req, parent, search)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("当前项目或任务不可用"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("暂时无法核对任务关系"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// loadTaskFamily 接收 ctx（请求上下文）、project（项目标识）、req（检索条件）、parent（当前父级）和 search（是否查候选）。
// 返回任务关系或候选页及读取错误。来源和目标共享只读快照，不占写锁。保存时仍由写事务再次校验。
func (s *Store) loadTaskFamily(ctx context.Context, project string, req parentSearch, parent string, search bool) (any, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	canAttach, err := familyScope(ctx, tx, project, req.Self)
	if err != nil {
		return nil, err
	}
	var result any
	if search {
		result, err = parentCandidates(ctx, tx, project, req, canAttach)
	} else {
		result, err = readTaskFamily(ctx, tx, project, req.Self, parent, canAttach)
	}
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

// familyScope 接收 ctx（请求上下文）、tx（只读事务）、project 和 self（项目及任务标识），返回是否允许新增父级或来源失效错误。
// 与 validateParent 保持相同的子项判定。已有子项只限制新增父级，不妨碍解除失效关系。
func familyScope(ctx context.Context, tx *sql.Tx, project, self string) (bool, error) {
	var canAttach bool
	err := tx.QueryRowContext(ctx, `SELECT ?2='' OR NOT EXISTS(
 SELECT 1 FROM projects_tasks WHERE project_id=?1 AND parent_task_id=?2)
 FROM projects_live_items p WHERE p.id=?1 AND (?2='' OR EXISTS(
 SELECT 1 FROM projects_live_tasks t WHERE t.project_id=p.id AND t.id=?2))`, project, self).Scan(&canAttach)
	return canAttach, err
}

// readTaskFamily 接收 ctx（请求上下文）、tx（只读事务）、project、self、parent（项目、原任务、表单选择）及 canAttach（能否挂接）。
// 返回完整直接子项与可解析的父级或读取错误。子项不能截断或受当前看板筛选影响，否则无法生成完整的例外清单。
func readTaskFamily(ctx context.Context, tx *sql.Tx, project, self, parent string, canAttach bool) (taskFamily, error) {
	out := taskFamily{CanAttach: canAttach, Children: []familyChild{}}
	if canAttach && parent != "" && parent != self {
		var row familyTask
		err := tx.QueryRowContext(ctx, `SELECT id,number,title FROM projects_live_tasks
 WHERE project_id=? AND id=? AND parent_task_id IS NULL`, project, parent).Scan(&row.ID, &row.Number, &row.Title)
		if err == nil {
			out.Parent = &row
		} else if !errors.Is(err, sql.ErrNoRows) {
			return taskFamily{}, err
		}
	}
	if self == "" || canAttach {
		return out, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,number,title,status,end_reason,updated_at FROM projects_live_tasks
 WHERE project_id=? AND parent_task_id=? ORDER BY id`, project, self)
	if err != nil {
		return taskFamily{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var child familyChild
		if err := rows.Scan(&child.ID, &child.Number, &child.Title, &child.Status, &child.EndReason, &child.UpdatedAt); err != nil {
			return taskFamily{}, err
		}
		child.UpdatedAt = child.UpdatedAt.UTC()
		out.Children = append(out.Children, child)
	}
	return out, rows.Err()
}

// parentCandidates 接收 ctx（请求上下文）、tx（只读事务）、project（项目标识）、req（检索条件）和 canAttach（能否挂接）。
// 返回至多五十项同项目候选及下一位置或查询错误。利用项目编号唯一索引翻页，不读取描述、提交、检查项或依赖图。
func parentCandidates(ctx context.Context, tx *sql.Tx, project string, req parentSearch, canAttach bool) (parentPage, error) {
	out := parentPage{Items: []familyTask{}}
	if !canAttach {
		return out, nil
	}
	const size = 50
	rows, err := tx.QueryContext(ctx, `SELECT id,number,title FROM projects_live_tasks
 WHERE project_id=?1 AND number>?2 AND id<>?3 AND parent_task_id IS NULL
 AND (?4='' OR instr(lower(title),lower(?4))>0 OR '#'||number=?4 OR instr(CAST(number AS TEXT),?4)>0)
 ORDER BY number LIMIT ?5`, project, req.After, req.Self, strings.TrimSpace(req.Query), size+1)
	if err != nil {
		return parentPage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Items) == size {
			out.Next = out.Items[size-1].Number
			break
		}
		var row familyTask
		if err = rows.Scan(&row.ID, &row.Number, &row.Title); err != nil {
			return parentPage{}, err
		}
		out.Items = append(out.Items, row)
	}
	return out, rows.Err()
}
