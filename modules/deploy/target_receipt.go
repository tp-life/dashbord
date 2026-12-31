// 本机丢失回执时，用户可按原任务号只读核对某个已授权目标。查询不会自动提交、续租或清理旧占用。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/targetguard"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// handleTargetReceipt 接收 w（HTTP 响应）与 r（实例、配置版本及原任务号请求），无返回值。
// 用户选择的实例或目标失效时拒绝查询。只读取该目标的一次状态和固定步骤，不列目录，不返回原始脚本输出和连接信息。
func (s *Server) handleTargetReceipt(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Request string    `json:"request_id"`
		Project string    `json:"project_id"`
		Host    string    `json:"host_id"`
		Route   string    `json:"route_key"`
		Address string    `json:"host_address"`
		Updated time.Time `json:"updated_at"`
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || !targetguard.ValidRequest(in.Request) || in.Updated.IsZero() {
		writeErr(w, 400, errors.New("请核对完整的任务号和实例版本"))
		return
	}
	id := chi.URLParam(r, "id")
	d, h, binding, err := s.boundInstance(id)
	// 同一主机标识可以换地址，实例更新时间未必变化。要求当前页面同时提供地址及完整连接路径，不能在未确认的新端口或跳板上查询。
	if err != nil || model.IsLocalHostID(d.HostID) || d.HostID != in.Host || d.ProjectID != in.Project || !in.Updated.Equal(d.UpdatedAt) ||
		!d.MatchesInspectionHost(h) || in.Address != d.HostAddress || in.Route == "" || in.Route != h.InspectionKey() {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client, err := sshkit.ConnectTarget(ctx, h.Connection(), 8*time.Second)
	if err != nil {
		writeErr(w, 409, errors.New("无法连接目标机，请核对授权和连接"))
		return
	}
	defer client.Close()
	// 主机和跳板可能在拨号期间发生变化。读取前复核关联，返回前再核对，避免把旧机的历史展示成新目标的证据。
	if _, _, current, err := s.boundInstance(id); err != nil || current != binding {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	receipt, err := targetguard.ReadReceipt(ctx, client, d.ID, in.Request)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if _, _, current, err := s.boundInstance(id); err != nil || current != binding || ctx.Err() != nil {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	writeJSON(w, 200, map[string]any{"request_id": in.Request, "deployment_id": d.ID,
		"host_id": d.HostID, "project_id": d.ProjectID, "route_key": in.Route, "updated_at": d.UpdatedAt,
		"status": receipt.Status, "steps": receipt.Steps})
}
