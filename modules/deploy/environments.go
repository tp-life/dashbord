// 部署环境接口只管理归属与风险，不创建发布任务。授权、主机与执行参数仍由对应的部署入口核对。
package deploy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
)

// environmentChanged 无参数，无返回值。仅通知已打开的部署视图刷新，不发送名称、路径、凭据或执行指令。
func (s *Server) environmentChanged() {
	if s.Events != nil {
		s.Events.Publish(events.Event{Type: "deploy.environments.changed", Source: "deploy", Summary: "部署环境已更新"})
	}
}

// handleEnvironments 接收 w（响应）和 r（带项目标识的查询或编辑请求），无返回值。项目缺席、回收或名称过期时停止写入。
// 项目身份只经宿主装配的公开能力解析，部署仓储不持有跨模块事务。
func (s *Server) handleEnvironments(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// 从项目核对到环境写入共用恢复窗口，避免恢复前取得的项目绑定在恢复后继续使用。
	if r.Method != http.MethodGet {
		finish := s.beginInstanceChange(w)
		if finish == nil {
			return
		}
		defer finish()
	}
	project := chi.URLParam(r, "id")
	p, err := s.Store.GetProject(project)
	if err != nil || p == nil || p.ID != project || p.Recycled {
		writeErr(w, 409, errors.New("项目不可用，请刷新项目绑定"))
		return
	}
	if r.Method == http.MethodGet {
		list, err := s.Store.ListEnvironments(project)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, list)
		return
	}
	var in struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Risk     string `json:"risk"`
		Previous string `json:"previous"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
		writeErr(w, 400, errors.New("环境输入无效"))
		return
	}
	saved, err := s.Store.SaveEnvironment(r.Context(), delivery.Environment{ProjectID: project, ID: in.ID, Name: in.Name, Risk: in.Risk}, in.Previous)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	s.environmentChanged()
	writeJSON(w, 200, saved)
}

// environmentAssignment 描述用户核对过的实例及目标。原环境可能尚未分配或尚未同步到达，
// 三个空字符串都有明确语义，不能与旧端漏发字段或传入空值混为一谈。
type environmentAssignment struct {
	UpdatedAt    time.Time `json:"updated_at"`
	Project      string    `json:"project_id"`
	Host         string    `json:"host_id"`
	Previous     *string   `json:"previous"`
	PreviousName *string   `json:"previous_name"`
	PreviousRisk *string   `json:"previous_risk"`
	Clear        *bool     `json:"clear"`
	Environment  struct {
		ID        *string `json:"id"`
		ProjectID string  `json:"project_id"`
		Name      string  `json:"name"`
		Risk      string  `json:"risk"`
		Builtin   string  `json:"builtin,omitempty"`
	} `json:"environment"`
}

// readEnvironmentAssignment 接收 body（io.Reader，调用者限制长度的请求体），返回原快照、领域目标和协议错误。
// 先确认字段齐全再解释空串，避免缺失目标或第二个请求体被当作用户主动解除。数据库版本仍由写事务复核。
func readEnvironmentAssignment(body io.Reader) (environmentAssignment, delivery.Environment, error) {
	var in environmentAssignment
	var target delivery.Environment
	invalid := errors.New("请刷新实例并明确确认要分配或解除的环境")
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF ||
		in.Project == "" || in.Host == "" || in.UpdatedAt.IsZero() || in.Previous == nil || in.PreviousName == nil ||
		in.PreviousRisk == nil || in.Clear == nil || in.Environment.ID == nil {
		return in, target, invalid
	}
	e := in.Environment
	target = delivery.Environment{ID: *e.ID, ProjectID: e.ProjectID, Name: e.Name, Risk: e.Risk, Builtin: e.Builtin}
	if *in.Clear {
		if *in.Previous == "" || target != (delivery.Environment{}) {
			return in, target, invalid
		}
	} else if target.ProjectID != in.Project || target.ID == *in.Previous || target.Validate() != nil {
		return in, target, invalid
	}
	return in, target, nil
}

// handleAssignEnvironment 接收 w（响应）、r（实例标识、页面版本与完整目标），无返回值。空对象须显式提供空标识才能解除分配。
// 仓储锁内再次核对项目、主机、时间和目标风险。本机权限与现有实例编辑一致，恢复或同步不会调用此入口。
func (s *Server) handleAssignEnvironment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// 先取得恢复窗口许可，避免请求在核对权限和写入之间跨过整个恢复过程。
	finish := s.beginInstanceChange(w)
	if finish == nil {
		return
	}
	defer finish()
	in, target, err := readEnvironmentAssignment(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	d, err := s.Store.GetDeployment(chi.URLParam(r, "id"))
	// 环境定义独立同步，更名和延迟到达不会触及实例更新时间。解除分配同样要核实原环境。
	if err != nil || d == nil || d.ID != chi.URLParam(r, "id") || d.ProjectID != in.Project || d.HostID != in.Host ||
		!d.UpdatedAt.Equal(in.UpdatedAt) || d.EnvironmentID != *in.Previous || d.EnvironmentName != *in.PreviousName || d.EnvironmentRisk != *in.PreviousRisk {
		writeErr(w, 409, errors.New("实例已变化，请刷新后重新选择"))
		return
	}
	p, err := s.Store.GetProject(d.ProjectID)
	if err != nil || p == nil || p.ID != d.ProjectID || p.Recycled {
		writeErr(w, 409, errors.New("项目不可用，请刷新项目绑定"))
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	saved, err := s.Store.AssignEnvironment(r.Context(), *d, target)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	s.environmentChanged()
	writeJSON(w, 200, saved)
}
