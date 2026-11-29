package localsvc_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dashbord/internal/core"
	"dashbord/internal/crypto"
	"dashbord/internal/modules/localsvc"
	"dashbord/internal/store"
)

type harness struct {
	t      *testing.T
	router http.Handler
	mod    *localsvc.Module
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "d.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := localsvc.New(st, filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	mod.Start()
	t.Cleanup(func() { mod.Close(); st.Close() })
	return &harness{t: t, router: core.New(st, mod).Router(), mod: mod}
}

func (h *harness) do(method, target, body string, out any) int {
	h.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "127.0.0.1:9527"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: decode %q: %v", method, target, rec.Body.String(), err)
		}
	}
	return rec.Code
}

func (h *harness) waitState(id, want string, timeout time.Duration) localsvc.Snapshot {
	h.t.Helper()
	var snap localsvc.Snapshot
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		h.do(http.MethodGet, "/api/local/services/"+id, "", &snap)
		if snap.Status.State == want {
			return snap
		}
		time.Sleep(100 * time.Millisecond)
	}
	h.t.Fatalf("service %s: want state %s, last %+v", id, want, snap.Status)
	return snap
}

func TestManagedProcessLifecycle(t *testing.T) {
	h := newHarness(t)
	var snap localsvc.Snapshot
	code := h.do(http.MethodPost, "/api/local/services",
		`{"kind":"process","name":"sleeper","spec":{"command":"echo started-$GREETING; exec sleep 30"},"env_vars":[{"key":"GREETING","value":"hi"}]}`, &snap)
	if code != http.StatusCreated || snap.Status.State != "stopped" {
		t.Fatalf("create: %d %+v", code, snap)
	}
	id := snap.ID

	if code := h.do(http.MethodPost, "/api/local/services/"+id+"/control", `{"action":"start"}`, &snap); code != http.StatusOK {
		t.Fatalf("start: %d", code)
	}
	snap = h.waitState(id, "running", 3*time.Second)
	if snap.Status.MainPID <= 0 || snap.Usage.Procs < 1 {
		t.Fatalf("running snapshot lacks pid/usage: %+v", snap)
	}

	var procs []localsvc.ProcInfo
	h.do(http.MethodGet, "/api/local/services/"+id+"/processes", "", &procs)
	if len(procs) == 0 || procs[0].Name != "sleep" {
		t.Fatalf("processes: %+v", procs)
	}

	// Signals are limited to the service's own process tree.
	var e map[string]string
	if code := h.do(http.MethodPost, "/api/local/services/"+id+"/processes/1/signal", `{"signal":"TERM"}`, &e); code == http.StatusOK {
		t.Fatal("signalling pid 1 must be refused")
	}

	if code := h.do(http.MethodPost, "/api/local/services/"+id+"/control", `{"action":"stop"}`, &snap); code != http.StatusOK {
		t.Fatalf("stop: %d", code)
	}
	h.waitState(id, "stopped", 3*time.Second)

	var list []localsvc.Snapshot
	h.do(http.MethodGet, "/api/local/services", "", &list)
	if len(list) != 1 {
		t.Fatalf("list: %+v", list)
	}
	if code := h.do(http.MethodDelete, "/api/local/services/"+id, "", nil); code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
}

func TestManagedProcessRestartOnFailure(t *testing.T) {
	h := newHarness(t)
	var snap localsvc.Snapshot
	h.do(http.MethodPost, "/api/local/services", `{"kind":"process","name":"crasher","spec":{"command":"exit 3","restart":"on-failure"}}`, &snap)
	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"start"}`, &snap)
	snap = h.waitState(snap.ID, "starting", 3*time.Second)
	if snap.Status.ExitCode == nil || *snap.Status.ExitCode != 3 {
		t.Fatalf("expected pending restart after exit 3: %+v", snap.Status)
	}
	// Stopping cancels the pending restart.
	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"stop"}`, &snap)
	h.waitState(snap.ID, "stopped", 3*time.Second)
}

func TestAttachToRunningProcess(t *testing.T) {
	h := newHarness(t)
	cmd := exec.Command("sleep", "300")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer cmd.Process.Kill()

	var cands struct {
		Candidates []localsvc.Candidate `json:"candidates"`
	}
	h.do(http.MethodGet, "/api/local/discover?kind=attach&q=sleep", "", &cands)
	if len(cands.Candidates) == 0 || cands.Candidates[0].Match == nil {
		t.Fatalf("discover attach: %+v", cands)
	}

	var snap localsvc.Snapshot
	body := `{"kind":"attach","name":"my sleep","spec":{"match":{"pid":` + strconv.Itoa(cmd.Process.Pid) + `}}}`
	if code := h.do(http.MethodPost, "/api/local/services", body, &snap); code != http.StatusCreated {
		t.Fatalf("create attach: %d", code)
	}
	if snap.Status.State != "running" || snap.Status.MainPID != cmd.Process.Pid {
		t.Fatalf("attach status: %+v", snap.Status)
	}
	var e map[string]string
	if code := h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"start"}`, &e); code == http.StatusOK {
		t.Fatal("attach without command cannot start")
	}
	if code := h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"stop"}`, &snap); code != http.StatusOK {
		t.Fatalf("stop attach: %d", code)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("attached process was not terminated")
	}
}

func TestCapabilitiesAndOverview(t *testing.T) {
	h := newHarness(t)
	var caps struct {
		OS        string           `json:"os"`
		Providers []map[string]any `json:"providers"`
	}
	h.do(http.MethodGet, "/api/local/capabilities", "", &caps)
	if caps.OS == "" || len(caps.Providers) != 6 {
		t.Fatalf("caps: %+v", caps)
	}
	var ov struct {
		Host   localsvc.HostInfo `json:"host"`
		Counts map[string]int    `json:"counts"`
	}
	h.do(http.MethodGet, "/api/local/overview", "", &ov)
	if ov.Host.MemTotal == 0 || ov.Host.CPUs == 0 {
		t.Fatalf("host info: %+v", ov.Host)
	}
	var e map[string]string
	if code := h.do(http.MethodPost, "/api/local/services", `{"kind":"systemd","ref":"--now"}`, &e); code != http.StatusBadRequest {
		t.Fatalf("expected validation error, got %d", code)
	}
}

func TestLocalRoutesRequirePanelAuth(t *testing.T) {
	h := newHarness(t)
	if code := h.do(http.MethodPut, "/api/settings/panel", `{"new_password":"lock-me"}`, nil); code != http.StatusOK {
		t.Fatalf("enable panel password: %d", code)
	}
	for _, target := range []string{"/api/local/services", "/api/local/discover?q=ssh", "/api/local/capabilities"} {
		if code := h.do(http.MethodGet, target, "", nil); code != http.StatusUnauthorized {
			t.Errorf("%s without session: got %d, want 401", target, code)
		}
	}
	if code := h.do(http.MethodPost, "/api/local/services", `{"kind":"process","spec":{"command":"id"}}`, nil); code != http.StatusUnauthorized {
		t.Errorf("create without session: got %d, want 401", code)
	}
}

func TestConfigSniffingFromRunningProcess(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	h := newHarness(t)
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "app.yaml"), "port: 1\n")
	mustWrite(t, filepath.Join(dir, "held.toml"), "x = 1\n")
	body, _ := json.Marshal(map[string]any{
		"kind": "process", "name": "sniff",
		"spec": map[string]any{
			"command": `exec python3 -c "f=open('held.toml'); import time; time.sleep(30)" --config app.yaml`,
			"cwd":     dir,
		},
	})
	var snap localsvc.Snapshot
	if code := h.do(http.MethodPost, "/api/local/services", string(body), &snap); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	// Declared command, not running yet: detected from the command line.
	var files []localsvc.ConfigFile
	h.do(http.MethodGet, "/api/local/services/"+snap.ID+"/config", "", &files)
	if len(files) != 1 || files[0].Path != filepath.Join(dir, "app.yaml") || !files[0].InUse || files[0].Via != localsvc.ViaArgs {
		t.Fatalf("declared: %+v", files)
	}

	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"start"}`, nil)
	h.waitState(snap.ID, "running", 5*time.Second)
	byPath := map[string]localsvc.ConfigFile{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		files = nil
		h.do(http.MethodGet, "/api/local/services/"+snap.ID+"/config", "", &files)
		for _, f := range files {
			byPath[filepath.Base(f.Path)] = f
		}
		if byPath["held.toml"].Via == localsvc.ViaOpen {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if byPath["held.toml"].Via != localsvc.ViaOpen || byPath["app.yaml"].Via != localsvc.ViaArgs || !byPath["app.yaml"].InUse {
		t.Fatalf("running: %+v", files)
	}
	// Detected files are editable through the normal allow-list.
	var cf localsvc.ConfigFile
	if code := h.do(http.MethodGet, "/api/local/services/"+snap.ID+"/config/file?path="+filepath.Join(dir, "held.toml"), "", &cf); code != http.StatusOK || cf.Content != "x = 1\n" {
		t.Fatalf("read detected: %d %+v", code, cf)
	}
	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"stop"}`, nil)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServiceAbout(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "README.md"), "# demo\n\n一个用来测试的演示服务。还有更多说明。\n")
	mustWrite(t, filepath.Join(dir, "package.json"), `{"name":"demo-app","version":"1.2.3"}`)
	mustWrite(t, filepath.Join(dir, "app.log"), "starting\nERROR cannot connect to db\nall good\n")
	body, _ := json.Marshal(map[string]any{
		"kind": "process", "name": "demo",
		"spec": map[string]any{"command": "exec sleep 30", "cwd": dir, "log_path": filepath.Join(dir, "app.log")},
	})
	var snap localsvc.Snapshot
	h.do(http.MethodPost, "/api/local/services", string(body), &snap)
	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"start"}`, nil)
	h.waitState(snap.ID, "running", 5*time.Second)

	var about localsvc.ServiceAbout
	if code := h.do(http.MethodGet, "/api/local/services/"+snap.ID+"/about", "", &about); code != http.StatusOK {
		t.Fatalf("about: %d", code)
	}
	if about.Summary != "一个用来测试的演示服务。" || about.Project == nil || about.Project.Name != "demo-app" || about.Project.Version != "1.2.3" {
		t.Fatalf("intro: %+v project=%+v", about, about.Project)
	}
	if len(about.Health) == 0 || about.Health[0].Level != "ok" {
		t.Fatalf("health: %+v", about.Health)
	}
	found := false
	for _, is := range about.Issues {
		found = found || (is.Level == "error" && strings.Contains(is.Text, "cannot connect"))
	}
	if !found {
		t.Fatalf("issues: %+v", about.Issues)
	}
	h.do(http.MethodPost, "/api/local/services/"+snap.ID+"/control", `{"action":"stop"}`, nil)
}

func TestDiscoverCandidateAbout(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "README.md"), "# probe\n\n候选进程的说明文字。\n")
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	body, _ := json.Marshal(map[string]any{"kind": "attach", "name": "sleep", "pid": cmd.Process.Pid})
	var about localsvc.ServiceAbout
	if code := h.do(http.MethodPost, "/api/local/discover/about", string(body), &about); code != http.StatusOK {
		t.Fatalf("preview: %d", code)
	}
	if about.Summary != "候选进程的说明文字。" || about.Project == nil {
		t.Fatalf("preview intro: %+v", about)
	}
	if code := h.do(http.MethodPost, "/api/local/discover/about", `{"kind":"systemd","ref":"-bad"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("bad ref accepted: %d", code)
	}
}
