// 实例人工控制直接执行操作；controlReviews 保留供配置历史复制确认复用。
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
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
)

// controlPermit 不持有密码、命令或配置正文。
type controlPermit struct {
	id, action, status string
	binding            deployer.TargetBinding
	expires            time.Time
}

// controlReviews 的锁只保护领取与签发，不在锁内执行数据库、能力查询或网络请求。
type controlReviews struct {
	mu       sync.Mutex
	pending  map[string]controlPermit
	active   map[string]string
	epoch    uint64
	disabled bool
}

func (b *controlReviews) setEnabled(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled == !enabled {
		return
	}
	b.disabled = !enabled
	b.epoch++
	clear(b.pending)
	if !enabled {
		for id := range b.active {
			b.active[id] = ""
		}
	}
}

func (b *controlReviews) current(id, key string, expires time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.disabled && key != "" && b.active[id] == key && time.Now().Before(expires)
}

func (b *controlReviews) generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.epoch
}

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
	if _, busy := b.active[p.id]; b.disabled || epoch != b.epoch || busy || len(b.pending) >= 512 {
		return ""
	}
	key := uuid.NewString()
	b.pending[key] = p
	return key
}

func (b *controlReviews) discard(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, key)
}

func (b *controlReviews) take(key, id, action string, now time.Time) (controlPermit, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[key]
	delete(b.pending, key)
	if _, busy := b.active[id]; b.disabled || !ok || p.id != id || p.action != action || !now.Before(p.expires) || busy {
		return controlPermit{}, nil
	}
	if b.active == nil {
		b.active = make(map[string]string)
	}
	b.epoch++
	b.active[id] = key
	for token, other := range b.pending {
		if other.id == id {
			delete(b.pending, token)
		}
	}
	return p, sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.epoch++
		delete(b.active, id)
	})
}

// boundInstance 接收 id（string，稳定实例标识），返回实例、授权主机、执行配置摘要或关联失效错误。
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
	if err != nil || p == nil {
		return nil, nil, zero, delivery.ErrTargetChanged
	}
	binding, err := deployer.BindTarget(d, p, h)
	return d, h, binding, err
}

// handleControlDeployment 直接对部署实例执行 start / stop / restart。
func (s *Server) handleControlDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("无效的控制请求"))
		return
	}
	existing, err := s.Store.GetDeployment(id)
	if err != nil || existing == nil || existing.ID != id {
		writeErr(w, http.StatusNotFound, errors.New("部署实例不存在"))
		return
	}
	if !delivery.ControlAllowed(existing.ProcessMode, body.Action) {
		writeErr(w, http.StatusBadRequest, errors.New("不支持的控制操作"))
		return
	}
	if !s.checkLocalHostAllowed(w, existing.HostID) {
		return
	}
	finish := s.beginInstanceChange(w)
	if finish == nil {
		return
	}
	defer finish()
	if body.Action == "stop" || body.Action == "restart" {
		defer s.recovery.interrupt(id, recoveryUnit{existing.HostID, strings.TrimSuffix(existing.ServiceName, ".service")})()
	}
	if s.DeployTasks != nil {
		unlock, err := s.DeployTasks.ReserveRecovery(id)
		if err != nil {
			writeErr(w, http.StatusConflict, deployer.ErrDeploymentBusy)
			return
		}
		defer unlock()
	}
	dep, out, err := monitor.ControlDeploymentWithController(r.Context(), s.Store, s.processCtrl(), id, body.Action)
	s.notifyInspection()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deployment": dep,
		"output":     out,
	})
}
