// 部署设备只在当前进程保存运行意图、确认凭据和故障证据。切换设备、关闭巡检和重启都必须重新授权。
package deploy

import (
	"context"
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
	"dashbord/modules/hostkit/model"
)

// recoveryUnit 用主机和单元名对齐实例控制与主机运维入口。两个入口必须能撤销同一份意图。
type recoveryUnit struct{ host, name string }

// recoveryEntry 保存已核对目标的一次预览或许可，二者不能同时有效。所有字段均在名册锁下读写。
type recoveryEntry struct {
	unit          recoveryUnit
	binding       deployer.TargetBinding
	permit        delivery.Recovery
	ticket        string
	deadline      time.Time
	interruptedAt time.Time
	done          chan struct{}
}

// recoveryBook 只保护内存名册。任何网络、查询、等待命令收尾都在解锁后进行。
// epoch 使人工操作前开始的慢预览失效，避免用户停止后旧页面重新取得许可。
type recoveryBook struct {
	mu       sync.Mutex
	interval time.Duration
	epoch    uint64
	entries  map[string]*recoveryEntry
	controls map[recoveryUnit]int
}

// reset 接收 interval（新巡检间隔，零表示关闭），无返回值和错误。保留在途命令的等待通道供人工停服同步。
func (b *recoveryBook) reset(interval time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.epoch++
	b.interval = interval
	for id, e := range b.entries {
		e.ticket = ""
		e.permit = delivery.Recovery{}
		if e.done == nil {
			delete(b.entries, id)
		}
	}
}

// interrupt 接收 id（可为空的实例标识）和 unit（操作目标），返回操作结束时的释放函数，无错误。
// 先同步撤权再等待已发出的自动命令收尾。等待期间拒绝同单元的预览，停服失败也绝不恢复旧许可。
func (b *recoveryBook) interrupt(id string, unit recoveryUnit) func() {
	b.mu.Lock()
	b.epoch++
	if b.controls == nil {
		b.controls = make(map[recoveryUnit]int)
	}
	b.controls[unit]++
	var pending []chan struct{}
	for key, e := range b.entries {
		if key != id && e.unit != unit {
			continue
		}
		e.permit = delivery.Recovery{}
		e.ticket = ""
		if e.done != nil {
			pending = append(pending, e.done)
		} else {
			delete(b.entries, key)
		}
	}
	b.mu.Unlock()
	for _, done := range pending {
		<-done
	}
	// 无参释放函数，无返回值和错误。并发手动请求全部结束后才允许重新预览。
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.epoch++
		b.controls[unit]--
		if b.controls[unit] == 0 {
			delete(b.controls, unit)
		}
	}
}

// recoveryTarget 是只在当前调用期间使用的执行快照。连接配置及确认摘要不得通过 HTTP 返回。
type recoveryTarget struct {
	dep     *deploymodel.Deployment
	host    *deploymodel.Host
	unit    recoveryUnit
	binding deployer.TargetBinding
}

// recoveryTarget 接收 id（实例标识），返回本机可申请的目标或固定拒绝原因。只读查询之间不持事务，发送前必须再核对。
// 自动动作限于已发布且已启用的远端受管服务，其他托管方式无法稳定区分失效与用户停服。
func (s *Server) recoveryTarget(id string) (recoveryTarget, error) {
	var zero recoveryTarget
	d, err := s.Store.GetDeployment(id)
	if err != nil || d == nil || d.HostMissing || d.ID != id || d.UpdatedAt.IsZero() {
		return zero, delivery.ErrTargetChanged
	}
	env := delivery.Environment{ID: d.EnvironmentID, ProjectID: d.ProjectID, Name: d.EnvironmentName, Risk: d.EnvironmentRisk}
	if env.RequiresConfirmation() {
		return zero, errors.New("仅开发和测试环境可申请有限恢复")
	}
	if model.IsLocalHostID(d.HostID) || d.ProcessMode != "systemd" || !d.AutoStart || !isValidOpsTarget(d.ServiceName) || !strings.HasPrefix(d.ServiceName, "dashbord-") || strings.HasSuffix(d.ServiceName, ".service") || d.CurrentRelease == "" {
		return zero, errors.New("需已发布、启用自启的远端 dashbord- 系统服务")
	}
	project, err := s.Store.GetProject(d.ProjectID)
	if err != nil || project == nil || !project.AutomationAllowed || project.Recycled {
		return zero, errors.New("项目已归档、回收或不可用，请人工核对仍在运行的服务")
	}
	host, err := s.Store.GetHost(d.HostID)
	if err != nil || host == nil || host.IsDarwin() || strings.TrimSpace(host.HostKeyFP) == "" {
		return zero, errors.New("需核对远端 Linux 主机及连接指纹")
	}
	for _, hop := range host.JumpChain {
		if hop == nil || strings.TrimSpace(hop.HostKeyFP) == "" {
			return zero, delivery.ErrTargetChanged
		}
	}
	binding, err := deployer.BindRecoveryTarget(d, project, host)
	if err != nil {
		return zero, err
	}
	return recoveryTarget{d, host, recoveryUnit{d.HostID, d.ServiceName}, binding}, nil
}

// online 接收 now（本机当前时间），返回是否具备近期在线证据，无错误。旧在线标记与未来采样都不能授权自动动作。
func (t recoveryTarget) online(now time.Time) bool {
	return t.host != nil && t.host.Status == "online" && t.host.LastCheckedAt != nil && delivery.RecentInspection(now, *t.host.LastCheckedAt)
}

// recoveryView 只报告当前设备运行现场和短期确认号。原因仅取自本地固定文案，避免泄露连接错误。
type recoveryView struct {
	Permit  delivery.Recovery `json:"permit"`
	Active  bool              `json:"active"`
	Ticket  string            `json:"ticket,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Service string            `json:"service,omitempty"`
	Host    string            `json:"host,omitempty"`
	Release string            `json:"release,omitempty"`
}

// recoveryRequest 描述一次明确操作。运行意图、确认号及用户看到的实例版本只用于本次授权。
type recoveryRequest struct {
	Action  string    `json:"action"`
	Project string    `json:"project_id"`
	Updated time.Time `json:"updated_at"`
	Desired bool      `json:"desired"`
	Ticket  string    `json:"ticket"`
	Minutes int       `json:"minutes"`
}

// recoveryPreview 接收 ctx（请求上下文）、id（实例标识）及 in（可选提交），返回当前状态或目标及许可错误。
// 预览和确认分别核验最近的成功观察，不能只凭数据库旧状态或开机自启配置取得授权。
func (s *Server) recoveryPreview(ctx context.Context, id string, in *recoveryRequest) (recoveryView, error) {
	b := &s.recovery
	b.mu.Lock()
	epoch := b.epoch
	now := time.Now()
	entry := b.entries[id]
	var v recoveryView
	if entry != nil {
		v.Permit = entry.permit
		v.Active = entry.permit.Active(now)
		if v.Active || entry.done != nil {
			b.mu.Unlock()
			if in != nil {
				return v, delivery.ErrTargetChanged
			}
			return v, nil
		}
	}
	enabled := b.interval > 0 && s.DeployTasks != nil
	b.mu.Unlock()
	if !enabled {
		return v, errors.New("请先开启面板自动巡检")
	}
	target, err := s.recoveryTarget(id)
	if err != nil {
		return v, err
	}
	d := target.dep
	signals, err := s.Store.RuntimeSignals(ctx, []deploymodel.Deployment{*d}, time.Now())
	sample := signals[id]
	if err != nil || sample.CheckedAt == nil || !sample.Reachable || sample.Status != "running" || sample.Pointer != "matched" || !target.online(time.Now()) {
		return v, errors.New("请先巡检主机并确认服务运行中、版本指向匹配")
	}
	v.Service, v.Host, v.Release = d.ServiceName, d.HostAddress, d.CurrentRelease
	b.mu.Lock()
	defer b.mu.Unlock()
	now = time.Now()
	entry = b.entries[id]
	if epoch != b.epoch || b.controls[target.unit] != 0 || !target.online(now) || !delivery.RecentInspection(now, *sample.CheckedAt) || entry != nil && (entry.done != nil || entry.permit.Active(now)) {
		return v, delivery.ErrTargetChanged
	}
	if in == nil {
		// 即使两次打开时机器都在线，中间的离线或重启也要求使用新的预览，不能借用旧的运行确认。
		if entry == nil || entry.binding != target.binding || !entry.interruptedAt.Equal(sample.InterruptedAt) || entry.ticket == "" || !now.Before(entry.deadline) {
			if b.entries == nil {
				b.entries = make(map[string]*recoveryEntry)
			}
			entry = &recoveryEntry{unit: target.unit, binding: target.binding, ticket: uuid.NewString(), deadline: now.Add(2 * time.Minute), interruptedAt: sample.InterruptedAt, permit: v.Permit}
			b.entries[id] = entry
		}
		v.Ticket = entry.ticket
		return v, nil
	}
	if in.Project != d.ProjectID || !in.Updated.Equal(d.UpdatedAt) || entry == nil || entry.binding != target.binding || !entry.interruptedAt.Equal(sample.InterruptedAt) || in.Ticket == "" || entry.ticket != in.Ticket || !now.Before(entry.deadline) {
		return v, delivery.ErrTargetChanged
	}
	// 限制整数输入后再换算时长，避免溢出绕过确认。一个服务只能对应一份有效预算。
	if in.Minutes < 1 || in.Minutes > 480 {
		return v, delivery.ErrReviewRequired
	}
	for key, other := range b.entries {
		if key != id && other.unit == target.unit && (other.permit.Active(now) || other.done != nil) {
			return v, errors.New("同一服务已有许可，请先撤销")
		}
	}
	permit, ok := delivery.AuthorizeRecovery(now, b.interval, time.Duration(in.Minutes)*time.Minute, in.Desired)
	if !ok {
		return v, delivery.ErrReviewRequired
	}
	entry.ticket, entry.permit = "", permit
	v.Active, v.Permit = true, permit
	return v, nil
}

// handleRecovery 接收 w（HTTP 响应）和 r（查看、授权、维护或撤权请求），无返回值。冲突保留关闭状态，不自动重发。
// 撤权不依赖项目、主机仍可解析，防止离线后用户失去处置入口。
func (s *Server) handleRecovery(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodGet {
		view, err := s.recoveryPreview(r.Context(), id, nil)
		if err != nil {
			view.Reason = err.Error()
		}
		writeJSON(w, 200, view)
		return
	}
	var in recoveryRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		writeErr(w, 400, errors.New("无效的恢复请求"))
		return
	}
	b := &s.recovery
	switch in.Action {
	case "disable":
		release := b.interrupt(id, recoveryUnit{})
		release()
	case "maintenance":
		b.mu.Lock()
		e := b.entries[id]
		ok := e != nil && e.permit.Pause(time.Now())
		var done chan struct{}
		if ok {
			done = e.done
		}
		b.mu.Unlock()
		if !ok {
			writeErr(w, 409, delivery.ErrTargetChanged)
			return
		}
		if done != nil {
			<-done
		}
	case "grant":
		release := s.beginInstanceChange(w)
		if release == nil {
			return
		}
		defer release()
		if _, err := s.recoveryPreview(r.Context(), id, &in); err != nil {
			writeErr(w, 409, err)
			return
		}
	default:
		writeErr(w, 400, errors.New("未知的恢复操作"))
		return
	}
	s.notifyInspection()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// snapshot 接收 deps（允许展示的实例列表）和 now（面板采样时刻），返回按标识复制的许可状态，无错误。
// 仅复制领域数据，不暴露预览凭据、目标摘要或正在执行的命令。
func (b *recoveryBook) snapshot(deps []deploymodel.Deployment, now time.Time) map[string]delivery.Recovery {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make(map[string]delivery.Recovery)
	for _, d := range deps {
		if e := b.entries[d.ID]; e != nil && (e.permit.Active(now) || e.permit.State == "manual") {
			result[d.ID] = e.permit
		}
	}
	return result
}
