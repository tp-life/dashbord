package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// Script is a runnable command of a project: detected from its build files, or user-defined.
type Script struct {
	ID      string `json:"id"`     // make:build · npm:web:dev · just:test · go:test · custom:<name>
	Source  string `json:"source"` // make | npm | pnpm | yarn | bun | just | go | cargo | custom
	Name    string `json:"name"`
	Dir     string `json:"dir"`     // repository-relative working directory
	Command string `json:"command"` // shell command line
	// Long reports a script that probably keeps running (dev server, watcher) until stopped.
	Long   bool `json:"long"`
	Pinned bool `json:"pinned,omitempty"`
	HasEnv bool `json:"has_env,omitempty"`
	env    []store.EnvVar
}

const (
	maxScriptOutput = 1 << 20 // per run, tail kept
	keptRuns        = 10      // finished runs kept per project
	maxScripts      = 60      // per source file
)

var longScript = regexp.MustCompile(`(?i)^(dev|serve|start|watch|preview)([:_-].*)?$|[:_-](dev|watch|serve)$`)

// detectScripts lists the scripts of the project in dir plus its custom commands.
func detectScripts(dir string, custom []store.ProjectScript) []Script {
	var out []Script
	for _, mk := range []string{"GNUmakefile", "Makefile", "makefile"} {
		if names := makeTargets(filepath.Join(dir, mk)); len(names) > 0 {
			for _, n := range names {
				out = append(out, Script{ID: "make:" + n, Source: "make", Name: n, Dir: ".", Command: "make " + n, Long: longScript.MatchString(n)})
			}
			break
		}
	}
	for _, jf := range []string{"justfile", "Justfile", ".justfile"} {
		if names := justRecipes(filepath.Join(dir, jf)); len(names) > 0 {
			for _, n := range names {
				out = append(out, Script{ID: "just:" + n, Source: "just", Name: n, Dir: ".", Command: "just " + n, Long: longScript.MatchString(n)})
			}
			break
		}
	}
	for _, sub := range []string{".", "web", "frontend", "ui", "client", "app"} {
		names := packageScripts(filepath.Join(dir, sub, "package.json"))
		if len(names) == 0 {
			continue
		}
		pm := packageManager(filepath.Join(dir, sub), dir)
		for _, n := range names {
			id := pm + ":" + n
			if sub != "." {
				id = pm + ":" + sub + ":" + n
			}
			out = append(out, Script{ID: id, Source: pm, Name: n, Dir: sub, Command: pm + " run " + n, Long: longScript.MatchString(n)})
		}
	}
	if exists(filepath.Join(dir, "go.mod")) {
		for _, c := range []string{"build", "test", "vet"} {
			out = append(out, Script{ID: "go:" + c, Source: "go", Name: c, Dir: ".", Command: "go " + c + " ./..."})
		}
	}
	if exists(filepath.Join(dir, "Cargo.toml")) {
		for _, c := range []string{"build", "test", "run"} {
			out = append(out, Script{ID: "cargo:" + c, Source: "cargo", Name: c, Dir: ".", Command: "cargo " + c, Long: c == "run"})
		}
	}
	for _, c := range custom {
		scDir := c.Dir
		if scDir == "" {
			scDir = "."
		}
		out = append(out, Script{
			ID:      "custom:" + c.Name,
			Source:  "custom",
			Name:    c.Name,
			Dir:     scDir,
			Command: c.Command,
			Long:    longScript.MatchString(c.Name),
			Pinned:  c.Pinned,
			HasEnv:  len(c.Env) > 0,
			env:     c.Env,
		})
	}
	return out
}

var makeTarget = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_./-]*)\s*:([^=]|$)`)

func makeTargets(path string) []string {
	raw, err := readHead(path, 256<<10)
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, ln := range strings.Split(string(raw), "\n") {
		m := makeTarget.FindStringSubmatch(ln)
		if m == nil || seen[m[1]] || strings.ContainsAny(m[1], "%$") {
			continue
		}
		seen[m[1]] = true
		out = append(out, m[1])
		if len(out) >= maxScripts {
			break
		}
	}
	return out
}

var justRecipe = regexp.MustCompile(`^@?([A-Za-z_][A-Za-z0-9_-]*)(\s[^:]*)?:([^=]|$)`)

func justRecipes(path string) []string {
	raw, err := readHead(path, 256<<10)
	if err != nil {
		return nil
	}
	var out []string
	for _, ln := range strings.Split(string(raw), "\n") {
		if m := justRecipe.FindStringSubmatch(ln); m != nil && !strings.HasPrefix(m[1], "_") {
			out = append(out, m[1])
			if len(out) >= maxScripts {
				break
			}
		}
	}
	return out
}

// packageScripts returns the "scripts" of package.json in file order (JSON parses as YAML).
func packageScripts(path string) []string {
	raw, err := readHead(path, 512<<10)
	if err != nil {
		return nil
	}
	var doc struct {
		Scripts yaml.Node `yaml:"scripts"`
	}
	if yaml.Unmarshal(raw, &doc) != nil || doc.Scripts.Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for i := 0; i+1 < len(doc.Scripts.Content) && len(out) < maxScripts; i += 2 {
		n := doc.Scripts.Content[i].Value
		if strings.HasPrefix(n, "pre") || strings.HasPrefix(n, "post") {
			continue // lifecycle hooks run with their script
		}
		out = append(out, n)
	}
	return out
}

// ---------------------------------------------------------------- runs

// RunInfo describes one execution of a script.
type RunInfo struct {
	ID         string     `json:"id"`
	ProjectID  string     `json:"project_id"`
	ScriptID   string     `json:"script_id"`
	Name       string     `json:"name"`
	Command    string     `json:"command"`
	Dir        string     `json:"dir"`
	Status     string     `json:"status"` // running | success | error | cancelled
	ExitCode   int        `json:"exit_code"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ScriptRun is a running or finished script with its output.
type ScriptRun struct {
	RunInfo

	mu      sync.Mutex
	buf     []byte
	start   int64 // output offset of buf[0]
	stopped bool
	cancel  context.CancelFunc
	done    chan struct{}
}

func (r *ScriptRun) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if over := len(r.buf) - maxScriptOutput; over > 0 {
		r.buf = append([]byte(nil), r.buf[over:]...)
		r.start += int64(over)
	}
	return len(p), nil
}

// output returns the output from offset since, the next offset and whether earlier output was dropped.
func (r *ScriptRun) output(since int64) (string, int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	end := r.start + int64(len(r.buf))
	trunc := false
	if since < r.start {
		since, trunc = r.start, r.start > 0
	}
	if since > end {
		since = end
	}
	return string(r.buf[since-r.start:]), end, trunc
}

func (r *ScriptRun) snapshot() RunInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.RunInfo
}

type scriptRuns struct {
	mu   sync.Mutex
	byID map[string]*ScriptRun
	list map[string][]*ScriptRun // project id → newest first
}

func (m *Module) projectRuns(projectID string) []RunInfo {
	m.runs.mu.Lock()
	list := append([]*ScriptRun(nil), m.runs.list[projectID]...)
	m.runs.mu.Unlock()
	out := make([]RunInfo, 0, len(list))
	for _, r := range list {
		out = append(out, r.snapshot())
	}
	return out
}

// pruneRuns drops the oldest finished runs beyond keptRuns; m.runs.mu is held.
func (m *Module) pruneRuns(projectID string) {
	list := m.runs.list[projectID]
	kept, finished := list[:0], 0
	for _, r := range list {
		if r.snapshot().Status != "running" {
			if finished++; finished > keptRuns {
				delete(m.runs.byID, r.ID)
				continue
			}
		}
		kept = append(kept, r)
	}
	m.runs.list[projectID] = kept
}

// startScript runs sc in the project directory through a login bash (so PATH from the profile
// applies) in its own process group, so stopping it also stops its children.
func (m *Module) startScript(p *store.Project, dir string, sc Script) (*ScriptRun, error) {
	m.runs.mu.Lock()
	for _, r := range m.runs.list[p.ID] {
		if r.ScriptID == sc.ID && r.snapshot().Status == "running" {
			m.runs.mu.Unlock()
			return nil, fmt.Errorf("%s 已经在运行", sc.Name)
		}
	}
	m.runs.mu.Unlock()

	baseDir := dir
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		baseDir = filepath.Dir(dir)
	}
	wd := filepath.Join(baseDir, filepath.FromSlash(sc.Dir))
	if absBase, err := filepath.Abs(baseDir); err == nil {
		if absWD, err := filepath.Abs(wd); err == nil {
			rel, rerr := filepath.Rel(absBase, absWD)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("脚本工作目录越界：%s", sc.Dir)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	shell := "bash"
	args := []string{"-lc", sc.Command}
	if _, err := lookPath("bash"); err != nil {
		shell, args = "sh", []string{"-c", sc.Command}
	}
	cmd := exec.Command(shell, args...)
	cmd.Dir = wd
	env := append(os.Environ(), "NO_COLOR=1", "TERM=dumb")
	for _, ev := range sc.env {
		if k := strings.TrimSpace(ev.Key); k != "" {
			env = append(env, k+"="+ev.Value)
		}
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	run := &ScriptRun{RunInfo: RunInfo{
		ID: uuid.NewString(), ProjectID: p.ID, ScriptID: sc.ID, Name: sc.Name, Command: sc.Command, Dir: sc.Dir,
		Status: "running", StartedAt: time.Now().UTC(),
	}, cancel: cancel, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = run, run
	fmt.Fprintf(run, "$ %s\n", sc.Command)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}

	m.runs.mu.Lock()
	m.runs.byID[run.ID] = run
	m.runs.list[p.ID] = append([]*ScriptRun{run}, m.runs.list[p.ID]...)
	m.pruneRuns(p.ID)
	m.runs.mu.Unlock()

	task := events.Task{
		ID: run.ID, Kind: "script", Module: "projects", Title: p.Name + " · " + sc.Name, Status: "running",
		Link: &events.Link{Module: "projects", Tab: p.ID, Ref: "script:" + run.ID}, StartedAt: run.StartedAt,
	}
	m.publish(events.TaskEvent(task, true))

	go func() { // stop: SIGTERM to the group, SIGKILL if it lingers
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-run.done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-run.done:
		}
	}()
	go func() {
		err := cmd.Wait()
		fin := time.Now().UTC()
		run.mu.Lock()
		run.FinishedAt = &fin
		switch {
		case run.stopped:
			run.Status = "cancelled"
		case err == nil:
			run.Status = "success"
		default:
			run.Status = "error"
		}
		run.ExitCode = cmd.ProcessState.ExitCode()
		status, code := run.Status, run.ExitCode
		run.mu.Unlock()
		close(run.done)
		cancel()
		fmt.Fprintf(run, "\n[%s，退出码 %d，用时 %s]\n", map[string]string{"success": "完成", "error": "失败", "cancelled": "已停止"}[status], code, fin.Sub(run.StartedAt).Round(100*time.Millisecond))
		task.Status, task.FinishedAt = status, &fin
		if status == "error" {
			out, _, _ := run.output(0)
			task.Message = fmt.Sprintf("退出码 %d · %s", code, lastLines(out, 1))
		}
		m.publish(events.TaskEvent(task, false))
		m.runs.mu.Lock()
		m.pruneRuns(p.ID)
		m.runs.mu.Unlock()
		if fresh, err := m.st.GetProject(p.ID); err == nil {
			m.Refresh(context.Background(), fresh) // builds may touch the work tree
		}
	}()
	return run, nil
}

func (m *Module) stopScript(id string) bool {
	m.runs.mu.Lock()
	r := m.runs.byID[id]
	m.runs.mu.Unlock()
	if r == nil {
		return false
	}
	r.mu.Lock()
	running := r.Status == "running"
	if running {
		r.stopped = true
	}
	r.mu.Unlock()
	if running {
		r.cancel()
	}
	return true
}

// stopAllScripts is called on shutdown.
func (m *Module) stopAllScripts() {
	m.runs.mu.Lock()
	all := make([]*ScriptRun, 0, len(m.runs.byID))
	for _, r := range m.runs.byID {
		all = append(all, r)
	}
	m.runs.mu.Unlock()
	for _, r := range all {
		m.stopScript(r.ID)
	}
	for _, r := range all {
		select {
		case <-r.done:
		case <-time.After(6 * time.Second):
		}
	}
}

// ---------------------------------------------------------------- HTTP

func (m *Module) mountScripts(r chi.Router) {
	r.Get("/projects-hub/{id}/scripts", m.handleScripts)
	r.Put("/projects-hub/{id}/scripts/custom", m.handleCustomScripts)
	r.Post("/projects-hub/{id}/scripts/run", m.handleRunScript)
	r.Get("/projects-hub/script-runs/{rid}", m.handleScriptRun)
	r.Post("/projects-hub/script-runs/{rid}/stop", m.handleStopScript)
}

func (m *Module) scriptsOf(p *store.Project, dir string) ([]Script, []store.ProjectScript, error) {
	custom, err := m.st.GetProjectScripts(p.ID)
	if err != nil {
		return nil, nil, err
	}
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		out := make([]Script, 0, len(custom))
		for _, c := range custom {
			scDir := c.Dir
			if scDir == "" {
				scDir = "."
			}
			out = append(out, Script{
				ID:      "custom:" + c.Name,
				Source:  "custom",
				Name:    c.Name,
				Dir:     scDir,
				Command: c.Command,
				Long:    longScript.MatchString(c.Name),
				Pinned:  c.Pinned,
				HasEnv:  len(c.Env) > 0,
				env:     c.Env,
			})
		}
		return out, custom, nil
	}
	return detectScripts(dir, custom), custom, nil
}

func (m *Module) handleScripts(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	scripts, custom, err := m.scriptsOf(p, dir)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scripts": scripts, "custom": custom, "runs": m.projectRuns(p.ID), "run_targets": detectRunTargets(dir)})
}

func (m *Module) handleCustomScripts(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in []store.ProjectScript
	if !decode(w, r, &in) {
		return
	}
	out, err := m.st.SetProjectScripts(p.ID, in)
	if errors.Is(err, store.ErrNotFound) {
		storeErr(w, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (m *Module) handleRunScript(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		ScriptID string `json:"script_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	scripts, _, err := m.scriptsOf(p, dir)
	if err != nil {
		storeErr(w, err)
		return
	}
	// Only scripts the server itself detected (or the user saved) can run.
	for _, sc := range scripts {
		if sc.ID == in.ScriptID {
			run, err := m.startScript(p, dir, sc)
			if err != nil {
				writeErr(w, http.StatusConflict, err)
				return
			}
			writeJSON(w, http.StatusOK, run.snapshot())
			return
		}
	}
	writeErr(w, http.StatusNotFound, errors.New("没有这个命令（项目文件可能已变化，请刷新）"))
}

func (m *Module) handleScriptRun(w http.ResponseWriter, r *http.Request) {
	m.runs.mu.Lock()
	run := m.runs.byID[chi.URLParam(r, "rid")]
	m.runs.mu.Unlock()
	if run == nil {
		writeErr(w, http.StatusNotFound, errors.New("运行记录不存在（只保留在内存里，重启后清空）"))
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	out, next, trunc := run.output(since)
	writeJSON(w, http.StatusOK, map[string]any{"run": run.snapshot(), "output": out, "next": next, "truncated": trunc})
}

func (m *Module) handleStopScript(w http.ResponseWriter, r *http.Request) {
	if !m.stopScript(chi.URLParam(r, "rid")) {
		writeErr(w, http.StatusNotFound, errors.New("运行记录不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
