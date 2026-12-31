// 本机进程托管按独立进程组处理启动、退出和重启接管。进程号文件仅用于本机核对，不参与同步或备份。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/shirou/gopsutil/v4/process"
)

const (
	maxLogBytes     = 10 << 20
	stopGracePeriod = 10 * time.Second
	maxBackoff      = 30 * time.Second
	stableUptime    = 60 * time.Second
)

// supervisor 管理独立进程组。宿主重启后按进程文件核对实例，工作流授权只在当前进程内有效。
type supervisor struct {
	workflowAllowed func() bool
	col             *collector
	failed          func(*LocalService, string)
	runDir          string
	logDir          string
	r               Runner
	lookup          func(id string) (*LocalService, error)

	mu       sync.Mutex
	procs    map[string]*superProc
	starting map[string]bool
	stopCh   chan struct{}
	stopped  bool
}

// superProc 的实例标识每次启动或重新接管均不同。临时停止权只驻留内存，禁止从进程号文件恢复。
type superProc struct {
	instance string
	version  time.Time
	lease    string
	pid      int
	created  int64 // 创建时间（毫秒），用于识别进程号复用。
	residual bool  // 组长已退出但尚未确认整组消失，禁止借历史进程号重新取得控制权。
	started  time.Time
	done     chan struct{}
	adopted  bool
	stopping bool

	lastExit  *int
	lastErr   string
	restarts  int
	backoff   time.Duration
	restartAt time.Time
	timer     *time.Timer
}

// pidFile 仅保留设备接管所需信息和启动时的服务版本，不含工作流批准和停止凭证，不同步或备份。
type pidFile struct {
	Version time.Time `json:"version,omitempty"`
	PID     int       `json:"pid"`
	Created int64     `json:"created"`
	Started int64     `json:"started"`
}

func newSupervisor(dataDir string, r Runner, lookup func(string) (*LocalService, error)) (*supervisor, error) {
	s := &supervisor{
		runDir:   filepath.Join(dataDir, "run"),
		logDir:   filepath.Join(dataDir, "logs"),
		r:        r,
		lookup:   lookup,
		procs:    map[string]*superProc{},
		starting: map[string]bool{},
		stopCh:   make(chan struct{}),
	}
	for _, d := range []string{s.runDir, s.logDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *supervisor) logPath(id string) string { return filepath.Join(s.logDir, id+".log") }
func (s *supervisor) pidPath(id string) string { return filepath.Join(s.runDir, id+".json") }

func processCreated(pid int) (int64, bool) {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, false
	}
	ct, err := p.CreateTime()
	if err != nil {
		return 0, false
	}
	if st, err := p.Status(); err == nil && len(st) > 0 && st[0] == process.Zombie {
		return 0, false
	}
	return ct, true
}

// processGroupGone 接收 pid（int，原组长进程号），返回系统是否确认整组退出，无错误。
// 零信号只查询进程组。无效编号、权限不足和其他查询失败都不能证明现场已清空。
func processGroupGone(pid int) bool {
	return pid > 1 && syscall.Kill(-pid, 0) == syscall.ESRCH
}

// Adopt 接收 services（[]LocalService，本机登记），无返回值。核实进程身份后接管，启动错误写入日志。
// 若只剩子进程，保留已退出的实例占位，避免自动启动第二组，也不向旧进程组补发停止信号。
func (s *supervisor) Adopt(services []LocalService) {
	for i := range services {
		svc := &services[i]
		if svc.Kind != LocalKindProcess && !(svc.Kind == LocalKindAttach && svc.Spec.Command != "") {
			continue
		}
		if b, err := os.ReadFile(s.pidPath(svc.ID)); err == nil {
			var pf pidFile
			if json.Unmarshal(b, &pf) == nil && pf.PID > 1 {
				if ct, ok := processCreated(pf.PID); ok && ct > 0 && ct == pf.Created {
					sp := &superProc{instance: uuid.NewString(), version: pf.Version, pid: pf.PID, created: pf.Created, started: time.UnixMilli(pf.Started), done: make(chan struct{}), adopted: true, backoff: time.Second}
					s.mu.Lock()
					s.procs[svc.ID] = sp
					s.mu.Unlock()
					go s.watchAdopted(svc.ID, sp)
					log.Printf("[local] 已接管运行中的进程 %s (pid %d)", svc.Name, pf.PID)
					continue
				}
				if !processGroupGone(pf.PID) {
					sp := &superProc{pid: pf.PID, created: pf.Created, residual: true, done: make(chan struct{}), backoff: time.Second}
					close(sp.done)
					s.mu.Lock()
					s.procs[svc.ID] = sp
					s.mu.Unlock()
					continue
				}
			}
			_ = os.Remove(s.pidPath(svc.ID))
		}
		if svc.Kind == LocalKindProcess && svc.Spec.AutoStart {
			if err := s.Start(svc); err != nil {
				log.Printf("[local] 自动启动 %s 失败: %v", svc.Name, err)
			}
		}
	}
}

func (s *supervisor) watchAdopted(id string, sp *superProc) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-sp.done:
			return
		case <-t.C:
			if ct, ok := processCreated(sp.pid); !ok || ct != sp.created {
				s.onExit(id, sp, nil, errors.New("接管的进程已退出（退出码未知）"))
				return
			}
		}
	}
}

func (s *supervisor) running(id string) *superProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.procs[id]
	if sp == nil || sp.pid == 0 {
		return nil
	}
	select {
	case <-sp.done:
		return nil
	default:
		return sp
	}
}

func rotateLog(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > maxLogBytes {
		_ = os.Rename(path, path+".1")
	}
}

func buildEnv(vars []EnvVar) []string {
	env := os.Environ()
	for _, kv := range vars {
		if k := strings.TrimSpace(kv.Key); k != "" {
			env = append(env, k+"="+kv.Value)
		}
	}
	return env
}

// Start 为 svc（*LocalService）启动受管进程。返回重复启动、配置、端口或进程启动错误。
func (s *supervisor) Start(svc *LocalService) error {
	return s.startProcess(context.Background(), svc, "", "", "")
}

// startProcess 接收 ctx（context.Context，启动时限）、svc（*LocalService，只读快照）、
// instance、lease 和 target（string，实例身份、停止权和批准的目录命令摘要），返回启动错误。
// 启动登记与普通服务共用互斥。已经在运行或处于自动重启间隔的服务不可被工作流接管。
func (s *supervisor) startProcess(ctx context.Context, svc *LocalService, instance, lease, target string) error {
	if lease != "" && (target == "" || !s.canRunWorkflow(ctx)) {
		return errServiceChanged
	}
	if instance == "" {
		instance = uuid.NewString()
	}
	s.mu.Lock()
	if s.stopped || lease != "" && s.procs[svc.ID] != nil && s.procs[svc.ID].timer != nil {
		s.mu.Unlock()
		return errServiceChanged
	}
	if s.starting[svc.ID] {
		s.mu.Unlock()
		return errors.New("进程正在启动中")
	}
	if sp := s.procs[svc.ID]; sp != nil && sp.pid != 0 {
		select {
		case <-sp.done:
			// 从预检到取得启动槽之间也可能有别的实例启动并退出。再查一次旧组，只读探测不发送终止信号。
			if (lease != "" || sp.residual) && !processGroupGone(sp.pid) {
				s.mu.Unlock()
				return errServiceChanged
			}
		default:
			s.mu.Unlock()
			return errors.New("进程已在运行中")
		}
	}
	s.starting[svc.ID] = true
	s.mu.Unlock()
	// 无参回调释放启动保留位，不返回值或错误。即使端口预检失败也必须允许用户修正后重新启动。
	defer func() {
		s.mu.Lock()
		delete(s.starting, svc.ID)
		s.mu.Unlock()
	}()
	command := strings.TrimSpace(svc.Spec.Command)
	if command == "" {
		return errors.New("未配置启动命令")
	}
	// 通过启动互斥后再探测，避免把自身已启动的进程报告为端口冲突。
	if err := s.checkServicePorts(svc); err != nil {
		return err
	}
	var cmd *exec.Cmd
	if len(svc.Spec.Args) == 0 {
		// 已在本机登记的完整命令行沿用原有解释方式，工作流消息本身不得传入命令。
		shell := "/bin/sh"
		cmd = exec.Command(shell, "-c", command)
	} else {
		cmd = exec.Command(expandHome(command), svc.Spec.Args...)
	}
	cwd := expandHome(strings.TrimSpace(svc.Spec.Cwd))
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return fmt.Errorf("工作目录不存在: %s", cwd)
	}
	cmd.Dir = cwd
	cmd.Env = buildEnv(svc.EnvVars)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	lp := s.logPath(svc.ID)
	rotateLog(lp)
	lf, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fmt.Fprintf(lf, "\n===== [dashbord] %s 启动: %s (cwd=%s) =====\n", time.Now().Format(time.RFC3339), command, cwd)
	cmd.Stdout = lf
	cmd.Stderr = lf
	// 启动前再次核对归属和版本。读取失败时不得回退到旧命令，也不能在取消后新建进程。
	if lease != "" {
		current, err := s.lookup(svc.ID)
		// 目录链接可能在端口检查时改向，单看数据库更新时间无法证明仍是用户批准的目录。
		if err != nil || current == nil || current.ProjectID != svc.ProjectID || !current.UpdatedAt.Equal(svc.UpdatedAt) ||
			workflowTarget(current) != target || !s.canRunWorkflow(ctx) {
			lf.Close()
			return errServiceChanged
		}
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(lf, "===== [dashbord] 启动失败: %v =====\n", err)
		lf.Close()
		return err
	}
	_ = lf.Close() // 子进程持有独立的日志描述符。

	ct, _ := processCreated(cmd.Process.Pid)
	s.mu.Lock()
	prev := s.procs[svc.ID]
	sp := &superProc{instance: instance, version: svc.UpdatedAt, lease: lease, pid: cmd.Process.Pid, created: ct, started: time.Now(), done: make(chan struct{}), backoff: time.Second}
	if prev != nil && !prev.stopping {
		// 自动重启沿用前次重启次数与退避间隔。
		sp.restarts, sp.backoff = prev.restarts, prev.backoff
	}
	if prev != nil {
		if prev.timer != nil {
			prev.timer.Stop()
		}
	}
	s.procs[svc.ID] = sp
	s.mu.Unlock()

	raw, _ := json.Marshal(pidFile{Version: svc.UpdatedAt, PID: sp.pid, Created: ct, Started: sp.started.UnixMilli()})
	_ = os.WriteFile(s.pidPath(svc.ID), raw, 0o600)

	// 无参回收协程等待实际实例退出，无返回值。退出错误按该实例回报，不能影响后继实例。
	go func() {
		err := cmd.Wait()
		code := cmd.ProcessState.ExitCode()
		s.onExit(svc.ID, sp, &code, err)
	}()
	return nil
}

// onExit 处理服务 id 的进程 sp 退出，code 为可空退出码，err 为等待错误。
// 无返回值，主动停止不告警，异常退出在释放进程锁后通知，避免订阅者回查状态造成死锁。
func (s *supervisor) onExit(id string, sp *superProc, code *int, err error) {
	var failure *LocalService
	defer func() {
		if failure != nil && s.failed != nil {
			s.failed(failure, sp.lastErr)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-sp.done:
		return
	default:
	}
	close(sp.done)
	// 旧实例晚到的退出通知不得删除新实例的接管文件。组长退出后若仍有成员，保留原记录供重启时核对。
	if s.procs[id] != sp {
		return
	}
	sp.residual = !processGroupGone(sp.pid)
	if !sp.residual {
		_ = os.Remove(s.pidPath(id))
	}
	sp.lastExit = code
	if err != nil {
		sp.lastErr = err.Error()
	}
	if lf, e := os.OpenFile(s.logPath(id), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); e == nil {
		c := "未知"
		if code != nil {
			c = itoa(*code)
		}
		fmt.Fprintf(lf, "===== [dashbord] %s 进程退出，退出码 %s =====\n", time.Now().Format(time.RFC3339), c)
		lf.Close()
	}
	if sp.stopping {
		return
	}
	svc, lerr := s.lookup(id)
	if lerr != nil {
		return
	}
	failed := code == nil || *code != 0
	if failed {
		failure = svc
	}
	// 临时服务退出后不启动新实例，否则原回执无法管理自动拉起的替代进程。显式保留并交还服务后恢复原策略。
	if sp.lease != "" || sp.residual {
		return
	}
	policy := svc.Spec.Restart
	if policy == "always" || (policy == "on-failure" && failed) {
		if time.Since(sp.started) > stableUptime {
			sp.backoff = time.Second
		}
		delay := sp.backoff
		sp.backoff *= 2
		if sp.backoff > maxBackoff {
			sp.backoff = maxBackoff
		}
		sp.restarts++
		sp.restartAt = time.Now().Add(delay)
		sp.timer = time.AfterFunc(delay, func() {
			s.mu.Lock()
			current := s.procs[id] == sp && !sp.stopping
			s.mu.Unlock()
			if !current {
				return
			}
			latest, err := s.lookup(id)
			if err != nil {
				return
			}
			if err := s.Start(latest); err != nil {
				log.Printf("[local] 自动重启 %s 失败: %v", latest.Name, err)
			}
		})
	}
}

// Stop terminates the process group: SIGTERM, then SIGKILL after the grace period.
func (s *supervisor) Stop(ctx context.Context, id string) error {
	s.mu.Lock()
	sp := s.procs[id]
	if sp != nil {
		sp.stopping = true
		if sp.timer != nil {
			sp.timer.Stop()
			sp.timer = nil
		}
		sp.restartAt = time.Time{}
	}
	s.mu.Unlock()
	if sp == nil || sp.pid == 0 {
		return nil
	}
	select {
	case <-sp.done:
		return nil
	default:
	}
	_ = signalGroup(sp.pid, syscall.SIGTERM)
	select {
	case <-sp.done:
		return nil
	case <-time.After(stopGracePeriod):
	case <-ctx.Done():
	}
	_ = signalGroup(sp.pid, syscall.SIGKILL)
	select {
	case <-sp.done:
	case <-time.After(3 * time.Second):
	}
	return nil
}

func signalGroup(pid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pid, sig); err == nil {
		return nil
	}
	return syscall.Kill(pid, sig)
}

// Status 接收 id（string，服务编号），返回 *Status 快照，无错误。无法证明旧进程组退出时提示人工核对。
func (s *supervisor) Status(id string) *Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.procs[id]
	if sp == nil {
		return &Status{State: StateStopped}
	}
	select {
	case <-sp.done:
	default:
		st := &Status{State: StateRunning, MainPID: sp.pid, PIDs: []int{sp.pid}, Since: sp.started}
		if sp.adopted {
			st.Detail = "dashbord 重启后接管的进程"
		}
		if sp.restarts > 0 {
			st.SubState = fmt.Sprintf("已自动重启 %d 次", sp.restarts)
		}
		return st
	}
	if sp.residual && !processGroupGone(sp.pid) {
		return &Status{State: StateFailed, Error: "无法确认原进程组已退出，请核对本机服务后再启动"}
	}
	if !sp.restartAt.IsZero() && sp.timer != nil {
		return &Status{State: StateStarting, SubState: fmt.Sprintf("%s 后自动重启（第 %d 次）", time.Until(sp.restartAt).Round(time.Second), sp.restarts), ExitCode: sp.lastExit, Error: sp.lastErr}
	}
	if sp.lastExit != nil && *sp.lastExit != 0 && !sp.stopping {
		return &Status{State: StateFailed, ExitCode: sp.lastExit, Error: sp.lastErr}
	}
	if sp.lastExit == nil && !sp.stopping && sp.lastErr != "" {
		return &Status{State: StateFailed, Error: sp.lastErr}
	}
	return &Status{State: StateStopped, ExitCode: sp.lastExit}
}

// Forget drops state for a deleted service.
func (s *supervisor) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sp := s.procs[id]; sp != nil && sp.timer != nil {
		sp.timer.Stop()
	}
	delete(s.procs, id)
	_ = os.Remove(s.pidPath(id))
}

// Shutdown cancels pending restarts and adopted-process watchers. Running children are intentionally left alive for re-adoption.
func (s *supervisor) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped {
		s.stopped = true
		close(s.stopCh)
	}
	for _, sp := range s.procs {
		if sp.timer != nil {
			sp.timer.Stop()
		}
	}
}

// ---------- process provider ----------

type processProvider struct{ sup *supervisor }

func (p *processProvider) Kind() string    { return LocalKindProcess }
func (p *processProvider) Available() bool { return true }
func (p *processProvider) Discover(context.Context, string) ([]Candidate, error) {
	return nil, nil
}

func (p *processProvider) Status(_ context.Context, svc *LocalService) (*Status, error) {
	return p.sup.Status(svc.ID), nil
}

func (p *processProvider) Control(ctx context.Context, svc *LocalService, action string) error {
	switch action {
	case "start":
		return p.sup.Start(svc)
	case "stop":
		return p.sup.Stop(ctx, svc.ID)
	case "restart":
		if err := p.sup.Stop(ctx, svc.ID); err != nil {
			return err
		}
		return p.sup.Start(svc)
	}
	return ErrUnsupported
}

func (p *processProvider) Logs(ctx context.Context, svc *LocalService, follow bool, n int) (io.ReadCloser, error) {
	lp := p.sup.logPath(svc.ID)
	if !fileExists(lp) {
		if f, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.Close()
		}
	}
	files := []string{lp}
	if svc.Spec.LogPath != "" {
		files = append(files, expandHome(svc.Spec.LogPath))
	}
	return tailFiles(ctx, p.sup.r, uniqueStrings(files), follow, n, false)
}

func (p *processProvider) ConfigFiles(context.Context, *LocalService) ([]string, error) {
	return nil, nil
}

func (p *processProvider) LaunchSpec(_ context.Context, svc *LocalService) *launchSpec {
	return specLaunch(svc)
}

// specLaunch is the launch spec of a dashbord-supervised command (process kind, or attach with a start command).
func specLaunch(svc *LocalService) *launchSpec {
	command := strings.TrimSpace(svc.Spec.Command)
	if command == "" {
		return nil
	}
	ls := &launchSpec{Cwd: strings.TrimSpace(svc.Spec.Cwd), Env: map[string]string{}}
	if ls.Cwd == "" {
		ls.Cwd, _ = os.UserHomeDir()
	}
	if len(svc.Spec.Args) == 0 {
		ls.Argv = []string{"/bin/sh", "-c", command}
	} else {
		ls.Argv = append([]string{expandHome(command)}, svc.Spec.Args...)
	}
	for _, kv := range svc.EnvVars {
		if k := strings.TrimSpace(kv.Key); k != "" {
			ls.Env[k] = kv.Value
		}
	}
	return ls
}
