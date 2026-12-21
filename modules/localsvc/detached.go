package localsvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// A "detached" process runs a service's exact declared command (systemd ExecStart / launchd
// ProgramArguments) outside the service manager, e.g. started by hand with `sudo tool start`.
// Tools that guard against double instances (proxyd's instance lock) then make the manager's own
// instance exit right away, so systemd / launchd report the service inactive while it serves.
// The service is then shown as running, and start / restart / stop end the detached copy first
// so the manager can take over.

// processArgvs lists running processes' argv (replaceable in tests). It reads the process table
// directly (/proc on Linux, sysctl on macOS) rather than shelling out to pgrep, whose matching
// differs between platforms.
var processArgvs = func(ctx context.Context) map[int][]string {
	out := map[int][]string{}
	procs, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return out
	}
	self := int32(os.Getpid())
	for _, p := range procs {
		if p.Pid == self {
			continue
		}
		if argv, err := p.CmdlineSliceWithContext(ctx); err == nil && len(argv) > 0 {
			out[int(p.Pid)] = argv
		}
	}
	return out
}

// detachedPID finds a process whose argv equals argv (lowest PID when several), 0 when none.
func detachedPID(ctx context.Context, argv []string) int {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return 0 // only an absolute program path identifies the service reliably
	}
	best := 0
	for pid, a := range processArgvs(ctx) {
		if slices.Equal(a, argv) && (best == 0 || pid < best) {
			best = pid
		}
	}
	return best
}

// detachedMessage explains a running-but-unsupervised service.
func detachedMessage(pid int, manager string) string {
	return fmt.Sprintf("进程运行中（PID %d），但不受 %s 托管（例如手动启动）：可点「重启」交回 %s 托管", pid, manager, manager)
}

// markDetached turns a stopped / failed status into running when spec's command runs detached.
func markDetached(ctx context.Context, st *Status, spec *launchSpec, manager string) {
	if st == nil || spec == nil || (st.State != StateStopped && st.State != StateFailed) {
		return
	}
	pid := detachedPID(ctx, spec.Argv)
	if pid == 0 {
		return
	}
	st.State, st.SubState, st.ExitCode = StateRunning, "detached", nil
	st.MainPID, st.PIDs = pid, []int{pid}
	st.Error = detachedMessage(pid, manager)
}

// detachedExitTimeout bounds the wait for a detached process to exit after SIGTERM.
var detachedExitTimeout = 10 * time.Second

// endDetached terminates the detached copy of spec's command (SIGTERM, so it cleans up; sudo
// when the service is not the user's own) and waits for it to exit. It reports whether one ran.
func endDetached(ctx context.Context, r Runner, spec *launchSpec, sudo bool) (bool, error) {
	if spec == nil {
		return false, nil
	}
	pid := detachedPID(ctx, spec.Argv)
	if pid == 0 {
		return false, nil
	}
	if _, err := r.Run(ctx, Cmd{Name: "kill", Args: []string{strconv.Itoa(pid)}, Sudo: sudo}); err != nil {
		return false, fmt.Errorf("结束未受托管的进程 %d 失败: %w", pid, err)
	}
	deadline := time.Now().Add(detachedExitTimeout)
	for detachedPID(ctx, spec.Argv) == pid {
		if time.Now().After(deadline) {
			return true, fmt.Errorf("等待未受托管的进程 %d 退出超时", pid)
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return true, nil
}
