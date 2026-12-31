// 项目部署面板使用部署模块自己的入口。手动检查仅针对用户选中的目标，不允许前端传入任意命令或地址。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/monitor"
	deploystore "dashbord/modules/deploy/store"
)

// notifyInspection 无参数及返回值。刷新信号不携带主机、配置和错误；独立宿主未装配事件总线时直接返回。
func (s *Server) notifyInspection() {
	if s.Events != nil {
		s.Events.Publish(events.Event{Type: "deploy.inspected", Source: "deploy", Summary: "部署巡检已更新"})
	}
}

// handleInspectHealth 接收 w（响应）与 r（项目、实例和用户所见的配置版本），无函数返回值。
// 绑定目标后复用已有巡检与健康检查，不修改运行意图。占用恢复窗口期间不持有数据库事务，取消后不补发请求。
func (s *Server) handleInspectHealth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Route   string    `json:"route_key"`
		Host    string    `json:"host_id"`
		Project string    `json:"project_id"`
		Updated time.Time `json:"updated_at"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Project == "" || in.Updated.IsZero() {
		writeErr(w, 400, errors.New("请核对项目和实例版本"))
		return
	}
	done := s.beginInstanceChange(w)
	if done == nil {
		return
	}
	defer done()
	d, err := s.Store.GetDeployment(chi.URLParam(r, "id"))
	if err != nil || d == nil || d.ID != chi.URLParam(r, "id") || d.ProjectID != in.Project || !d.UpdatedAt.Equal(in.Updated) || d.HostMissing ||
		d.HostID != in.Host || !deploystore.IsLocalHostID(d.HostID) && in.Route == "" {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if _, err = monitor.InspectInstanceChecked(ctx, s.Store, s.processCtrl(), d, deployer.InspectHealth, in.Route); err != nil {
		writeErr(w, 409, errors.New("巡检未完成，请核对实例版本和主机连接后重试"))
		return
	}
	s.notifyInspection()
	// 仅返回完成标记。失败的健康检查也属于一次已完成采样，结果统一由概览读取，不让前端以 HTTP 成功替代服务健康。
	writeJSON(w, 200, map[string]bool{"inspected": true})
}
