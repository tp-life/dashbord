package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"dashbord/internal/store"
)

// brewProvider manages Homebrew services (`brew services`), on macOS and Linuxbrew.
type brewProvider struct {
	r Runner

	prefixOnce sync.Once
	prefix     string

	rootMu   sync.Mutex
	rootReqs map[string]bool // formula -> its service declares require_root
	// fileExists / brewBin are replaceable in tests.
	fileExists func(string) bool
	brewBin    func() string
	goos       string
}

func newBrewProvider(r Runner) *brewProvider {
	return &brewProvider{r: r, rootReqs: map[string]bool{}, fileExists: fileExists, brewBin: brewBin, goos: runtime.GOOS}
}

// brewBin is the absolute brew path when known, so `sudo brew …` works whatever sudo's PATH is.
func brewBin() string {
	if p, err := exec.LookPath("brew"); err == nil {
		return p
	}
	return "brew"
}

// userPlist is where a plain `brew services start` registers a per-user LaunchAgent.
func userPlist(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library/LaunchAgents", "homebrew.mxcl."+name+".plist")
}

// systemPlist is where `sudo brew services start` registers a root LaunchDaemon.
func systemPlist(name string) string {
	return "/Library/LaunchDaemons/homebrew.mxcl." + name + ".plist"
}

// systemUnitName is the systemd unit `sudo brew services start` registers on Linux.
func systemUnitName(name string) string { return "homebrew." + name + ".service" }

// systemDefinition is the root service definition `sudo brew services start` left on disk: a
// LaunchDaemon on macOS, a system-wide systemd unit on Linux. "" when there is none.
func (p *brewProvider) systemDefinition(name string) string {
	var candidates []string
	if p.goos == "darwin" {
		candidates = []string{systemPlist(name)}
	} else {
		candidates = []string{"/usr/lib/systemd/system/" + systemUnitName(name), "/etc/systemd/system/" + systemUnitName(name)}
	}
	for _, c := range candidates {
		if p.fileExists(c) {
			return c
		}
	}
	return ""
}

// requireRoot reports whether the formula's service block declares `require_root true` (e.g.
// tailscale, dnsmasq): those must be started with sudo as a system LaunchDaemon, since a per-user
// LaunchAgent fails to bootstrap.
func (p *brewProvider) requireRoot(ctx context.Context, name string) bool {
	p.rootMu.Lock()
	v, ok := p.rootReqs[name]
	p.rootMu.Unlock()
	if ok {
		return v
	}
	b, err := p.r.Run(ctx, Cmd{Name: "brew", Args: []string{"info", "--json=v2", "--formula", name}})
	if err != nil {
		return false // unknown (e.g. a cask or a transient error): don't cache
	}
	var info struct {
		Formulae []struct {
			Service *struct {
				RequireRoot bool `json:"require_root"`
			} `json:"service"`
		} `json:"formulae"`
	}
	if json.Unmarshal(b, &info) == nil && len(info.Formulae) > 0 && info.Formulae[0].Service != nil {
		v = info.Formulae[0].Service.RequireRoot
	}
	p.rootMu.Lock()
	p.rootReqs[name] = v
	p.rootMu.Unlock()
	return v
}

// asRoot decides whether `brew services` must run with sudo for this service.
func (p *brewProvider) asRoot(ctx context.Context, svc *store.LocalService) bool {
	if info, err := p.info(ctx, svc); err == nil && info.User == "root" {
		return true
	}
	if p.systemDefinition(svc.Ref) != "" {
		return true
	}
	return p.requireRoot(ctx, svc.Ref)
}

func isBrewRootError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "must be run as root")
}

func (p *brewProvider) Kind() string    { return store.LocalKindBrew }
func (p *brewProvider) Available() bool { return p.r.LookPath("brew") }

type brewService struct {
	Name         string `json:"name"`
	ServiceName  string `json:"service_name"`
	Status       string `json:"status"`
	Running      bool   `json:"running"`
	Loaded       bool   `json:"loaded"`
	PID          int    `json:"pid"`
	ExitCode     *int   `json:"exit_code"`
	User         string `json:"user"`
	File         string `json:"file"`
	Command      string `json:"command"`
	LogPath      string `json:"log_path"`
	ErrorLogPath string `json:"error_log_path"`
}

func mapBrewState(s brewService) string {
	switch s.Status {
	case "started", "scheduled":
		return StateRunning
	case "error":
		return StateFailed
	case "stopped", "none", "":
		if s.Running {
			return StateRunning
		}
		return StateStopped
	}
	return StateUnknown
}

func (p *brewProvider) Discover(ctx context.Context, q string) ([]Candidate, error) {
	b, err := p.r.Run(ctx, Cmd{Name: "brew", Args: []string{"services", "list", "--json"}})
	if err != nil {
		return nil, err
	}
	var list []brewService
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(list))
	for _, s := range list {
		if !matchQuery(q, s.Name) {
			continue
		}
		c := Candidate{Kind: store.LocalKindBrew, Ref: s.Name, Name: s.Name, Description: "brew services · " + s.Status, State: mapBrewState(s)}
		if c.State != StateRunning {
			// Started with sudo: the root LaunchDaemon is invisible to a user's `brew services list`.
			if st := p.systemStatus(ctx, s.Name); st != nil && st.State == StateRunning {
				c.State, c.PID, c.Description = st.State, st.MainPID, "brew services · root · 运行中"
			}
		}
		if s.File != "" {
			c.ConfigPaths = []string{s.File}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

func (p *brewProvider) info(ctx context.Context, svc *store.LocalService) (*brewService, error) {
	b, err := p.r.Run(ctx, Cmd{Name: "brew", Args: []string{"services", "info", svc.Ref, "--json"}})
	if err != nil {
		return nil, err
	}
	var list []brewService
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errors.New("brew 未返回该服务信息")
	}
	return &list[0], nil
}

func (p *brewProvider) Status(ctx context.Context, svc *store.LocalService) (*Status, error) {
	info, err := p.info(ctx, svc)
	if err != nil {
		if st := p.systemStatus(ctx, svc.Ref); st != nil {
			return st, nil
		}
		return nil, err
	}
	if info.PID <= 0 && mapBrewState(*info) != StateRunning {
		if st := p.systemStatus(ctx, svc.Ref); st != nil {
			return st, nil
		}
	}
	st := &Status{State: mapBrewState(*info), SubState: info.Status, Detail: info.Command}
	if info.Loaded {
		st.Enabled = "loaded"
	}
	if info.PID > 0 {
		st.MainPID = info.PID
		st.PIDs = []int{info.PID}
		st.State = StateRunning
	}
	if st.State == StateFailed && info.ExitCode != nil {
		st.ExitCode = info.ExitCode
	}
	return st, nil
}

func (p *brewProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
	switch action {
	case "start", "stop", "restart":
	case "enable":
		action = "start" // brew services start == run now and at login
	case "disable":
		action = "stop"
	default:
		return ErrUnsupported
	}
	root := p.asRoot(ctx, svc)
	if root && action != "stop" && p.fileExists(userPlist(svc.Ref)) {
		// A per-user LaunchAgent for a root-only formula keeps relaunching and failing
		// ("tailscaled requires root") next to the real system daemon: remove it first.
		_ = p.services(ctx, false, "stop", svc.Ref)
	}
	err := p.services(ctx, root, action, svc.Ref)
	if !root && isBrewRootError(err) && action != "stop" {
		// The failed attempt leaves a half-registered LaunchAgent behind: drop it, then retry as a
		// system LaunchDaemon.
		_ = p.services(ctx, false, "stop", svc.Ref)
		p.rootMu.Lock()
		p.rootReqs[svc.Ref] = true
		p.rootMu.Unlock()
		err = p.services(ctx, true, action, svc.Ref)
	}
	return err
}

func (p *brewProvider) services(ctx context.Context, root bool, action, name string) error {
	c := Cmd{Name: "brew", Args: []string{"services", action, name}}
	if root {
		c.Name, c.Sudo = p.brewBin(), true
	}
	_, err := p.r.Run(ctx, c)
	return err
}

// systemStatus reads a root-owned brew service straight from launchd, which `brew services info`
// run as a normal user cannot see. Printing the system domain does not need root.
func (p *brewProvider) systemStatus(ctx context.Context, name string) *Status {
	def := p.systemDefinition(name)
	if def == "" {
		return nil
	}
	var st *Status
	if p.goos == "darwin" {
		st = systemJobStatus(ctx, p.r, "homebrew.mxcl."+name, def)
	} else {
		// Started with sudo on Linux: a system unit, invisible to the user's `brew services list`.
		b, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: []string{"show", systemUnitName(name), "-p", "LoadState,ActiveState,SubState,MainPID,UnitFileState", "--no-pager"}})
		if err != nil {
			return nil
		}
		m := parseKeyValues(b)
		st = &Status{State: mapSystemdState(m["ActiveState"], m["LoadState"]), SubState: m["SubState"], Enabled: m["UnitFileState"], Detail: systemUnitName(name)}
		if pid, _ := strconv.Atoi(m["MainPID"]); pid > 0 {
			st.MainPID, st.PIDs = pid, []int{pid}
		}
	}
	if st != nil {
		st.Detail = "root · " + st.Detail
	}
	return st
}

func (p *brewProvider) brewPrefix(ctx context.Context) string {
	p.prefixOnce.Do(func() {
		if b, err := p.r.Run(ctx, Cmd{Name: "brew", Args: []string{"--prefix"}}); err == nil {
			p.prefix = strings.TrimSpace(string(b))
		}
	})
	return p.prefix
}

func (p *brewProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
	var files []string
	if svc.Spec.LogPath != "" {
		files = append(files, expandHome(svc.Spec.LogPath))
	}
	if info, err := p.info(ctx, svc); err == nil {
		files = append(files, info.LogPath, info.ErrorLogPath)
	}
	if prefix := p.brewPrefix(ctx); prefix != "" {
		m, _ := filepath.Glob(filepath.Join(prefix, "var/log", svc.Ref+"*.log"))
		files = append(files, m...)
		m, _ = filepath.Glob(filepath.Join(prefix, "var/log", svc.Ref, "*.log"))
		files = append(files, m...)
	}
	var existing []string
	for _, f := range uniqueStrings(files) {
		if fileExists(f) {
			existing = append(existing, f)
		}
	}
	if len(existing) == 0 {
		return nil, errors.New("未找到该 brew 服务的日志文件，可在服务设置中手动填写日志路径")
	}
	return tailFiles(ctx, p.r, existing, follow, n, false)
}

// brewBaseName strips a version suffix: "postgresql@16" -> "postgresql".
func brewBaseName(name string) string {
	if i := strings.Index(name, "@"); i > 0 {
		return name[:i]
	}
	return name
}

func (p *brewProvider) ConfigFiles(ctx context.Context, svc *store.LocalService) ([]string, error) {
	var out []string
	if info, err := p.info(ctx, svc); err == nil && info.File != "" {
		out = append(out, info.File)
	}
	prefix := p.brewPrefix(ctx)
	if prefix == "" {
		return out, nil
	}
	patterns := []string{
		filepath.Join(prefix, "etc", svc.Ref+"*"),
		filepath.Join(prefix, "etc", brewBaseName(svc.Ref)+"*"),
		filepath.Join(prefix, "var", svc.Ref, "*.conf"),
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			out = append(out, configFilesUnder(m, 20)...)
		}
	}
	out = uniqueStrings(out)
	if len(out) > 30 {
		out = out[:30]
	}
	return out, nil
}

// configFilesUnder returns path itself when it is a regular file, or the regular files directly inside it.
func configFilesUnder(path string, limit int) []string {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if !st.IsDir() {
		return []string{path}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if len(out) >= limit {
			break
		}
		if e.Type().IsRegular() {
			out = append(out, filepath.Join(path, e.Name()))
		}
	}
	return out
}
