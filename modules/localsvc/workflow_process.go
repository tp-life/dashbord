// 工作流只能使用本机已登记的项目进程。协议不接受命令、路径或进程号，服务的启动和停止权始终由本模块解释。
package localsvc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const workflowProcessV1 = "local.workflow_process.v1"

// workflowProcessRequest 由服务所有者独立定义。目标摘要仅用于定位登记，不作为启动授权。
type workflowProcessRequest struct {
	Action   string `json:"action"`
	Project  string `json:"project"`
	Target   string `json:"target"`
	Port     int    `json:"port"`
	Version  string `json:"version"`
	Instance string `json:"instance"`
	Lease    string `json:"lease"`
}

// workflowProcessReply 中实例标识不授予控制权。只有成功创建新进程时才返回一次临时凭证。
type workflowProcessReply struct {
	Project  string `json:"project"`
	Target   string `json:"target"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Instance string `json:"instance"`
	Lease    string `json:"lease,omitempty"`
	State    string `json:"state"`
}

// workflowTarget 接收 svc（设备上的受管进程），返回规范目录和原命令的协议摘要。无法核实或非项目编辑器格式时返回空串。
func workflowTarget(svc *LocalService) string {
	if svc.Kind != LocalKindProcess || len(svc.Spec.Args) != 0 || svc.Spec.Command == "" {
		return ""
	}
	dir, err := filepath.EvalSymlinks(expandHome(svc.Spec.Cwd))
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	raw, _ := json.Marshal([]string{dir, svc.Spec.Command})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// workflowService 接收 ctx（时限）、req（项目及目标摘要），返回唯一匹配的服务与本机版本。无匹配、歧义或读取失败时拒绝。
// 只在单次只读查询内提取候选的非敏感列。释放游标后再加载唯一命中的版本，避免占用数据库连接等待进程操作。
func (m *Module) workflowService(ctx context.Context, req workflowProcessRequest) (*LocalService, string, error) {
	rows, err := m.st.db.QueryContext(ctx, "SELECT id,spec_json FROM local_services WHERE kind=? AND project_id=?", LocalKindProcess, req.Project)
	if err != nil {
		return nil, "", errServiceChanged
	}
	defer rows.Close()
	var id string
	for rows.Next() {
		svc := LocalService{Kind: LocalKindProcess}
		var raw []byte
		if rows.Scan(&svc.ID, &raw) != nil || json.Unmarshal(raw, &svc.Spec) != nil {
			return nil, "", errServiceChanged
		}
		if workflowTarget(&svc) != req.Target {
			continue
		}
		if id != "" {
			return nil, "", errServiceChanged
		}
		id = svc.ID
	}
	if rows.Err() != nil || rows.Close() != nil || id == "" {
		return nil, "", errServiceChanged
	}
	svc, err := m.st.GetLocalService(id)
	if err != nil || svc.ProjectID != req.Project || workflowTarget(svc) != req.Target {
		return nil, "", errServiceChanged
	}
	if _, busy := m.building.Load(id); busy {
		return nil, "", errServiceChanged
	}
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+svc.UpdatedAt.UTC().Format(time.RFC3339Nano))))
	return svc, version, nil
}

// workflowInstance 接收 svc（当前服务），返回存活实例、临时凭证副本和核对错误。空实例表示可以尝试启动。
// 在锁内只读取登记和退出通道，进程创建时间在锁外核对。替换实例、旧版本接管和过渡状态都不能推断为空闲。
func (s *supervisor) workflowInstance(svc *LocalService) (*superProc, string, error) {
	s.mu.Lock()
	sp := s.procs[svc.ID]
	busy := s.stopped || s.starting[svc.ID]
	var lease string
	if sp != nil {
		lease = sp.lease
		select {
		case <-sp.done:
			busy = busy || sp.timer != nil
			sp = nil
		default:
			busy = busy || sp.stopping || sp.instance == "" || !sp.version.Equal(svc.UpdatedAt)
		}
	}
	s.mu.Unlock()
	if busy {
		return nil, "", errServiceChanged
	}
	if sp == nil {
		// 接管完成前若磁盘上仍有进程记录，不允许用空内存索引得出可以启动的结论。
		if _, err := os.Stat(s.pidPath(svc.ID)); !os.IsNotExist(err) {
			return nil, "", errServiceChanged
		}
		return nil, "", nil
	}
	if ct, ok := processCreated(sp.pid); !ok || ct <= 0 || ct != sp.created {
		return nil, "", errServiceChanged
	}
	return sp, lease, nil
}

// workflowListening 接收 ctx（探测时限）、sp（实际实例）、port（配置端口），返回此进程组是否已可连接，无错误。
// 只核对本机 IPv4 回环及通配监听。拒绝其他进程占用的同号端口，不读取业务内容，不依赖可能过期的采样缓存。
func workflowListening(ctx context.Context, sp *superProc, port int) bool {
	conns, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return false
	}
	found := false
	for _, c := range conns {
		if c.Status != "LISTEN" || int(c.Laddr.Port) != port || (c.Laddr.IP != "127.0.0.1" && c.Laddr.IP != "0.0.0.0" && c.Laddr.IP != "::") {
			continue
		}
		if c.Pid <= 0 {
			return false
		}
		group, err := syscall.Getpgid(int(c.Pid))
		if err != nil || group != sp.pid {
			return false
		}
		found = true
	}
	if !found {
		return false
	}
	dial := net.Dialer{Timeout: 500 * time.Millisecond}
	conn, err := dial.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	select {
	case <-sp.done:
		return false
	default:
		return true
	}
}

// releaseWorkflowProcess 接收 ctx（收尾时限）、svc（服务）、req（原实例和凭证），返回收尾状态或核对错误。
// 在同一把锁内校验并消费停止权，绝不通过服务标识重新查找替代进程。重复请求或其他流程不能停止已有实例。
func (s *supervisor) releaseWorkflowProcess(ctx context.Context, svc *LocalService, req workflowProcessRequest) (string, error) {
	s.mu.Lock()
	sp := s.procs[svc.ID]
	if sp == nil || sp.instance != req.Instance || req.Lease == "" || sp.lease != req.Lease || !sp.version.Equal(svc.UpdatedAt) {
		s.mu.Unlock()
		return "", errServiceChanged
	}
	select {
	case <-sp.done:
		s.mu.Unlock()
		if syscall.Kill(-sp.pid, 0) != syscall.ESRCH {
			return "", errServiceChanged
		}
		return "exited", nil
	default:
	}
	if sp.stopping || s.starting[svc.ID] {
		s.mu.Unlock()
		return "", errServiceChanged
	}
	if req.Action == "keep" {
		sp.lease = ""
		s.mu.Unlock()
		return "kept", nil
	}
	sp.stopping = true
	sp.lease = ""
	s.mu.Unlock()
	// 发信号前再核对创建时间，不能因进程号复用而误停用户刚启动的其他服务。
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if ct, ok := processCreated(sp.pid); !ok || ct != sp.created || ct <= 0 {
			return "", errServiceChanged
		}
		if err := syscall.Kill(-sp.pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return "", errServiceChanged
		}
		wait := stopGracePeriod
		if sig == syscall.SIGKILL {
			wait = 3 * time.Second
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-sp.done:
			if syscall.Kill(-sp.pid, 0) != syscall.ESRCH {
				return "", errServiceChanged
			}
			return "stopped", nil
		case <-time.After(wait):
		}
	}
	return "", errServiceChanged
}

// handleWorkflowProcess 接收 ctx（时限）、caller（宿主身份）和 arg（本地 JSON 消息），返回脱敏回执字节或授权、状态错误。
// 预检与健康检查无写入。启动只使用所有者存储的配置，重读版本和实例后才执行，任何未核实状态均不自动重试。
func (m *Module) handleWorkflowProcess(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req workflowProcessRequest
	if !ok || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.Project) == "" || len(req.Target) != 64 || req.Port < 1024 || req.Port > 65535 || ctx.Err() != nil {
		return nil, errServiceChanged
	}
	svc, version, err := m.workflowService(ctx, req)
	if err != nil || req.Action != "inspect" && req.Version != version {
		return nil, errServiceChanged
	}
	reply := workflowProcessReply{Project: req.Project, Target: req.Target, Name: svc.Name, Version: version, Instance: req.Instance}
	if req.Action == "stop" || req.Action == "keep" {
		reply.State, err = m.sup.releaseWorkflowProcess(ctx, svc, req)
		if err != nil {
			return nil, err
		}
		return json.Marshal(reply)
	}
	sp, lease, err := m.sup.workflowInstance(svc)
	if err != nil {
		return nil, err
	}
	if sp != nil && lease != "" && lease != req.Lease {
		return nil, errServiceChanged
	}
	switch req.Action {
	case "inspect":
		reply.State = "stopped"
		reply.Instance = ""
		if sp != nil {
			reply.Instance, reply.State = sp.instance, "running"
		} else if !workflowPortFree(req.Port) {
			return nil, errServiceChanged
		}
	case "acquire":
		if sp != nil {
			if req.Instance != sp.instance || lease != "" {
				return nil, errServiceChanged
			}
			reply.State = "existing"
		} else {
			if req.Instance != "" || req.Lease != "" || !workflowPortFree(req.Port) {
				return nil, errServiceChanged
			}
			reply.Instance, reply.Lease = uuid.NewString(), uuid.NewString()
			if err := m.sup.startProcess(ctx, svc, reply.Instance, reply.Lease); err != nil {
				return nil, errServiceChanged
			}
			reply.State = "started"
			m.touch()
		}
	case "probe":
		if sp == nil || req.Instance != sp.instance || lease != req.Lease {
			return nil, errServiceChanged
		}
		reply.State = "waiting"
		if workflowListening(ctx, sp, req.Port) {
			current, secret, err := m.sup.workflowInstance(svc)
			if err != nil || current != sp || secret != req.Lease {
				return nil, errServiceChanged
			}
			reply.State = "ready"
		}
	default:
		return nil, errServiceChanged
	}
	return json.Marshal(reply)
}

// workflowPortFree 按 port（工作流声明的 TCP 端口）返回当前是否可绑定，权限或冲突一律视为不可用，无副作用残留。
func workflowPortFree(port int) bool {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	return ln.Close() == nil
}
