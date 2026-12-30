// 项目显示偏好接口。客户端只能提交预设和入口枚举，不能通过设置修改服务端权限或模块启用状态。
package projects

import (
	"errors"
	"io"
	"net/http"

	"dashbord/modules/projects/domain/presentation"
	"github.com/tp-life/workbench/events"
)

// handleDisplay 接收 w（响应流）和请求，返回完整的编辑基线。读取错误不写入默认配置，无函数返回值。
func (m *Module) handleDisplay(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	set, err := m.st.displayOptions()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("读取项目显示设置失败"))
		return
	}
	writeJSON(w, http.StatusOK, set)
}

// handleSaveDisplay 接收 w（响应流）与 r（用户请求），无返回值。保存和补登记互斥，失败时不能用最新版本重放旧选择。
func (m *Module) handleSaveDisplay(w http.ResponseWriter, r *http.Request) {
	var cmd struct {
		Values   map[string]string `json:"values"`
		Expected map[string]string `json:"expected"`
		Retry    bool              `json:"retry"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil || !validOptionMessage(raw, &cmd) || cmd.Retry && (cmd.Values != nil || cmd.Expected != nil) || !cmd.Retry && cmd.Expected == nil {
		writeErr(w, http.StatusBadRequest, presentation.ErrInvalid)
		return
	}
	if cmd.Retry {
		if err = m.st.recoverOptions(displayGroup); err != nil {
			err = errDisplayPending
		}
	} else {
		err = m.st.saveDisplay(cmd.Values, cmd.Expected)
	}
	if err == nil || errors.Is(err, errDisplayPending) {
		m.publish(events.Event{Type: "preferences.changed", Source: "projects", Summary: "项目显示设置已更新"})
	}
	switch {
	case err == nil:
		m.handleDisplay(w, r)
	case errors.Is(err, presentation.ErrChanged):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, presentation.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err)
	case errors.Is(err, errDisplayPending):
		writeErr(w, http.StatusServiceUnavailable, err)
	default:
		writeErr(w, http.StatusServiceUnavailable, errors.New("项目显示设置未确认，请刷新后核对"))
	}
}
