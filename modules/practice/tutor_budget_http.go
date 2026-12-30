// 预算操作沿用导师的面板身份检查，不向页面暴露本机计费流水以外的服务商资料。客户端不能指定记账实例或跳过父版本核对。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
	"time"
)

// handleBudget 接收已经过身份校验的响应 w 与请求 r，处理预算版本保存和月日统计，无返回值。格式、冲突和存储失败分别报告。
func (m *Module) handleBudget(w http.ResponseWriter, r *http.Request) {
	route := ""
	var preview *application.TutorRoute
	if m.Tutor != nil {
		if dest, err := m.Tutor.Destination(); err == nil {
			route = dest.PriceKey()
			preview = &dest
		}
	}
	if r.Method == http.MethodPost {
		var edit struct {
			ID      string             `json:"id"`
			Parents []string           `json:"parents"`
			Limits  domain.TutorLimits `json:"limits"`
			Route   string             `json:"route"`
			Confirm bool               `json:"confirm"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&edit) != nil || dec.Decode(new(any)) != io.EOF || !edit.Confirm || uuid.Validate(edit.ID) != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查额度并明确确认此次修改"})
			return
		}
		if edit.Limits.BindsRoute() && (route == "" || edit.Route != route) {
			writeJSON(w, 409, map[string]string{"error": "当前模型与预览不符，请刷新后重新核对用途和单价"})
			return
		}
		if !edit.Limits.BindsRoute() {
			route = ""
		}
		if err := m.Store.saveBudget(edit.ID, edit.Parents, edit.Limits, route); err != nil {
			var rejected application.BudgetRejected
			if errors.As(err, &rejected) {
				writeJSON(w, 409, map[string]string{"error": rejected.Error()})
			} else {
				writeJSON(w, 503, map[string]string{"error": "未能保存预算，请刷新后核对"})
			}
			return
		}
		m.tutorGate.InvalidateBudget()
		m.emitChanged()
		writeJSON(w, 200, map[string]bool{"saved": true})
		return
	}
	// 规则与占用共用一致的读取快照。切勿在另一台未取得记账身份的服务上展示可支用余额。
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "预算暂不可用"})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	policy, local, err := unit.budgetPolicy()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "无法核对预算版本"})
		return
	}
	current, blocked := policy.Current(local)
	out := map[string]any{"policy": policy, "editable": policy.CanEdit(local), "current": current, "route": route, "destination": preview}
	if blocked != nil {
		out["blocked"] = blocked.Error()
	}
	if policy.CanEdit(local) && len(policy.Heads) <= 1 {
		day, month, err := unit.budgetMeters(time.Now())
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "无法读取预算用量"})
			return
		}
		out["today"], out["month"] = day, month
	}
	if err = tx.Commit(); err != nil {
		writeJSON(w, 503, map[string]string{"error": "预算读取中断"})
		return
	}
	writeJSON(w, 200, out)
}
