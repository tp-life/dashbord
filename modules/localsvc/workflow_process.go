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

// canRunWorkflow 接收 ctx（context.Context，单次服务委托的时限），返回能否继续操作，不产生错误。
// 取权限快照可能等待，最后核对取消信号。不要持进程锁查询宿主，避免权限刷新与进程状态读取互相等待。
func (s *supervisor) canRunWorkflow(ctx context.Context) bool {
	return (s.workflowAllowed == nil || s.workflowAllowed()) && ctx.Err() == nil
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
	var exited *superProc
	if sp != nil {
		lease = sp.lease
		select {
		case <-sp.done:
			busy = busy || sp.timer != nil
			exited = sp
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
		// 主进程先退出时，同组子进程可能仍在初始化，端口暂时空闲也不能批准重复启动。
		// 信号零只查询进程组。只有系统明确报告不存在时才放行，历史标识绝不用于补发停止。
		if exited != nil && !processGroupGone(exited.pid) {
			return nil, "", errServiceChanged
		}
		// 组长退出时可能保留了接管文件。只允许忽略与已确认退出的旧实例完全一致的记录。
		// 预检不删除文件，以免误删并发启动的新登记。实际启动还需取得互斥槽。
		if raw, err := os.ReadFile(s.pidPath(svc.ID)); !os.IsNotExist(err) {
			var previous pidFile
			if err != nil || exited == nil || json.Unmarshal(raw, &previous) != nil ||
				previous.PID != exited.pid || previous.Created != exited.created {
				return nil, "", errServiceChanged
			}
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
	if !s.canRunWorkflow(ctx) {
		return "", errServiceChanged
	}
	s.mu.Lock()
	sp := s.procs[svc.ID]
	if s.stopped || sp == nil || sp.instance != req.Instance || req.Lease == "" || sp.lease != req.Lease || !sp.version.Equal(svc.UpdatedAt) {
		s.mu.Unlock()
		return "", errServiceChanged
	}
	select {
	case <-sp.done:
		// 已退出的回执也只能核对一次。即使进程组尚有成员，旧凭证也不能用于后续补发。
		sp.lease = ""
		s.mu.Unlock()
		if !processGroupGone(sp.pid) {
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
		// 宽限期内撤权或超时后禁止升级到强制终止。已消费的停止权不恢复，交由用户核对现场。
		if sp.pid <= 1 {
			return "", errServiceChanged
		}
		if ct, ok := processCreated(sp.pid); !ok || ct != sp.created || ct <= 0 || !s.canRunWorkflow(ctx) {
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
			if !processGroupGone(sp.pid) {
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
	if !ok || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.Project) == "" || len(req.Target) != 64 || req.Port < 1024 || req.Port > 65535 || !m.sup.canRunWorkflow(ctx) {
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
			if err := m.sup.startProcess(ctx, svc, reply.Instance, reply.Lease, req.Target); err != nil {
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
	// 端口探测返回时可能已停用，不能授权后继。启动回执含唯一停止凭证，仍须交给本轮调用方记录实际结果。
	if reply.State != "started" && !m.sup.canRunWorkflow(ctx) {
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
