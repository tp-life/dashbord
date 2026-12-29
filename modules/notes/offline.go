// 本文件负责单所有者宿主的离线身份校验及断网新建的持久幂等性。
package notes

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// handleOfflineIdentity 在面板完成鉴权后返回当前库及其所有者的不透明标识。
// 参数 w 为 HTTP 响应，r 为已鉴权的请求。无返回值，缺失设备标识时返回 503，防止不同库共用空标识。
func (m *Module) handleOfflineIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.offlineWorkspace == "" {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("当前宿主未提供稳定的工作区标识"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"workspace": m.offlineWorkspace,
		"owner":     SyncDeterministicUUID5("notes-offline-owner", m.offlineWorkspace),
	})
}

// requireOfflineWorkspace 接收下一处理器 next，返回仅对离线补交校验工作区的 HTTP 处理器。
// 请求跨越服务重启时，上次握手结果可能已失效，必须在写入前再次比对。常规在线请求继续走原鉴权。
func (m *Module) requireOfflineWorkspace(next http.Handler) http.Handler {
	// w、r 是本次响应和请求。无返回值，身份不符时以 403 终止，保留客户端队列。
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Notes-Offline") == "1" || r.URL.Path == "/notes/offline/create" || r.URL.Path == "/api/notes/offline/create" {
			if m.offlineWorkspace == "" || r.Header.Get("X-Notes-Workspace") != m.offlineWorkspace {
				httpx.WriteErr(w, http.StatusForbidden, errors.New("工作区已变更，请重新登录原工作区再补交"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// handleOfflineCreate 仅新建普通根页面，父级移动另走已有的权限校验。参数 w 为 HTTP 响应，r 为含操作 ID、正文和标签的请求。
// 无返回值，参数错误返回 400，已删除或已加锁的重复操作返回 409，绝不重建或泄露当前页正文。
func (m *Module) handleOfflineCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string   `json:"op_id"`
		Title   string   `json:"title"`
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := decode(w, r, &in); err != nil || uuid.Validate(in.ID) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效的离线操作编号"))
		return
	}
	// 客户端可能在服务器落库后、收到回执前退出。固定主键由服务端派生，超过宿主幂等缓存期后仍有效。
	// 只做单行 INSERT，主键唯一性处理多窗口竞态，失败时仅回读同一行，不做覆盖更新。
	id := SyncDeterministicUUID5("notes-offline-create", in.ID)
	n, err := m.st.GetNote(id)
	if errors.Is(err, ErrNotFound) {
		n, err = m.st.CreateNoteWithID(Note{ID: id, Title: in.Title, Content: in.Content, Tags: in.Tags, SortOrder: m.st.nextNoteSort("")})
		if err != nil {
			if existing, getErr := m.st.GetNote(id); getErr == nil {
				n, err = existing, nil
			}
		} else {
			m.changed(id)
		}
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if n.Locked || n.DeletedAt != nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("原离线页已加锁或删除，请核对后再处理"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
}
