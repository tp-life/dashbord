package localsvc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
)

// systemdProvider manages systemd units on Linux, in both the system and the --user scope.
type systemdProvider struct {
	r          Runner
	cgroupRoot string // /sys/fs/cgroup (overridable in tests)
	// journalReadable reports whether this user may read the system journal (overridable in tests).
	journalReadable func() bool
}

func newSystemdProvider(r Runner) *systemdProvider {
	return &systemdProvider{r: r, cgroupRoot: "/sys/fs/cgroup", journalReadable: systemJournalReadable}
}

// systemJournalReadable: root, or a member of a group journald grants read access to (systemd-journal
// everywhere; adm on Debian / Ubuntu, wheel on Arch / Fedora via ACLs). Anyone else running
// journalctl sees only their own user's entries, i.e. nothing for a system unit.
func systemJournalReadable() bool {
	if os.Geteuid() == 0 {
		return true
	}
	gids, err := os.Getgroups()
	if err != nil {
		return true // unknown: let journalctl try
	}
	for _, gid := range gids {
		if g, err := user.LookupGroupId(strconv.Itoa(gid)); err == nil {
			switch g.Name {
			case "systemd-journal", "adm", "wheel":
				return true
			}
		}
	}
	return false
}

// errJournalDenied explains empty system-unit logs for users outside the journal groups.
var errJournalDenied = errors.New("当前用户无权读取系统日志：请在「本机服务 · 设置」中保存 sudo 密码，或将当前用户加入 systemd-journal 组后重新登录")

// journalSudo decides how to run journalctl for svc: directly when the journal is readable (or for
// --user units), otherwise through sudo when sudo works without prompting.
func (p *systemdProvider) journalSudo(ctx context.Context, svc *store.LocalService) (bool, error) {
	if svc.Scope == "user" || p.journalReadable == nil || p.journalReadable() {
		return false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := p.r.Run(cctx, Cmd{Name: "true", Sudo: true}); err != nil {
		return false, errJournalDenied
	}
	return true, nil
}

func (p *systemdProvider) Kind() string { return store.LocalKindSystemd }

func (p *systemdProvider) Available() bool {
	return runtime.GOOS == "linux" && p.r.LookPath("systemctl")
}

func scopeArgs(scope string, args ...string) []string {
	if scope == "user" {
		return append([]string{"--user"}, args...)
	}
	return args
}

func (p *systemdProvider) Discover(ctx context.Context, q string) ([]Candidate, error) {
	var (
		mu   sync.Mutex
		out  []Candidate
		errs []error
		wg   sync.WaitGroup
	)
	for _, scope := range []string{"system", "user"} {
		wg.Add(1)
		go func(scope string) {
			defer wg.Done()
			cands, err := p.discoverScope(ctx, scope, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			out = append(out, cands...)
		}(scope)
	}
	wg.Wait()
	if len(out) == 0 && len(errs) > 0 {
		return nil, errs[0]
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

type unitRow struct {
	enabled, active, sub, desc string
}

func (p *systemdProvider) discoverScope(ctx context.Context, scope, q string) ([]Candidate, error) {
	files, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(scope, "list-unit-files", "--type=service", "--no-legend", "--plain", "--no-pager")})
	if err != nil {
		return nil, err
	}
	units, _ := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(scope, "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")})
	rows := parseUnitFiles(files)
	for name, u := range parseListUnits(units) {
		row := rows[name]
		row.active, row.sub, row.desc = u.active, u.sub, u.desc
		rows[name] = row
	}
	out := make([]Candidate, 0)
	for name, row := range rows {
		// Template units (foo@.service) cannot be started directly.
		if strings.HasSuffix(name, "@.service") {
			continue
		}
		if !matchQuery(q, name, row.desc) {
			continue
		}
		out = append(out, Candidate{
			Kind:        store.LocalKindSystemd,
			Ref:         name,
			Scope:       scope,
			Name:        strings.TrimSuffix(name, ".service"),
			Description: row.desc,
			State:       mapSystemdState(row.active, ""),
			Enabled:     row.enabled,
		})
	}
	return out, nil
}

// parseUnitFiles parses `systemctl list-unit-files --plain --no-legend`: "UNIT STATE [PRESET]".
func parseUnitFiles(b []byte) map[string]unitRow {
	rows := map[string]unitRow{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || !strings.HasSuffix(f[0], ".service") {
			continue
		}
		rows[f[0]] = unitRow{enabled: f[1]}
	}
	return rows
}

// parseListUnits parses `systemctl list-units --plain --no-legend`: "UNIT LOAD ACTIVE SUB DESCRIPTION...".
func parseListUnits(b []byte) map[string]unitRow {
	rows := map[string]unitRow{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "●"))
		f := strings.Fields(line)
		if len(f) < 4 || !strings.HasSuffix(f[0], ".service") {
			continue
		}
		desc := ""
		if len(f) > 4 {
			desc = strings.Join(f[4:], " ")
		}
		rows[f[0]] = unitRow{active: f[2], sub: f[3], desc: desc}
	}
	return rows
}

func mapSystemdState(active, load string) string {
	if load == "not-found" {
		return StateNotFound
	}
	switch active {
	case "active", "reloading":
		return StateRunning
	case "inactive", "":
		return StateStopped
	case "failed":
		return StateFailed
	case "activating":
		return StateStarting
	case "deactivating":
		return StateStopping
	}
	return StateUnknown
}

var systemdShowProps = "Id,Description,LoadState,ActiveState,SubState,MainPID,ControlGroup,FragmentPath,DropInPaths,UnitFileState,ExecMainStartTimestamp,ExecMainStatus,Result"

func (p *systemdProvider) show(ctx context.Context, svc *store.LocalService) (map[string]string, error) {
	b, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(svc.Scope, "show", svc.Ref, "-p", systemdShowProps, "--timestamp=unix", "--no-pager")})
	if err != nil {
		return nil, err
	}
	return parseKeyValues(b), nil
}

func parseKeyValues(b []byte) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

func parseSystemdTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "@") {
		if sec, err := strconv.ParseInt(v[1:], 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0)
		}
		return time.Time{}
	}
	if t, err := time.Parse("Mon 2006-01-02 15:04:05 MST", v); err == nil {
		return t
	}
	return time.Time{}
}

func (p *systemdProvider) Status(ctx context.Context, svc *store.LocalService) (*Status, error) {
	m, err := p.show(ctx, svc)
	if err != nil {
		return nil, err
	}
	st := &Status{
		State:    mapSystemdState(m["ActiveState"], m["LoadState"]),
		SubState: m["SubState"],
		Enabled:  m["UnitFileState"],
		Detail:   m["Description"],
	}
	st.MainPID, _ = strconv.Atoi(m["MainPID"])
	if st.State == StateRunning || st.State == StateStarting || st.State == StateStopping {
		st.Since = parseSystemdTime(m["ExecMainStartTimestamp"])
	}
	if code, err := strconv.Atoi(m["ExecMainStatus"]); err == nil && st.State == StateFailed {
		st.ExitCode = &code
	}
	if cg := m["ControlGroup"]; cg != "" {
		st.PIDs = readCgroupPIDs(filepath.Join(p.cgroupRoot, filepath.Clean("/"+cg), "cgroup.procs"))
	}
	if len(st.PIDs) == 0 && st.MainPID > 0 {
		st.PIDs = []int{st.MainPID}
	}
	if st.State == StateStopped || st.State == StateFailed {
		markDetached(ctx, st, p.LaunchSpec(ctx, svc), "systemd")
	}
	return st, nil
}

func readCgroupPIDs(path string) []int {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func (p *systemdProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
	if !validActions[action] {
		return ErrUnsupported
	}
	if p.unitDown(ctx, svc) && (action == "start" || action == "restart" || action == "stop") {
		// A copy running outside systemd keeps the unit's own instance from staying up: end it.
		ended, err := endDetached(ctx, p.r, p.LaunchSpec(ctx, svc), svc.Scope != "user")
		if err != nil {
			return err
		}
		if ended && action == "restart" {
			action = "start"
		}
	}
	_, err := p.r.Run(ctx, Cmd{
		Name: "systemctl",
		Args: scopeArgs(svc.Scope, append(controlFlags(), action, svc.Ref)...),
		Sudo: svc.Scope != "user",
	})
	return err
}

// unitDown reports whether the unit itself is not running (so a process with its ExecStart command
// line is a detached copy, not systemd's).
func (p *systemdProvider) unitDown(ctx context.Context, svc *store.LocalService) bool {
	m, err := p.show(ctx, svc)
	if err != nil {
		return false
	}
	st := mapSystemdState(m["ActiveState"], m["LoadState"])
	return st == StateStopped || st == StateFailed
}

func controlFlags() []string { return []string{"--no-ask-password"} }

func (p *systemdProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
	args := scopeArgs(svc.Scope, "-u", svc.Ref, "-n", itoa(n), "--no-pager", "-o", "short-iso")
	if follow {
		args = append(args, "-f")
	}
	sudo, err := p.journalSudo(ctx, svc)
	if err != nil {
		return nil, err
	}
	return p.r.Stream(ctx, Cmd{Name: "journalctl", Args: args, Sudo: sudo})
}

func (p *systemdProvider) ConfigFiles(ctx context.Context, svc *store.LocalService) ([]string, error) {
	m, err := p.show(ctx, svc)
	if err != nil {
		return nil, err
	}
	var out []string
	if f := m["FragmentPath"]; f != "" {
		out = append(out, f)
	}
	out = append(out, strings.Fields(m["DropInPaths"])...)
	return uniqueStrings(out), nil
}

// LaunchSpec reads ExecStart / WorkingDirectory / EnvironmentFiles of the unit.
func (p *systemdProvider) LaunchSpec(ctx context.Context, svc *store.LocalService) *launchSpec {
	b, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(svc.Scope, "show", svc.Ref, "-p", "ExecStart,WorkingDirectory,EnvironmentFiles,Environment", "--no-pager")})
	if err != nil {
		return nil
	}
	return parseSystemdLaunch(b)
}

func parseSystemdLaunch(b []byte) *launchSpec {
	ls := &launchSpec{Env: map[string]string{}}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "ExecStart":
			// { path=/usr/bin/sshd ; argv[]=/usr/bin/sshd -D ; ignore_errors=no ; ... }
			if ls.Argv != nil {
				continue // several ExecStart= lines (Type=oneshot): the first is the main program
			}
			if i := strings.Index(v, "argv[]="); i >= 0 {
				rest := v[i+len("argv[]="):]
				if j := strings.Index(rest, " ; "); j >= 0 {
					rest = rest[:j]
				}
				ls.Argv = splitWords(rest)
			}
		case "WorkingDirectory":
			ls.Cwd = strings.TrimLeft(strings.TrimSpace(v), "-!")
			if ls.Cwd == "~" {
				ls.Cwd = ""
			}
		case "EnvironmentFiles":
			// "/etc/default/ssh (ignore_errors=yes)"
			if f := strings.TrimSpace(strings.SplitN(v, " (", 2)[0]); f != "" {
				ls.EnvFiles = append(ls.EnvFiles, f)
			}
		case "Environment":
			for _, kv := range splitWords(v) {
				if ek, ev, ok := strings.Cut(kv, "="); ok {
					ls.Env[ek] = ev
				}
			}
		}
	}
	return ls
}

// AfterConfigWrite reloads the systemd manager after a unit file or drop-in was edited.
func (p *systemdProvider) AfterConfigWrite(ctx context.Context, svc *store.LocalService, path string) (string, error) {
	files, _ := p.ConfigFiles(ctx, svc)
	for _, f := range files {
		if f == path {
			if _, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(svc.Scope, "--no-ask-password", "daemon-reload"), Sudo: svc.Scope != "user"}); err != nil {
				return "", err
			}
			return "已执行 systemctl daemon-reload，重启服务后生效", nil
		}
	}
	return "配置已保存，重启服务后生效", nil
}
