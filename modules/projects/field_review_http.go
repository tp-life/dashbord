// 项目页的冲突入口仅展示本模块能逐组处理的记录。其他冲突由宿主原有的同步中心负责。
package projects

import (
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/organization"
	"github.com/go-chi/chi/v5"
)

// reviewSummary 不包含两端正文，只有用户选中一条冲突后才会读取对应实体。
type reviewSummary struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
}

// handleFieldReviews 接收 w（响应写入器）和 r（含可选上一页末项标识的请求），无返回值。
// 在字段冲突筛选之后再分页。早于 200 条普通冲突的字段记录仍可见，其他分区的正文与摘要均不返回。
// 游标对应的冲突已被处理时要求重新读取，避免把中途变化的列表误认为已经翻完。
func (m *Module) handleFieldReviews(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	list, complete, err := m.st.conflictIndex(r.Context(), true)
	if err != nil {
		writeErr(w, 500, errors.New("无法读取项目同步冲突"))
		return
	}
	const pageSize = 50
	after := r.URL.Query().Get("after")
	started := after == ""
	rows := make([]reviewSummary, 0, pageSize)
	total := 0
	next := ""
	for _, c := range list {
		if !reviewable(c) {
			continue
		}
		total++
		if !started {
			started = c.ID == after
			continue
		}
		if len(rows) == pageSize {
			next = rows[pageSize-1].ID
			continue
		}
		rows = append(rows, reviewSummary{c.ID, c.EntityType, c.Summary, c.CreatedAt})
	}
	if !started {
		writeErr(w, http.StatusConflict, errors.New("冲突列表已变化，请重新读取第一页"))
		return
	}
	writeJSON(w, 200, map[string]any{"items": rows, "other": len(list) - total, "total": total, "limited": !complete, "next": next})
}

// handleFieldReview 接收 w（响应写入器）和 r（预览或显式提交），无返回值。缺少确认、状态过期或写入失败均保留处理入口。
// 正文已提交但账本未确认时发布刷新并返回单独警告，避免调用方误认为操作已完整结束。
func (m *Module) handleFieldReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input *fieldReviewInput
	if r.Method == http.MethodPost {
		input = &fieldReviewInput{}
		if !decodeProjectRequest(w, r, input) {
			return
		}
		if input.Token == "" || len(input.Choices) == 0 {
			writeErr(w, http.StatusPreconditionRequired, errors.New("请先核对争议字段并选择版本"))
			return
		}
	}
	id := chi.URLParam(r, "conflict")
	window := m.confirmationFor(r)
	review, err := m.st.reviewConflict(r.Context(), id, input, window)
	if input == nil && window != m.confirmationFor(r) {
		writeErr(w, http.StatusConflict, errReviewStale)
		return
	}
	switch {
	case errors.Is(err, errReviewPending):
		m.planChanged("项目冲突内容已保存，等待登记")
		writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "ok": false, "warning": errReviewPending.Error()})
	case errors.Is(err, errRecyclePending):
		writeErr(w, http.StatusConflict, errPreviousReceipt)
	case errors.Is(err, organization.ErrTarget):
		writeErr(w, http.StatusConflict, organization.ErrTarget)
	case errors.Is(err, errReviewStale) || errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusConflict, errReviewStale)
	case errors.Is(err, errReviewBusy) || errors.Is(err, errProjectRestoring) || errors.Is(err, errProjectCleaning) || errors.Is(err, errRestorePending):
		writeErr(w, http.StatusConflict, errors.New("项目正在处理其他变更，请稍后重新核对"))
	case err != nil:
		writeErr(w, http.StatusBadRequest, errors.New("无法处理冲突，请检查选择、标题和里程碑归属，重新读取后再试"))
	case input == nil:
		// 标识只用于界面核对打开的记录，确认令牌仍由服务端按账本和当前正文重新计算。
		writeJSON(w, 200, map[string]any{"id": id, "token": review.Token, "rows": review.Rows})
	default:
		m.planChanged("已处理项目字段冲突")
		writeJSON(w, 200, map[string]any{"id": id, "ok": true})
	}
}
