// 前置任务选择器只返回本次编辑需要的摘要。标题、游标与可选性随当前快照失效，属于本机临时投影，不同步或备份。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

const prerequisitePageSize = 50

// prerequisiteRequest 区分搜索和按标识复核。已选页即使没有可读结果也不能退化为搜索全部任务。
type prerequisiteRequest struct {
	Self  string   `json:"self,omitempty"`
	Mode  string   `json:"mode"`
	IDs   []string `json:"ids,omitempty"`
	Query string   `json:"query,omitempty"`
	After string   `json:"after,omitempty"`
}

// prerequisiteSummary 只展示用户识别目标需要的字段。无法判定时不披露环路路径、不可见祖先或人工越过记录。
type prerequisiteSummary struct {
	ID          string `json:"id"`
	ProjectName string `json:"project_name"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	EndReason   string `json:"end_reason,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

// prerequisitePage 只为搜索返回下一页位置。已选任务的顺序始终由编辑表单持有，缺失标识不回显。
type prerequisitePage struct {
	Items []prerequisiteSummary `json:"items"`
	Next  string                `json:"next,omitempty"`
}

// valid 无参数，返回请求形状是否合法，无异常。沿用关系标识长度边界，避免错误模式扩大读取范围。
func (req prerequisiteRequest) valid() bool {
	if len(req.Self) > 256 || len(req.After) > 256 || strings.ContainsRune(req.Query, 0) {
		return false
	}
	if req.Mode == "search" {
		return req.IDs == nil && utf8.RuneCountInString(req.Query) <= 200
	}
	if req.Mode != "selected" || req.After != "" || req.Query != "" || len(req.IDs) == 0 || len(req.IDs) > prerequisitePageSize {
		return false
	}
	seen := map[string]bool{}
	for _, id := range req.IDs {
		if id == "" || len(id) > 256 || id != strings.TrimSpace(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// handlePrerequisites 接收 w（HTTP 响应）与 r（只读查询请求），无返回值。搜索词只在请求体传输，错误不携带数据库细节。
func (m *Module) handlePrerequisites(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var req prerequisiteRequest
	if !decode(w, r, &req) {
		return
	}
	if !req.valid() {
		writeErr(w, http.StatusBadRequest, errors.New("请重新选择前置任务范围"))
		return
	}
	page, err := m.st.prerequisites(r.Context(), chi.URLParam(r, "id"), req)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, errors.New("当前项目或任务不可用"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("无法核对前置任务"))
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// prerequisites 接收 ctx（请求上下文）、project（string，编辑所属项目）及 req（已校验查询），返回当页摘要或范围、读取错误。
// 来源、目标和依赖闭包共用一次只读事务，不占写锁。翻页开启新快照，最终保存仍由写事务核对最新关系。
func (s *Store) prerequisites(ctx context.Context, project string, req prerequisiteRequest) (prerequisitePage, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return prerequisitePage{}, err
	}
	defer tx.Rollback()
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM projects_live_items p WHERE p.id=?1
 AND (?2='' OR EXISTS(SELECT 1 FROM projects_live_tasks t WHERE t.project_id=p.id AND t.id=?2))`, project, req.Self).Scan(&exists)
	if err != nil {
		return prerequisitePage{}, err
	}
	page, err := prerequisiteRows(ctx, tx, req)
	if err != nil {
		return prerequisitePage{}, err
	}
	// 只展开当前页可见任务的前置链。已完成任务同样可能因离线成环或上游回收失去资格。
	roots := make(map[string]bool, len(page.Items))
	for _, row := range page.Items {
		roots[row.ID] = true
	}
	// 接收 statement（SQL 字符串）和 args（绑定参数），返回当前快照的行或查询错误，切换页面后取消读取。
	query := func(statement string, args ...any) (*sql.Rows, error) {
		return tx.QueryContext(ctx, statement, args...)
	}
	graph, err := readDependencyNodes(query, roots)
	if err != nil {
		return prerequisitePage{}, err
	}
	invalid := graph.UnusablePrerequisites(req.Self)
	for i, row := range page.Items {
		_, present := graph[row.ID]
		page.Items[i].Unavailable = !present || invalid[row.ID]
	}
	return page, tx.Commit()
}

// prerequisiteRows 接收 ctx（请求上下文）、tx（来源已核对的只读事务）与 req（查询条件），返回单页或查询、解码错误。
// 按稳定任务标识切页，避免重排和编号变更造成重复。可见视图排除已回收项目与任务，归档项目仍可提供前置证明。
func prerequisiteRows(ctx context.Context, tx *sql.Tx, req prerequisiteRequest) (prerequisitePage, error) {
	// 先按任务标识找候选，再按项目主键回读显示名。固定驱动表，避免按项目逐个取任务并全量排序。
	statement := `SELECT t.id,p.name,t.number,t.title,t.status,t.end_reason
 FROM projects_live_tasks t CROSS JOIN projects_live_items p ON p.id=t.project_id WHERE t.id<>?1`
	args := []any{req.Self}
	if req.Mode == "selected" {
		raw, err := json.Marshal(req.IDs)
		if err != nil {
			return prerequisitePage{}, err
		}
		statement += " AND t.id IN (SELECT value FROM json_each(?2))"
		args = append(args, string(raw))
	} else {
		statement += " AND t.id>?2"
		args = append(args, req.After)
		if term := strings.TrimSpace(req.Query); term != "" {
			// 项目名的匹配集合只算一次。标题使用与部分索引一致的表达式，百分号和下划线按字面匹配。
			// 仍在调用方的只读快照中检索，任何命中都要经过可见视图，不能由索引推断项目是否可用。
			statement += ` AND (instr(lower(t.title),lower(?3))>0 OR t.project_id IN
 (SELECT id FROM projects_live_items WHERE instr(lower(name),lower(?3))>0)`
			args = append(args, term)
			// 带井号的编号只接受十进制原文，避免把 #01 或 #+1 扩大为 #1。其他文本仍可命中标题或项目名。
			// 普通编号保留子串匹配。确定不可能出现在十进制整数中的文字无需逐条转换编号。
			if digits, ok := strings.CutPrefix(term, "#"); ok {
				if n, err := strconv.ParseInt(digits, 10, 64); err == nil && strconv.FormatInt(n, 10) == digits {
					statement += " OR t.number=?4"
					args = append(args, n)
				}
			} else if strings.Trim(term, "-0123456789") == "" {
				statement += " OR instr(CAST(t.number AS TEXT),?3)>0"
			}
			statement += ")"
		}
	}
	statement += " ORDER BY t.id LIMIT ?"
	rows, err := tx.QueryContext(ctx, statement, append(args, prerequisitePageSize+1)...)
	if err != nil {
		return prerequisitePage{}, err
	}
	defer rows.Close()
	page := prerequisitePage{Items: []prerequisiteSummary{}}
	for rows.Next() {
		var row prerequisiteSummary
		if err = rows.Scan(&row.ID, &row.ProjectName, &row.Number, &row.Title, &row.Status, &row.EndReason); err != nil {
			return prerequisitePage{}, err
		}
		// 多取一条仅用于判断是否还有下一页。游标指向最后一条已展示的记录，不跳过探测行。
		if len(page.Items) == prerequisitePageSize {
			page.Next = page.Items[len(page.Items)-1].ID
			break
		}
		page.Items = append(page.Items, row)
	}
	return page, rows.Err()
}
