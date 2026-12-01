package localsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/google/uuid"
)

const (
	buildTimeout   = 20 * time.Minute
	buildTailLines = 12
)

// tailWriter keeps the last bytes written (for the error message of a failed build).
type tailWriter struct{ buf []byte }

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 16<<10 {
		t.buf = t.buf[len(t.buf)-(16<<10):]
	}
	return len(p), nil
}

func (t *tailWriter) lines(n int) string {
	ls := strings.Split(strings.TrimRight(string(t.buf), "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}

// Build runs the service's build command (spec.build) in its working directory with its environment.
// Output goes to the service log, so the 日志 tab shows it next to the program's own output.
func (s *supervisor) Build(ctx context.Context, svc *store.LocalService) (string, error) {
	command := strings.TrimSpace(svc.Spec.Build)
	if command == "" {
		return "", nil
	}
	cwd := expandHome(strings.TrimSpace(svc.Spec.Cwd))
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return "", fmt.Errorf("工作目录不存在: %s", cwd)
	}
	lp := s.logPath(svc.ID)
	rotateLog(lp)
	lf, err := os.OpenFile(lp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	defer lf.Close()
	fmt.Fprintf(lf, "\n===== [dashbord] %s 构建: %s (cwd=%s) =====\n", time.Now().Format(time.RFC3339), command, cwd)

	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = cwd
	cmd.Env = buildEnv(svc.EnvVars)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tail := &tailWriter{}
	cmd.Stdout = &multi{lf, tail}
	cmd.Stderr = cmd.Stdout
	start := time.Now()
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(lf, "===== [dashbord] 构建无法启动: %v =====\n", err)
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = signalGroup(cmd.Process.Pid, syscall.SIGKILL)
		<-done
		err = fmt.Errorf("构建超时（%s）", buildTimeout)
	}
	took := time.Since(start).Round(100 * time.Millisecond)
	if err != nil {
		fmt.Fprintf(lf, "===== [dashbord] 构建失败 (%s): %v =====\n", took, err)
		return tail.lines(buildTailLines), err
	}
	fmt.Fprintf(lf, "===== [dashbord] 构建完成 (%s) =====\n", took)
	return tail.lines(2), nil
}

type multi []interface{ Write([]byte) (int, error) }

func (m *multi) Write(p []byte) (int, error) {
	for _, w := range *m {
		if _, err := w.Write(p); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// handleRebuild is POST /api/local/services/{id}/rebuild: build, then restart (or start) the
// process. A failed build leaves the running process alone.
func (m *Module) handleRebuild(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	if svc.Kind != store.LocalKindProcess {
		writeErr(w, http.StatusBadRequest, errors.New("只有托管进程可以重新构建"))
		return
	}
	if _, busy := m.building.LoadOrStore(svc.ID, true); busy {
		writeErr(w, http.StatusConflict, errors.New(svc.Name+" 正在构建"))
		return
	}
	defer m.building.Delete(svc.ID)

	task := events.Task{
		ID: uuid.NewString(), Kind: "build", Module: "local", Title: svc.Name + " · 重新构建并重启",
		Status: "running", Stage: "构建", Link: &events.Link{Module: "local", Tab: "services", Ref: svc.ID}, StartedAt: time.Now().UTC(),
	}
	m.publishTask(task, true)
	finish := func(status, msg string) {
		fin := time.Now().UTC()
		task.Status, task.Message, task.FinishedAt = status, msg, &fin
		m.publishTask(task, false)
	}

	// The build outlives a closed browser tab.
	ctx := context.WithoutCancel(r.Context())
	tail, err := m.sup.Build(ctx, svc)
	if err != nil {
		msg := "构建失败：" + err.Error()
		if tail != "" {
			msg += "\n" + tail
		}
		finish("error", msg)
		writeErr(w, http.StatusBadRequest, errors.New(msg))
		return
	}
	action := "start"
	if m.sup.running(svc.ID) != nil {
		action = "restart"
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := p.Control(cctx, svc, action); err != nil {
		finish("error", "构建成功，但启动失败："+err.Error())
		writeErr(w, http.StatusBadRequest, fmt.Errorf("构建成功，但启动失败：%w", err))
		return
	}
	finish("success", map[string]string{"start": "已构建并启动", "restart": "已构建并重启"}[action])
	time.Sleep(400 * time.Millisecond)
	snap := m.sampleOne(r.Context(), svc, nil)
	m.kick()
	writeJSON(w, http.StatusOK, snap)
}

func (m *Module) publishTask(t events.Task, started bool) {
	if m.Events != nil {
		m.Events.Publish(events.TaskEvent(t, started))
	}
}
