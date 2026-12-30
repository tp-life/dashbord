// 命名视图的交互边界。请求不携带项目快照或执行目标，刷新事件只通知目录发生变化。
package projects

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/projects/domain/listview"
)

// viewCommand 由浏览器提供一次创建意图的 UUID。修改和删除必须携带用户打开时看到的本机版本。
type viewCommand struct {
	Action   string          `json:"action"`
	ID       string          `json:"id"`
	Expected string          `json:"expected"`
	View     json.RawMessage `json:"view"`
}

// handleListViews 接收 w（HTTP 响应）与请求，写入完整目录或读取错误，无返回值。打开列表不会补登或启动任何操作。
func (m *Module) handleListViews(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	out, err := m.st.listViews()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("读取已保存视图失败"))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// saveListView 接收 cmd（单条视图命令），返回本机版本及校验、并发或存储错误。补登记单独授权，不重放原操作。
func (m *Module) saveListView(cmd viewCommand) (string, error) {
	switch cmd.Action {
	case "retry":
		if cmd.ID != "" || cmd.Expected != "" || cmd.View != nil {
			return "", listview.ErrInvalid
		}
		return "", m.st.recoverViewChanges()
	case "delete":
		if cmd.View != nil || !listview.ValidID(cmd.Expected) {
			return "", listview.ErrInvalid
		}
		return m.st.writeView(cmd.ID, cmd.Expected, nil, false)
	case "replace":
		if !listview.ValidID(cmd.Expected) {
			return "", listview.ErrInvalid
		}
	case "create":
		if cmd.Expected != "" {
			return "", listview.ErrInvalid
		}
	default:
		return "", listview.ErrInvalid
	}
	v, err := decodeView(cmd.View)
	if err != nil {
		return "", listview.ErrInvalid
	}
	return m.st.writeView(cmd.ID, cmd.Expected, &v, false)
}

// handleSaveListView 接收 w（HTTP 响应）、r（请求），写回版本或可操作的错误，无返回值。
// 写入成功但出站登记中断仍通知本机刷新，避免用户以为没有落盘而再次创建。
func (m *Module) handleSaveListView(w http.ResponseWriter, r *http.Request) {
	var cmd viewCommand
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 132<<10))
	if err != nil || decodePortable(raw, &cmd) != nil {
		writeErr(w, http.StatusBadRequest, listview.ErrInvalid)
		return
	}
	revision, err := m.saveListView(cmd)
	if err == nil || revision != "" {
		m.publish(events.Event{Type: "preferences.changed", Source: "projects", Summary: "项目列表视图已更新"})
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"id": cmd.ID, "revision": revision})
	case errors.Is(err, listview.ErrInvalid), errors.Is(err, listview.ErrGroup):
		writeErr(w, http.StatusBadRequest, err)
	case errors.Is(err, listview.ErrConflict):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, errViewPending):
		writeErr(w, http.StatusServiceUnavailable, err)
	default:
		writeErr(w, http.StatusServiceUnavailable, errors.New("视图更新未确认，请刷新目录后核对"))
	}
}
