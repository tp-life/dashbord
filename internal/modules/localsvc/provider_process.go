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

	"dashbord/internal/store"

	"github.com/shirou/gopsutil/v4/process"
)

const (
	maxLogBytes     = 10 << 20
	stopGracePeriod = 10 * time.Second
	maxBackoff      = 30 * time.Second
	stableUptime    = 60 * time.Second
)

// supervisor spawns and watches dashbord-managed processes (kind "process", and "attach" services that
// define a start command). Children run in their own process group and write straight into a log file,
// so they survive a dashbord restart and are re-adopted via pidfiles.
type supervisor struct {
	runDir string
	logDir string
	r      Runner
	lookup func(id string) (*store.LocalService, error)

	mu    sync.Mutex
	procs map[string]*superProc
}

type superProc struct {
	pid      int
	created  int64 // process create time (ms), guards against pid reuse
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

type pidFile struct {
	PID     int   `json:"pid"`
	Created int64 `json:"created"`
	Started int64 `json:"started"`
}

func newSupervisor(dataDir string, r Runner, lookup func(string) (*store.LocalService, error)) (*supervisor, error) {
	s := &supervisor{
		runDir: filepath.Join(dataDir, "run"),
		logDir: filepath.Join(dataDir, "logs"),
		r:      r,
		lookup: lookup,
		procs:  map[string]*superProc{},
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

// Adopt re-attaches to processes left running by a previous dashbord instance, then autostarts the rest.
func (s *supervisor) Adopt(services []store.LocalService) {
	for i := range services {
		svc := &services[i]
		if svc.Kind != store.LocalKindProcess && !(svc.Kind == store.LocalKindAttach && svc.Spec.Command != "") {
			continue
		}
		if b, err := os.ReadFile(s.pidPath(svc.ID)); err == nil {
			var pf pidFile
			if json.Unmarshal(b, &pf) == nil && pf.PID > 0 {
				if ct, ok := processCreated(pf.PID); ok && ct == pf.Created {
					sp := &superProc{pid: pf.PID, created: pf.Created, started: time.UnixMilli(pf.Started), done: make(chan struct{}), adopted: true, backoff: time.Second}
					s.mu.Lock()
					s.procs[svc.ID] = sp
					s.mu.Unlock()
					go s.watchAdopted(svc.ID, sp)
					log.Printf("[local] 已接管运行中的进程 %s (pid %d)", svc.Name, pf.PID)
					continue
				}
			}
			_ = os.Remove(s.pidPath(svc.ID))
		}
		if svc.Kind == store.LocalKindProcess && svc.Spec.AutoStart {
			if err := s.Start(svc); err != nil {
				log.Printf("[local] 自动启动 %s 失败: %v", svc.Name, err)
			}
		}
	}
}

func (s *supervisor) watchAdopted(id string, sp *superProc) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		if ct, ok := processCreated(sp.pid); !ok || ct != sp.created {
			s.onExit(id, sp, nil, errors.New("接管的进程已退出（退出码未知）"))
			return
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

func buildEnv(vars []store.EnvVar) []string {
	env := os.Environ()
	for _, kv := range vars {
		if k := strings.TrimSpace(kv.Key); k != "" {
			env = append(env, k+"="+kv.Value)
		}
	}
	return env
}

// Start spawns the service's command.
func (s *supervisor) Start(svc *store.LocalService) error {
	if s.running(svc.ID) != nil {
		return errors.New("进程已在运行中")
	}
	command := strings.TrimSpace(svc.Spec.Command)
	if command == "" {
		return errors.New("未配置启动命令")
	}
	var cmd *exec.Cmd
	if len(svc.Spec.Args) == 0 {
		// A single command line: run through the shell so pipes, && and $VARS work as typed.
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
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(lf, "===== [dashbord] 启动失败: %v =====\n", err)
		lf.Close()
		return err
	}
	_ = lf.Close() // the child holds its own copy of the descriptor

	ct, _ := processCreated(cmd.Process.Pid)
	s.mu.Lock()
	prev := s.procs[svc.ID]
	sp := &superProc{pid: cmd.Process.Pid, created: ct, started: time.Now(), done: make(chan struct{}), backoff: time.Second}
	if prev != nil && !prev.stopping {
		// automatic restart: keep counting / backing off
		sp.restarts, sp.backoff = prev.restarts, prev.backoff
	}
	if prev != nil {
		if prev.timer != nil {
			prev.timer.Stop()
		}
	}
	s.procs[svc.ID] = sp
	s.mu.Unlock()

	raw, _ := json.Marshal(pidFile{PID: sp.pid, Created: ct, Started: sp.started.UnixMilli()})
	_ = os.WriteFile(s.pidPath(svc.ID), raw, 0o600)

	go func() {
		err := cmd.Wait()
		code := cmd.ProcessState.ExitCode()
		s.onExit(svc.ID, sp, &code, err)
	}()
	return nil
}

func (s *supervisor) onExit(id string, sp *superProc, code *int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-sp.done:
		return
	default:
	}
	close(sp.done)
	_ = os.Remove(s.pidPath(id))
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
	if sp.stopping || s.procs[id] != sp {
		return
	}
	svc, lerr := s.lookup(id)
	if lerr != nil {
		return
	}
	failed := code == nil || *code != 0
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

// Shutdown cancels pending restarts. Running children are intentionally left alive for re-adoption.
func (s *supervisor) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range s.procs {
		if sp.timer != nil {
			sp.timer.Stop()
		}
	}
}

// ---------- process provider ----------

type processProvider struct{ sup *supervisor }

func (p *processProvider) Kind() string    { return store.LocalKindProcess }
func (p *processProvider) Available() bool { return true }
func (p *processProvider) Discover(context.Context, string) ([]Candidate, error) {
	return nil, nil
}

func (p *processProvider) Status(_ context.Context, svc *store.LocalService) (*Status, error) {
	return p.sup.Status(svc.ID), nil
}

func (p *processProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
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

func (p *processProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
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

func (p *processProvider) ConfigFiles(context.Context, *store.LocalService) ([]string, error) {
	return nil, nil
}

func (p *processProvider) LaunchSpec(_ context.Context, svc *store.LocalService) *launchSpec {
	return specLaunch(svc)
}

// specLaunch is the launch spec of a dashbord-supervised command (process kind, or attach with a start command).
func specLaunch(svc *store.LocalService) *launchSpec {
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
