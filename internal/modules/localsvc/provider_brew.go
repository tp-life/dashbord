package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"dashbord/internal/store"
)

// brewProvider manages Homebrew services (`brew services`), on macOS and Linuxbrew.
type brewProvider struct {
	r Runner

	prefixOnce sync.Once
	prefix     string
}

func newBrewProvider(r Runner) *brewProvider { return &brewProvider{r: r} }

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
		return nil, err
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
	_, err := p.r.Run(ctx, Cmd{Name: "brew", Args: []string{"services", action, svc.Ref}})
	return err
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
