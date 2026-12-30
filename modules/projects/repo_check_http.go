// 项目模块的手动刷新流和单仓状态读取。客户端仅能建议已有项目的执行顺序，不能指定工作目录或任意 Git 参数。
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// handleCheckStream 接收 w（HTTP 响应）和 r（含优先标识的 POST 请求），无返回值。
// 建流前用 HTTP 错误表示失败，之后由显式完成帧区分正常结束与连接中断。断开即解除订阅。
func (m *Module) handleCheckStream(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Priority []string `json:"priority"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input) != nil || len(input.Priority) > 128 {
		writeErr(w, http.StatusBadRequest, errors.New("仓库检查顺序无效"))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("当前连接不支持进度推送"))
		return
	}
	targets, err := m.st.checkTargets(r.Context(), "", 0)
	if err != nil {
		storeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	// send 接收进度值（any），返回编码或写入错误。沿用内核流的 delta 信封，每帧包含一个完整 JSON 事件。
	send := func(value any) error {
		payload, err := json.Marshal(value)
		if err != nil {
			return err
		}
		envelope, err := json.Marshal(map[string]string{"delta": string(payload)})
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", envelope); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	if send(map[string]int{"total": len(targets)}) != nil {
		return
	}
	// report 接收单仓终态，返回连接错误。进度只包含项目标识、结果和本机检查时间。
	report := func(result checkResult) error { return send(result) }
	if m.runChecks(r.Context(), targets, manualCheck, input.Priority, report) == nil {
		_ = send(map[string]bool{"complete": true})
	}
}

// handleStatus 接收 w（HTTP 响应）和 r（单项目状态请求），无返回值。首次进入可主动允许复用扫描，
// 默认保留旧客户端写后重读语义。取消不发送结果，路径与 Git 失败沿用原状态码，不再额外执行一次刷新。
func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	result, err := m.workingStatus(r.Context(), chi.URLParam(r, "id"), r.URL.Query().Get("share") == "1")
	if r.Context().Err() != nil {
		return
	}
	switch {
	case err != nil:
		storeErr(w, err)
	case result.State == "stale":
		writeErr(w, http.StatusConflict, errors.New("工作区已变化，请重新检查"))
	case result.status == nil:
		writeErr(w, http.StatusServiceUnavailable, errors.New("仓库检查超时或状态未能保存"))
	case result.pathFailed:
		writeErr(w, http.StatusBadRequest, errors.New(result.status.Error))
	case result.status.Error != "":
		gitHTTPErr(w, errors.New(result.status.Error))
	default:
		writeJSON(w, http.StatusOK, result.status)
	}
}
