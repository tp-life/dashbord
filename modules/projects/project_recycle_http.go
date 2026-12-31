// 项目回收接口与计划单项回收分开。只有确认了当前影响范围的客户端才可以改变父项可见性。
package projects

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// handleProjectImpact 根据 r（*http.Request）的项目标识查询预检，向 w（http.ResponseWriter）返回摘要，无返回值。
// 拒绝缓存带当前版本的预览结果。读取故障不显示部分统计或底层错误详情。
func (m *Module) handleProjectImpact(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	window := m.confirmationFor(r)
	out, _, err := m.previewProject(r.Context(), chi.URLParam(r, "id"), window)
	if errors.Is(err, errRemovalConflict) || window != m.confirmationFor(r) {
		writeErr(w, http.StatusConflict, errors.New("项目确认窗口已变化，请重新预览"))
		return
	}
	if errors.Is(err, errConflictIndexIncomplete) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, ErrNotFound) {
		storeErr(w, err)
		return
	}
	if err != nil {
		writeErr(w, 500, errors.New("无法完整核对项目范围，请刷新或检查数据版本"))
		return
	}
	writeJSON(w, 200, out)
}

// handleProjectBatch 接收 w（响应）和 r（确认请求），无返回值。动作必须与批次同时核对，防止缺失批次被解释为回收。
func (m *Module) handleProjectBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		Token  string `json:"token"`
		Batch  string `json:"batch"`
	}
	if !decodeProjectRequest(w, r, &req) {
		return
	}
	if req.Token == "" || !((req.Action == "recycle" && req.Batch == "") || (req.Action == "restore" && req.Batch != "")) {
		writeErr(w, http.StatusPreconditionRequired, errors.New("请重新预览本次项目操作"))
		return
	}
	err := m.changeProject(r.Context(), chi.URLParam(r, "id"), req.Token, req.Batch, m.confirmationFor(r))
	summary := "项目已移入回收站"
	if req.Action == "restore" {
		summary = "项目已恢复"
	}
	m.recycleResult(w, summary, err)
}

// recycledProject 是跨项目回收站的最小投影。只返回显示字段，恢复必须另取预览和原批次。
type recycledProject struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Batch   string    `json:"batch"`
	At      time.Time `json:"recycled_at"`
	Expires time.Time `json:"expires_at"`
}

// recycledProjects 使用 ctx（请求上下文）、before 和 id（时间与标识游标）读取回收项目。
// 单次只读查询返回最多 51 条摘要或扫描错误。直接投影嵌套字段，不载入大项目的成员数组。
func (s *Store) recycledProjects(ctx context.Context, before, id string) ([]recycledProject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,json_extract(lifecycle_json,'$.batch'),recycled_at,json_extract(lifecycle_json,'$.expires_at')
 FROM projects_items WHERE recycled_at IS NOT NULL AND (?='' OR (recycled_at,id)<(?,?))
 ORDER BY recycled_at DESC,id DESC LIMIT 51`, before, before, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []recycledProject{}
	for rows.Next() {
		var row recycledProject
		var start, end string
		if err = rows.Scan(&row.ID, &row.Name, &row.Batch, &start, &end); err != nil {
			return nil, err
		}
		if row.At, err = time.Parse(time.RFC3339Nano, start); err != nil {
			return nil, err
		}
		if row.Expires, err = time.Parse(time.RFC3339Nano, end); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// handleRecycledProjects 接收 w（响应）及 r（分页请求），无返回值。游标不完整返回 400，查询故障拒绝展示残缺列表。
func (m *Module) handleRecycledProjects(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, id := q.Get("before"), q.Get("id")
	if before != "" || id != "" {
		if _, err := time.Parse(time.RFC3339Nano, before); err != nil || id == "" {
			writeErr(w, 400, errors.New("项目分页位置已失效"))
			return
		}
	}
	// 分页读可能跨越账号切换或整机恢复。每页独立核对读取窗口，失效时不交付项目及任务标题。
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusConflict, errors.New("回收站访问范围已变化"))
		return
	}
	items, err := m.st.recycledProjects(r.Context(), before, id)
	if err != nil {
		writeErr(w, 500, errors.New("无法读取项目回收站"))
		return
	}
	if owner != m.windowReader(r) || r.Context().Err() != nil {
		writeErr(w, http.StatusConflict, errors.New("请重新读取当前工作区的回收站"))
		return
	}
	more := len(items) > 50
	if more {
		items = items[:50]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"items": items, "more": more})
}
