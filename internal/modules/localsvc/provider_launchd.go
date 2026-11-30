package localsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/store"
)

// launchdProvider manages launchd jobs on macOS (user LaunchAgents and system LaunchDaemons).
type launchdProvider struct {
	r    Runner
	uid  int
	home string
	goos string
}

func newLaunchdProvider(r Runner) *launchdProvider {
	home, _ := os.UserHomeDir()
	return &launchdProvider{r: r, uid: os.Getuid(), home: home, goos: runtime.GOOS}
}

func (p *launchdProvider) Kind() string { return store.LocalKindLaunchd }

func (p *launchdProvider) Available() bool {
	return p.goos == "darwin" && p.r.LookPath("launchctl")
}

type launchdDir struct {
	path  string
	scope string
}

func (p *launchdProvider) dirs() []launchdDir {
	return []launchdDir{
		{filepath.Join(p.home, "Library/LaunchAgents"), "user"},
		{"/Library/LaunchAgents", "user"},
		{"/Library/LaunchDaemons", "system"},
	}
}

func (p *launchdProvider) domain(scope string) string {
	if scope == "system" {
		return "system"
	}
	return "gui/" + strconv.Itoa(p.uid)
}

func (p *launchdProvider) target(svc *store.LocalService) string {
	return p.domain(svc.Scope) + "/" + svc.Ref
}

// parseLaunchctlList parses `launchctl list`: "PID\tStatus\tLabel".
func parseLaunchctlList(b []byte) map[string]int {
	out := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 || f[0] == "PID" {
			continue
		}
		pid, _ := strconv.Atoi(f[0]) // "-" => 0 (loaded, not running)
		out[f[2]] = pid
	}
	return out
}

func (p *launchdProvider) Discover(ctx context.Context, q string) ([]Candidate, error) {
	listOut, _ := p.r.Run(ctx, Cmd{Name: "launchctl", Args: []string{"list"}})
	loaded := parseLaunchctlList(listOut)
	var out []Candidate
	for _, d := range p.dirs() {
		entries, err := os.ReadDir(d.path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".plist") {
				continue
			}
			label := strings.TrimSuffix(e.Name(), ".plist")
			if !matchQuery(q, label) {
				continue
			}
			c := Candidate{
				Kind:        store.LocalKindLaunchd,
				Ref:         label,
				Scope:       d.scope,
				Name:        label,
				Description: filepath.Join(d.path, e.Name()),
				State:       StateStopped,
				ConfigPaths: []string{filepath.Join(d.path, e.Name())},
			}
			if pid, ok := loaded[label]; ok {
				c.Enabled = "loaded"
				if pid > 0 {
					c.State, c.PID = StateRunning, pid
				}
			} else if d.scope == "system" {
				if st := systemJobStatus(ctx, p.r, label, c.ConfigPaths[0]); st != nil {
					c.State, c.PID, c.Enabled = st.State, st.MainPID, st.Enabled
				}
			}
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// parseLaunchctlPrint extracts top-level "key = value" pairs from `launchctl print <target>`.
func parseLaunchctlPrint(b []byte) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	depth := 0
	for sc.Scan() {
		line := sc.Text()
		trim := strings.TrimSpace(line)
		if strings.HasSuffix(trim, "{") {
			depth++
			continue
		}
		if trim == "}" {
			depth--
			continue
		}
		if depth != 1 {
			continue
		}
		if k, v, ok := strings.Cut(trim, " = "); ok {
			if _, dup := m[k]; !dup {
				m[k] = strings.TrimSpace(v)
			}
		}
	}
	return m
}

func (p *launchdProvider) print(ctx context.Context, svc *store.LocalService) (map[string]string, error) {
	b, err := p.r.Run(ctx, Cmd{Name: "launchctl", Args: []string{"print", p.target(svc)}})
	if err != nil {
		return nil, err
	}
	return parseLaunchctlPrint(b), nil
}

func (p *launchdProvider) Status(ctx context.Context, svc *store.LocalService) (*Status, error) {
	if svc.Scope == "system" {
		if st := systemJobStatus(ctx, p.r, svc.Ref, p.plistPath(ctx, svc)); st != nil {
			return st, nil
		}
	}
	m, err := p.print(ctx, svc)
	if err != nil {
		// Not bootstrapped into the domain: the job exists on disk but is unloaded.
		if p.plistPath(ctx, svc) != "" {
			return &Status{State: StateStopped, Enabled: "unloaded"}, nil
		}
		return &Status{State: StateNotFound, Error: "未找到该 launchd 任务"}, nil
	}
	st := &Status{SubState: m["state"], Enabled: "loaded", Detail: m["program"]}
	if pid, _ := strconv.Atoi(m["pid"]); pid > 0 {
		st.MainPID = pid
		st.PIDs = []int{pid}
	}
	switch {
	case m["state"] == "running" || st.MainPID > 0:
		st.State = StateRunning
	default:
		st.State = StateStopped
		if code, ok := leadingInt(m["last exit code"]); ok && code != 0 {
			st.State = StateFailed
			st.ExitCode = &code
		}
	}
	return st, nil
}

func (p *launchdProvider) plistPath(ctx context.Context, svc *store.LocalService) string {
	for _, cp := range svc.ConfigPaths {
		if strings.HasSuffix(cp, ".plist") && fileExists(expandHome(cp)) {
			return expandHome(cp)
		}
	}
	for _, d := range p.dirs() {
		if (svc.Scope == "system") != (d.scope == "system") {
			continue
		}
		f := filepath.Join(d.path, svc.Ref+".plist")
		if fileExists(f) {
			return f
		}
	}
	if m, err := p.print(ctx, svc); err == nil && m["path"] != "" {
		return m["path"]
	}
	return ""
}

func (p *launchdProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
	sudo := svc.Scope == "system"
	run := func(args ...string) error {
		_, err := p.r.Run(ctx, Cmd{Name: "launchctl", Args: args, Sudo: sudo})
		return err
	}
	if svc.Scope == "system" && (action == "start" || action == "restart" || action == "stop") {
		// A copy of the job's command running outside launchd holds the tool's ports / instance
		// lock, so launchd's own instance would just exit again: end it first.
		ended, err := p.endDetached(ctx, svc)
		if err != nil {
			return err
		}
		if ended && action == "restart" {
			action = "start" // launchd's job was not running, so there is nothing to restart
		}
	}
	switch action {
	case "start":
		if _, err := p.print(ctx, svc); err != nil {
			plist := p.plistPath(ctx, svc)
			if plist == "" {
				return errors.New("找不到该任务的 plist 文件，无法加载")
			}
			if err := run("bootstrap", p.domain(svc.Scope), plist); err != nil {
				return err
			}
		}
		return run("kickstart", p.target(svc))
	case "stop":
		return run("bootout", p.target(svc))
	case "restart":
		if _, err := p.print(ctx, svc); err != nil {
			return p.Control(ctx, svc, "start")
		}
		return run("kickstart", "-k", p.target(svc))
	case "enable", "disable":
		return run(action, p.target(svc))
	}
	return ErrUnsupported
}

// detachedPID is a process running the job's exact command line while launchd's job itself is
// not running (0 when there is none, or launchd runs the job).
func (p *launchdProvider) detachedPID(ctx context.Context, svc *store.LocalService) int {
	if m, err := p.print(ctx, svc); err == nil {
		if pid, _ := strconv.Atoi(m["pid"]); pid > 0 || m["state"] == "running" {
			return 0
		}
	}
	plist := p.plistPath(ctx, svc)
	if plist == "" {
		return 0
	}
	return argvPID(ctx, p.r, p.readPlist(ctx, plist))
}

// endDetached terminates a detached copy of a system job (SIGTERM, so it cleans up) and waits for
// it to exit, so launchd can start its own instance.
func (p *launchdProvider) endDetached(ctx context.Context, svc *store.LocalService) (bool, error) {
	pid := p.detachedPID(ctx, svc)
	if pid == 0 {
		return false, nil
	}
	if _, err := p.r.Run(ctx, Cmd{Name: "kill", Args: []string{strconv.Itoa(pid)}, Sudo: true}); err != nil {
		return false, fmt.Errorf("结束未受 launchd 托管的进程 %d 失败: %w", pid, err)
	}
	deadline := time.Now().Add(detachedExitTimeout)
	for p.detachedPID(ctx, svc) == pid {
		if time.Now().After(deadline) {
			return true, fmt.Errorf("等待未受 launchd 托管的进程 %d 退出超时", pid)
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return true, nil
}

// detachedExitTimeout bounds the wait for a detached process to exit after SIGTERM.
var detachedExitTimeout = 10 * time.Second

type plistInfo struct {
	Label                string            `json:"Label"`
	Program              string            `json:"Program"`
	ProgramArguments     []string          `json:"ProgramArguments"`
	StandardOutPath      string            `json:"StandardOutPath"`
	StandardErrorPath    string            `json:"StandardErrorPath"`
	WorkingDirectory     string            `json:"WorkingDirectory"`
	EnvironmentVariables map[string]string `json:"EnvironmentVariables"`
}

func (p *launchdProvider) readPlist(ctx context.Context, path string) plistInfo {
	return readPlistInfo(ctx, p.r, path)
}

func readPlistInfo(ctx context.Context, r Runner, path string) plistInfo {
	var info plistInfo
	if b, err := r.Run(ctx, Cmd{Name: "plutil", Args: []string{"-convert", "json", "-o", "-", "--", path}}); err == nil {
		_ = json.Unmarshal(b, &info)
		return info
	}
	// plists containing <date>/<data> cannot be converted to JSON; extract the keys we need one by one.
	get := func(key string) string {
		b, err := r.Run(ctx, Cmd{Name: "plutil", Args: []string{"-extract", key, "raw", "-o", "-", "--", path}})
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	info.StandardOutPath = get("StandardOutPath")
	info.StandardErrorPath = get("StandardErrorPath")
	info.Program = get("Program")
	if a := get("ProgramArguments.0"); a != "" {
		info.ProgramArguments = []string{a}
	}
	return info
}

// program is the executable the job runs.
func (i plistInfo) program() string {
	if i.Program != "" {
		return i.Program
	}
	if len(i.ProgramArguments) > 0 {
		return i.ProgramArguments[0]
	}
	return ""
}

// programPID finds a running process whose command line starts with program. ps / pgrep see every
// user's processes, so this works for root daemons without sudo.
func programPID(ctx context.Context, r Runner, program string) int {
	if program == "" {
		return 0
	}
	out, err := r.Run(ctx, Cmd{Name: "pgrep", Args: []string{"-f", "^" + regexp.QuoteMeta(program) + "( |$)"}})
	if err != nil {
		return 0
	}
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

// argvPID finds a running process with exactly the job's command line (program and arguments), so
// an unrelated invocation of the same binary (a CLI subcommand) is not mistaken for the service.
func argvPID(ctx context.Context, r Runner, info plistInfo) int {
	argv := info.ProgramArguments
	if len(argv) == 0 && info.Program != "" {
		argv = []string{info.Program}
	}
	if len(argv) == 0 {
		return 0
	}
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = regexp.QuoteMeta(a)
	}
	out, err := r.Run(ctx, Cmd{Name: "pgrep", Args: []string{"-f", "^" + strings.Join(parts, " ") + "$"}})
	if err != nil {
		return 0
	}
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

// systemJobStatus reads a job in launchd's system domain. A normal user's `launchctl list` only
// shows its own (gui) domain, so system daemons need `launchctl print system/<label>`; when even
// that is refused, the job's program is looked up in the process table.
func systemJobStatus(ctx context.Context, r Runner, label, plist string) *Status {
	if b, err := r.Run(ctx, Cmd{Name: "launchctl", Args: []string{"print", "system/" + label}}); err == nil {
		m := parseLaunchctlPrint(b)
		st := &Status{SubState: m["state"], Enabled: "loaded", Detail: m["program"]}
		if pid, _ := strconv.Atoi(m["pid"]); pid > 0 {
			st.MainPID, st.PIDs = pid, []int{pid}
		}
		switch {
		case m["state"] == "running" || st.MainPID > 0:
			st.State = StateRunning
			return st
		default:
			st.State = StateStopped
			if code, ok := leadingInt(m["last exit code"]); ok && code != 0 {
				st.State, st.ExitCode = StateFailed, &code
			}
		}
		// The job is not running, but the same command may have been started outside launchd
		// (e.g. a restart that detached from it); launchd then reports it stopped while it serves.
		if plist != "" {
			if pid := argvPID(ctx, r, readPlistInfo(ctx, r, plist)); pid > 0 {
				return &Status{State: StateRunning, MainPID: pid, PIDs: []int{pid}, Enabled: st.Enabled, Detail: st.Detail,
					Error: fmt.Sprintf("进程运行中（PID %d），但不受 launchd 托管：停止/重启服务对它无效，需先结束该进程再由 launchd 启动", pid)}
			}
		}
		return st
	}
	if plist == "" {
		return nil
	}
	prog := readPlistInfo(ctx, r, plist).program()
	if pid := programPID(ctx, r, prog); pid > 0 {
		return &Status{State: StateRunning, MainPID: pid, PIDs: []int{pid}, Detail: prog}
	}
	return &Status{State: StateStopped, Enabled: "unloaded", Detail: prog}
}

func (p *launchdProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
	var files []string
	if svc.Spec.LogPath != "" {
		files = append(files, expandHome(svc.Spec.LogPath))
	}
	if plist := p.plistPath(ctx, svc); plist != "" {
		info := p.readPlist(ctx, plist)
		files = append(files, info.StandardOutPath, info.StandardErrorPath)
	}
	files = uniqueStrings(files)
	if len(files) == 0 {
		return nil, errors.New("该 launchd 任务未配置 StandardOutPath / StandardErrorPath，可在服务设置中填写日志文件路径")
	}
	return tailFiles(ctx, p.r, files, follow, n, false)
}

func (p *launchdProvider) ConfigFiles(ctx context.Context, svc *store.LocalService) ([]string, error) {
	if plist := p.plistPath(ctx, svc); plist != "" {
		return []string{plist}, nil
	}
	return nil, nil
}

func (p *launchdProvider) LaunchSpec(ctx context.Context, svc *store.LocalService) *launchSpec {
	plist := p.plistPath(ctx, svc)
	if plist == "" {
		return nil
	}
	info := p.readPlist(ctx, plist)
	argv := info.ProgramArguments
	if len(argv) == 0 && info.Program != "" {
		argv = []string{info.Program}
	}
	if len(argv) == 0 {
		return nil
	}
	return &launchSpec{Argv: argv, Cwd: info.WorkingDirectory, Env: info.EnvironmentVariables}
}

func (p *launchdProvider) AfterConfigWrite(ctx context.Context, svc *store.LocalService, path string) (string, error) {
	if strings.HasSuffix(path, ".plist") {
		return "plist 已保存：需要「停止」再「启动」(bootout + bootstrap) 才会重新加载", nil
	}
	return "配置已保存，重启服务后生效", nil
}

// leadingInt parses the integer prefix of strings like "78: EX_CONFIG" or "-9".
func leadingInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || (end == 0 && s[end] == '-')) {
		end++
	}
	n, err := strconv.Atoi(s[:end])
	return n, err == nil
}
