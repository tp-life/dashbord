// 快捷键接口只接受完整编辑基线或单独的登记恢复请求，禁止在请求中传递执行指令。
package projects

import (
	"errors"
	"io"
	"net/http"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/projects/domain/shortcuts"
)

// handleShortcuts 接收 w（响应流）与请求，写回包含默认值和本机版本的目录或读取错误，无返回值。
func (m *Module) handleShortcuts(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	set, err := shortcutRows(m.st.db)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("读取项目快捷键失败"))
		return
	}
	writeJSON(w, http.StatusOK, set)
}

// handleSaveShortcuts 接收 w（响应流）和 r（请求），返回空，通过状态码区分输入、版本和登记故障。
// 空值不能隐式表示停用，因此逐项要求明确的字符串，重试也不能夹带其他修改。
func (m *Module) handleSaveShortcuts(w http.ResponseWriter, r *http.Request) {
	var cmd struct {
		Keys     map[string]*string `json:"keys"`
		Expected map[string]string  `json:"expected"`
		Retry    bool               `json:"retry"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !validOptionMessage(body, &cmd) || cmd.Retry && (cmd.Keys != nil || cmd.Expected != nil) || !cmd.Retry && cmd.Expected == nil {
		writeErr(w, http.StatusBadRequest, shortcuts.ErrInvalid)
		return
	}
	if cmd.Retry {
		if err = m.st.recoverShortcuts(); err != nil {
			err = errShortcutPending
		}
	} else {
		keys := make(map[string]string, len(cmd.Keys))
		for id, key := range cmd.Keys {
			if key == nil {
				writeErr(w, http.StatusBadRequest, shortcuts.ErrInvalid)
				return
			}
			keys[id] = *key
		}
		err = m.st.saveShortcuts(keys, cmd.Expected)
	}
	if err == nil || errors.Is(err, errShortcutPending) {
		m.publish(events.Event{Type: "preferences.changed", Source: "projects", Summary: "项目快捷键已更新"})
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
	case errors.Is(err, shortcuts.ErrChanged):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, shortcuts.ErrInvalid), errors.Is(err, shortcuts.ErrConflict):
		writeErr(w, http.StatusBadRequest, err)
	case errors.Is(err, errShortcutPending):
		writeErr(w, http.StatusServiceUnavailable, err)
	default:
		writeErr(w, http.StatusServiceUnavailable, errors.New("快捷键保存未确认，请刷新后核对"))
	}
}
