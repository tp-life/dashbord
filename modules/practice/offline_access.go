// 学习模块的本机离线授权端口。复用设备密钥和宿主鉴权，不建立独立账号或可用于登录的离线令牌。
package practice

import "net/http"

// handleOfflineAccess 接收响应写入器 w 与已通过宿主鉴权的请求 r，无返回值。
// 普通重连只确认原工作区，用户主动准备离线副本时才返回保护材料。设备密钥由 accessFor 并发安全地读取或创建。
func (m *Module) handleOfflineAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	if scope == "" || m.DraftOwner == nil || m.DraftOwner(r) == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "请在原工作区开启离线学习"})
		return
	}
	access, err := m.accessFor(r)
	if err != nil {
		// 暂时读不到数据库时不能判定用户已经切换账号，交给客户端保留密文稍后核对。
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法核对设备授权"})
		return
	}
	if access == nil || scope != access.Scope {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "本机离线授权与当前工作区不符"})
		return
	}
	if r.URL.Query().Get("prepare") == "1" {
		writeJSON(w, http.StatusOK, access)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"scope": access.Scope})
}

// handlePreviewAccess 接收响应流 w 和已认证请求 r，无返回值。只向本机面板提供已有的设备保护材料，
// 不读取任务或学习记录。工作区切换、密钥缺失或身份过期时返回 403，浏览器不得改用明文或自动恢复任务。
func (m *Module) handlePreviewAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	access, err := m.accessFor(r)
	if scope := r.Header.Get("X-Practice-Scope"); err != nil || access == nil || scope != "" && scope != access.Scope {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "请回原工作区重新开启任务"})
		return
	}
	writeJSON(w, http.StatusOK, access)
}
