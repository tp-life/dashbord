// 项目计划回收接口。恢复只作用于已确认的项目、记录、批次和行版本，不触碰其他业务模块。
package projects

import (
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/go-chi/chi/v5"
)

// handleRecycleList 接收 w（响应写入器）、r（分页查询请求），无返回值。游标不完整或查询失败时拒绝返回部分列表。
func (m *Module) handleRecycleList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	after := recycleCursor{q.Get("before"), q.Get("kind"), q.Get("id")}
	if after != (recycleCursor{}) {
		_, err := time.Parse(time.RFC3339Nano, after.at)
		if err != nil || after.id == "" || (after.kind != "task" && after.kind != "iteration" && after.kind != "requirement" && after.kind != "milestone") {
			writeErr(w, 400, errors.New("回收站分页位置无效"))
			return
		}
	}
	// 分页读可能跨越账号切换或整机恢复。每页独立核对读取窗口，失效时不交付项目及任务标题。
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusConflict, errors.New("回收站访问范围已变化"))
		return
	}
	items, err := m.st.recycledPlan(r.Context(), chi.URLParam(r, "id"), after)
	if err != nil {
		writeErr(w, 500, errors.New("回收站读取失败，请检查数据版本后重试"))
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
	writeJSON(w, 200, map[string]any{"items": items, "more": more})
}

// handleRestorePlan 接收 w（响应写入器）及 r（恢复请求），无返回值。显式要求批次，防止缺字段的恢复被解释为回收。
func (m *Module) handleRestorePlan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind    string    `json:"kind"`
		ID      string    `json:"id"`
		Batch   string    `json:"batch"`
		Updated time.Time `json:"expected_updated_at"`
	}
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	if (in.Kind != "task" && in.Kind != "iteration" && in.Kind != "requirement" && in.Kind != "milestone") || in.Batch == "" || in.Updated.IsZero() || in.ID == "" {
		writeErr(w, http.StatusPreconditionRequired, errors.New("请重新选择待恢复记录"))
		return
	}
	err := m.st.changeRecycle(r.Context(), in.Kind, in.ID, removalVersion{chi.URLParam(r, "id"), in.Updated}, in.Batch)
	m.recycleResult(w, "恢复项目计划", err)
}

// recycleResult 以 w（响应写入器）、summary（刷新摘要）及 err（操作结果）完成请求，无返回值。
// 只有已提交的变更才能刷新看板和日历。数据库细节不发送给浏览器。
func (m *Module) recycleResult(w http.ResponseWriter, summary string, err error) {
	switch {
	case errors.Is(err, errRecyclePending):
		m.planChanged(summary)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "sync_pending": true, "warning": errRecyclePending.Error()})
	case errors.Is(err, errProjectBusy):
		writeErr(w, http.StatusConflict, errProjectBusy)
	case errors.Is(err, errRemovalConflict), errors.Is(err, lifecycle.ErrChanged):
		writeErr(w, http.StatusConflict, lifecycle.ErrChanged)
	case errors.Is(err, ErrNotFound):
		storeErr(w, err)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, errors.New("操作未完成，请刷新后核对数据版本"))
	default:
		m.planChanged(summary)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
