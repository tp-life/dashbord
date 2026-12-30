// 项目迭代的计划接口。普通编辑允许保存本机加密草稿，关闭和回收必须在线按当前版本重新确认。
package projects

import (
	"net/http"
	"time"

	"dashbord/modules/projects/domain/iteration"
	"github.com/go-chi/chi/v5"
)

// handleIterations 接收 w（响应写入器）、r（项目请求），返回可选列表到响应，无函数返回值。
// 单次读取不返回已回收迭代，旧任务的归属标识由表单保留，查询失败不会自动解除。
func (m *Module) handleIterations(w http.ResponseWriter, r *http.Request) {
	items, err := readIterations(m.st.db, chi.URLParam(r, "id"), false)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// handleSaveIteration 接收 w（响应写入器）与 r（创建或修改意图），无返回值。版本变化时要求重新读取，提交后通知计划面板。
func (m *Module) handleSaveIteration(w http.ResponseWriter, r *http.Request) {
	var cmd iterationCommand
	if !decode(w, r, &cmd) {
		return
	}
	item, changed, err := m.st.saveIteration(r.Context(), chi.URLParam(r, "id"), cmd)
	if changed {
		m.planChanged("保存迭代")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// handleIterationDraft 接收 w（响应写入器）、r（工作区手动提交的表单），无返回值。身份、项目、版本或内容错误均不签发回执。
func (m *Module) handleIterationDraft(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope     string            `json:"scope"`
		Project   string            `json:"project_id"`
		ID        string            `json:"iteration_id"`
		Operation string            `json:"operation_id"`
		Expected  *time.Time        `json:"expected_updated_at"`
		Input     iteration.Content `json:"input"`
	}
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	item, changed, err := m.st.saveIteration(r.Context(), req.Project, iterationCommand{Content: req.Input, Expected: req.Expected, Operation: req.Operation, ID: req.ID})
	if changed {
		m.planChanged("保存迭代")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "iteration": item})
}

// handleCloseIteration 接收 w（响应写入器）、r（原版本和可选决议），无返回值。预览只读，确认时拒绝过期任务集合。
func (m *Module) handleCloseIteration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var cmd closeCommand
	if !decode(w, r, &cmd) {
		return
	}
	result, changed, err := m.st.closeIteration(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "iid"), cmd)
	if changed {
		m.planChanged("结束迭代")
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleRecycleIteration 接收 w（响应写入器）、r（归属及原版本），无返回值。回收只隐藏迭代，任务与里程碑保持原状。
func (m *Module) handleRecycleIteration(w http.ResponseWriter, r *http.Request) {
	m.removePlanItem(w, r, "iteration", chi.URLParam(r, "iid"), "回收迭代")
}
