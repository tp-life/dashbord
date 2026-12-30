// 实例人工操作使用当前宿主进程内的一次性确认。控制意图、授权和运行状态不进入同步、备份或任务重放。
package deploy

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/model"
)

// controlPermit 不持有密码、命令或配置正文。状态变化也会使用户根据旧巡检结果做出的决定过期。
type controlPermit struct {
	id, action, status string
	binding            deployer.TargetBinding
	expires            time.Time
}

// controlReviews 的锁只保护领取与签发，不在锁内执行数据库、能力查询或网络请求。
type controlReviews struct {
	mu       sync.Mutex
	pending  map[string]controlPermit
	active   map[string]bool
	epoch    uint64
	disabled bool
}

// setEnabled 接收 enabled（bool，是否允许签发和领取新确认），无返回值或错误。
// 每次启停切换时递增代次并清空未用许可，跨越启停的慢查询不能补签。已领取的操作仍由原调用方负责释放。
func (b *controlReviews) setEnabled(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled == !enabled {
		return
	}
	b.disabled = !enabled
	b.epoch++
	clear(b.pending)
}

// generation 无参数，返回当前手动控制代次，无错误。预览可能跨越另一窗口的整次操作，不能事后再签发旧决定。
func (b *controlReviews) generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.epoch
}

// issue 接收 p（已核对的实例与动作）、epoch（读取前代次）及 now（签发时间），返回随机确认号，繁忙或容量耗尽时返回空串。
// 同一实例允许多个页面独立核对，首个确认生效后其余窗口必须重新读取。
func (b *controlReviews) issue(p controlPermit, epoch uint64, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = make(map[string]controlPermit)
	}
	for key, old := range b.pending {
		if !now.Before(old.expires) {
			delete(b.pending, key)
		}
	}
	if b.disabled || epoch != b.epoch || b.active[p.id] || len(b.pending) >= 512 {
		return ""
	}
	key := uuid.NewString()
	b.pending[key] = p
	return key
}

// take 接收 key（单次确认）、id（路径实例）、action（动作）和 now（当前时间），返回确认范围与幂等释放函数。
// 领取、排他登记和旧预览作废必须原子完成。范围错误、过期或重放时返回空释放函数，失败后也不得重用。
func (b *controlReviews) take(key, id, action string, now time.Time) (controlPermit, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[key]
	delete(b.pending, key)
	if b.disabled || !ok || p.id != id || p.action != action || !now.Before(p.expires) || b.active[id] {
		return controlPermit{}, nil
	}
	if b.active == nil {
		b.active = make(map[string]bool)
	}
	b.epoch++
	b.active[id] = true
	for token, other := range b.pending {
		if other.id == id {
			delete(b.pending, token)
		}
	}
	// 释放无参数或返回值。重复清理不能误删后来取得的同实例操作。
	return p, sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.epoch++
		delete(b.active, id)
	})
}

// controlTarget 接收 id（实例标识）和 action（人工动作），返回仅限本次请求的实例、主机、绑定摘要和错误。
// 读取使用部署仓储和授权的项目投影。跨能力调用不占用数据库事务，拨号及执行前分别重新比对完整绑定。
func (s *Server) controlTarget(id, action string) (*deploymodel.Deployment, *deploymodel.Host, deployer.TargetBinding, error) {
	d, h, binding, err := s.boundInstance(id)
	if err != nil || !delivery.ControlAllowed(d.ProcessMode, action) {
		return nil, nil, deployer.TargetBinding{}, delivery.ErrTargetChanged
	}
	return d, h, binding, nil
}

// boundInstance 接收 id（string，稳定实例标识），返回实例、授权主机、执行配置摘要或关联失效错误。
// 仓储只读取当前投影，不跨网络持有事务。调用方在耗时操作后再次比较摘要，防止旧连接的结果归给新目标。
func (s *Server) boundInstance(id string) (*deploymodel.Deployment, *deploymodel.Host, deployer.TargetBinding, error) {
	var zero deployer.TargetBinding
	d, err := s.Store.GetDeployment(id)
	if err != nil || d == nil || d.ID != id || d.UpdatedAt.IsZero() {
		return nil, nil, zero, delivery.ErrTargetChanged
	}
	h, err := s.Store.GetHost(d.HostID)
	if err != nil || h == nil || h.JumpUnavailable {
		return nil, nil, zero, delivery.ErrTargetChanged
	}
	p, err := s.Store.GetProject(d.ProjectID)
	if err != nil {
		return nil, nil, zero, delivery.ErrTargetChanged
	}
	binding, err := deployer.BindTarget(d, p, h)
	return d, h, binding, err
}

// rejectUnreviewedControl 接收 HTTP 响应与旧请求，无返回值。旧页面缺少确认范围，拒绝直接发出动作。
func rejectUnreviewedControl(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeErr(w, http.StatusConflict, errors.New("请刷新页面并重新核对实例操作"))
}

// handleControlPreview 接收 w（响应）和 r（预览请求），无返回值。只读取本机已登记的信息，不拨号、不启动或撤销恢复。
// 客户端必须带上列表版本。环境、版本和巡检状态均由服务端重新返回，避免把整份含配置的实例发送给确认窗口。
func (s *Server) handleControlPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Action  string    `json:"action"`
		Updated time.Time `json:"updated_at"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.Updated.IsZero() {
		writeErr(w, 400, errors.New("请从最新的实例列表重新选择操作"))
		return
	}
	epoch := s.controls.generation()
	d, h, binding, err := s.controlTarget(chi.URLParam(r, "id"), body.Action)
	if err != nil || !body.Updated.Equal(d.UpdatedAt) || r.Context().Err() != nil {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	now := time.Now()
	permit := controlPermit{d.ID, body.Action, d.RuntimeStatus, binding, now.Add(2 * time.Minute)}
	token := s.controls.issue(permit, epoch, now)
	if token == "" {
		writeErr(w, 409, errors.New("已有操作在执行或等待确认的请求过多，请稍后再试"))
		return
	}
	writeJSON(w, 200, map[string]any{
		"id": d.ID, "action": body.Action, "confirmation": token, "expires_at": permit.expires,
		"host_id": h.ID, "host": h.Name, "address": h.Host, "account": h.Username,
		"project_id": d.ProjectID, "project": d.ProjectName, "instance": d.InstanceName, "service": d.ServiceName,
		"mode": d.ProcessMode, "environment": d.EnvironmentName, "risk": d.EnvironmentRisk,
		"release": d.CurrentRelease, "status": d.RuntimeStatus, "artifact": d.CurrentArtifactSHA256,
	})
}

// handleControlDeployment 接收 w（响应）和 r（人工确认），无返回值。确认先领取再做任何有副作用的操作。
// 拒绝时只返回固定说明，不传播机器输出、凭据或自定义命令。断线后需要重新巡检，不能自动重发。
func (s *Server) handleControlDeployment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	var body struct {
		Action       string `json:"action"`
		Confirmation string `json:"confirmation"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		writeErr(w, 400, errors.New("无效的控制请求"))
		return
	}
	p, release := s.controls.take(body.Confirmation, id, body.Action, time.Now())
	if release == nil {
		writeErr(w, 409, errors.New("确认已失效，请重新核对实例"))
		return
	}
	defer release()
	finish := s.beginInstanceChange(w)
	if finish == nil {
		return
	}
	defer finish()
	d, h, binding, err := s.controlTarget(id, p.action)
	if err != nil || binding != p.binding || d.RuntimeStatus != p.status || r.Context().Err() != nil || !time.Now().Before(p.expires) {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	if !s.checkLocalHostAllowed(w, d.HostID) {
		return
	}
	// 先让已启动的恢复任务收尾，再占用发布调度名额。反向获取会造成手动停止与自动恢复互相等待。
	if p.action == "stop" || p.action == "restart" {
		done := s.recovery.interrupt(id, recoveryUnit{d.HostID, strings.TrimSuffix(d.ServiceName, ".service")})
		defer done()
	}
	defer s.notifyInspection()
	if s.DeployTasks != nil {
		unlock, err := s.DeployTasks.ReserveRecovery(id)
		if err != nil {
			writeErr(w, 409, deployer.ErrDeploymentBusy)
			return
		}
		defer unlock()
	}
	// valid 无参数，返回当前请求是否仍匹配已展示的目标。等候恢复或建立连接期间的配置变化一律终止。
	valid := func() bool {
		current, _, actual, err := s.controlTarget(id, p.action)
		if err != nil || actual != p.binding || current.RuntimeStatus != p.status {
			return false
		}
		if guard := s.effectiveLocalGuard(); model.IsLocalHostID(d.HostID) && guard != nil && guard() != nil {
			return false
		}
		return r.Context().Err() == nil && time.Now().Before(p.expires)
	}
	updated, err := monitor.ControlReviewedTarget(r.Context(), s.Store, s.processCtrl(), d, h, p.action, valid)
	if errors.Is(err, delivery.ErrTargetChanged) {
		writeErr(w, 409, delivery.ErrTargetChanged)
		return
	}
	// 采样结束后仓储会重新读取实例。操作期间若已改绑，禁止将新目标的运行状态作为旧操作的成功回执。
	if err != nil || updated == nil || updated.ID != id || updated.HostID != d.HostID || updated.ProjectID != d.ProjectID ||
		updated.ProcessMode != d.ProcessMode || updated.ServiceName != d.ServiceName || updated.EnvironmentID != d.EnvironmentID ||
		updated.CurrentRelease != d.CurrentRelease || updated.CurrentArtifactSHA256 != d.CurrentArtifactSHA256 {
		writeErr(w, 502, errors.New("未能核实控制结果，请重新巡检后再决定是否操作"))
		return
	}
	writeJSON(w, 200, map[string]string{"id": id, "action": p.action, "status": updated.RuntimeStatus})
}
