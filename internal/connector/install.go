package connector

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// Installer is optionally implemented by integrations that dashbord can install on this machine,
// or adopt when the tool is already installed (reading its connection details from its config).
type Installer interface {
	// Detect reports what is present on this machine; it must be quick and never need root.
	Detect(ctx context.Context) InstallInfo
	// Install installs or adopts the tool, reporting progress through logf, and returns the
	// settings and secrets dashbord should save to connect to it.
	Install(ctx context.Context, logf func(format string, args ...any)) (InstallResult, error)
}

// InstallInfo is the detection result shown before installing.
type InstallInfo struct {
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"` // the service/binary exists
	Running   bool   `json:"running"`
	Version   string `json:"version,omitempty"`
	Latest    string `json:"latest,omitempty"`
	Action    string `json:"action"` // install | adopt
	Message   string `json:"message,omitempty"`
}

// InstallResult is what a successful install saves into the integration config.
type InstallResult struct {
	Settings map[string]string
	Secrets  map[string]string
	Message  string
}

// installJob is one install run, kept in memory so the UI can follow its log.
type installJob struct {
	mu       sync.Mutex
	Running  bool      `json:"running"`
	Done     bool      `json:"done"`
	Error    string    `json:"error,omitempty"`
	Message  string    `json:"message,omitempty"`
	Logs     []string  `json:"logs"`
	Started  time.Time `json:"started_at"`
	Finished time.Time `json:"finished_at,omitempty"`
}

func (j *installJob) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	j.mu.Lock()
	if len(j.Logs) < 2000 {
		j.Logs = append(j.Logs, line)
	}
	j.mu.Unlock()
}

func (j *installJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	return map[string]any{
		"running": j.Running, "done": j.Done, "error": j.Error, "message": j.Message,
		"logs": append([]string{}, j.Logs...), "started_at": j.Started, "finished_at": j.Finished,
	}
}

// installTask describes the job for the task tray.
func installTask(in Integration, j *installJob) events.Task {
	j.mu.Lock()
	defer j.mu.Unlock()
	t := events.Task{
		ID: fmt.Sprintf("install.%s.%d", in.ID(), j.Started.UnixNano()), Kind: "install", Module: in.ID(),
		Title: "安装 " + in.Spec().Title, Status: "running", Link: &events.Link{Module: in.ID()}, StartedAt: j.Started,
	}
	if j.Done {
		fin := j.Finished
		t.FinishedAt = &fin
		t.Status, t.Message = "success", j.Message
		if j.Error != "" {
			t.Status, t.Message = "error", j.Error
		}
	}
	return t
}

// installTimeout bounds a whole install (download included).
const installTimeout = 15 * time.Minute

func (m *Manager) installer(w http.ResponseWriter, r *http.Request) (Integration, Installer) {
	in := m.integration(w, r)
	if in == nil {
		return nil, nil
	}
	ins, ok := in.(Installer)
	if !ok {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": in.Spec().Title + " 不支持自动安装"})
		return nil, nil
	}
	return in, ins
}

// handleInstallStatus: GET /api/connectors/{id}/install[?detect=0]
func (m *Manager) handleInstallStatus(w http.ResponseWriter, r *http.Request) {
	in, ins := m.installer(w, r)
	if ins == nil {
		return
	}
	out := map[string]any{}
	if r.URL.Query().Get("detect") != "0" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		out["info"] = ins.Detect(ctx)
		cancel()
	}
	m.jobMu.Lock()
	job := m.jobs[in.ID()]
	m.jobMu.Unlock()
	if job != nil {
		out["job"] = job.snapshot()
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleInstall: POST /api/connectors/{id}/install starts an install in the background.
func (m *Manager) handleInstall(w http.ResponseWriter, r *http.Request) {
	in, ins := m.installer(w, r)
	if ins == nil {
		return
	}
	m.jobMu.Lock()
	if j := m.jobs[in.ID()]; j != nil {
		j.mu.Lock()
		running := j.Running
		j.mu.Unlock()
		if running {
			m.jobMu.Unlock()
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "安装正在进行中"})
			return
		}
	}
	job := &installJob{Running: true, Started: time.Now(), Logs: []string{}}
	m.jobs[in.ID()] = job
	m.jobMu.Unlock()

	m.bus.Publish(events.TaskEvent(installTask(in, job), true))
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runInstall(in, ins, job)
		m.bus.Publish(events.TaskEvent(installTask(in, job), false))
	}()
	httpx.WriteJSON(w, http.StatusAccepted, job.snapshot())
}

func (m *Manager) runInstall(in Integration, ins Installer, job *installJob) {
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	go func() {
		select {
		case <-m.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	res, err := ins.Install(ctx, job.logf)
	if err == nil {
		err = m.saveInstallResult(in, res)
	}
	job.mu.Lock()
	job.Running, job.Done, job.Finished = false, true, time.Now()
	if err != nil {
		job.Error = err.Error()
	} else {
		job.Message = res.Message
	}
	job.mu.Unlock()
	if err != nil {
		job.logf("[失败] %v", err)
		log.Printf("connector %s: install failed: %v", in.ID(), err)
		return
	}
	job.logf("[完成] %s 已安装并启用", in.Spec().Title)
}

// saveInstallResult merges the result over the saved config, enables the integration and checks it.
func (m *Manager) saveInstallResult(in Integration, res InstallResult) error {
	cur, err := m.st.GetConnector(in.ID())
	if err != nil {
		return err
	}
	settings := map[string]string{}
	for k, v := range cur.Settings {
		settings[k] = v
	}
	for k, v := range res.Settings {
		settings[k] = v
	}
	input := sanitizeInput(in.Spec(), store.ConnectorInput{Enabled: true, Settings: settings, Secrets: res.Secrets})
	if _, err := m.st.SaveConnector(in.ID(), input); err != nil {
		return err
	}
	saved, err := m.load(in.ID())
	if err != nil {
		return err
	}
	m.apply(in, saved)
	if st := m.check(in); st.State != StateOK {
		return fmt.Errorf("已安装，但连接检查失败：%s", st.Message)
	}
	return nil
}
