package localsvc

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dashbord/internal/store"

	"github.com/shirou/gopsutil/v4/process"
)

// attachProvider binds to already running processes selected by match rules.
type attachProvider struct {
	r   Runner
	col *collector
	sup *supervisor
}

func (p *attachProvider) Kind() string    { return store.LocalKindAttach }
func (p *attachProvider) Available() bool { return true }

type procBrief struct {
	pid     int32
	ppid    int32
	name    string
	cmdline string
	user    string
	rss     uint64
}

// listProcs lists user-space processes; detail adds owner and RSS (discovery only, not the sampler).
func listProcs(ctx context.Context, detail bool) []procBrief {
	procs, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil
	}
	self := int32(os.Getpid())
	out := make([]procBrief, 0, len(procs))
	for _, pr := range procs {
		if pr.Pid == self {
			continue
		}
		name, _ := pr.NameWithContext(ctx)
		cmd, _ := pr.CmdlineWithContext(ctx)
		if cmd == "" { // kernel threads
			continue
		}
		pp, _ := pr.PpidWithContext(ctx)
		b := procBrief{pid: pr.Pid, ppid: pp, name: name, cmdline: cmd}
		if detail {
			b.user, _ = pr.UsernameWithContext(ctx)
			if mi, err := pr.MemoryInfoWithContext(ctx); err == nil && mi != nil {
				b.rss = mi.RSS
			}
		}
		out = append(out, b)
	}
	return out
}

// resolve returns the root pids matching the rule (processes whose parent is not itself a match).
func (p *attachProvider) resolve(ctx context.Context, m store.LocalMatchRule) ([]int, error) {
	if m.IsEmpty() {
		return nil, errors.New("未配置匹配条件")
	}
	var re *regexp.Regexp
	if m.CmdlineRegex != "" {
		var err error
		if re, err = regexp.Compile(m.CmdlineRegex); err != nil {
			return nil, err
		}
	}
	var portPIDs map[int32]bool
	if m.Port > 0 {
		portPIDs = map[int32]bool{}
		for pid, ports := range p.col.listeners(ctx) {
			for _, port := range ports {
				if port == m.Port {
					portPIDs[pid] = true
				}
			}
		}
	}
	// Fast path: only a pid.
	if m.PID > 0 && m.Name == "" && re == nil && portPIDs == nil {
		if _, ok := processCreated(m.PID); ok {
			return []int{m.PID}, nil
		}
		return nil, nil
	}
	matched := map[int32]procBrief{}
	for _, pr := range listProcs(ctx, false) {
		if m.PID > 0 && int(pr.pid) != m.PID {
			continue
		}
		if m.Name != "" && !strings.EqualFold(pr.name, m.Name) {
			continue
		}
		if re != nil && !re.MatchString(pr.cmdline) {
			continue
		}
		if portPIDs != nil && !portPIDs[pr.pid] {
			continue
		}
		matched[pr.pid] = pr
	}
	var roots []int
	for pid, pr := range matched {
		if _, parentMatched := matched[pr.ppid]; !parentMatched {
			roots = append(roots, int(pid))
		}
	}
	sort.Ints(roots)
	return roots, nil
}

// Discover lists running processes grouped by name. With an empty query it returns an overview of
// what is running (processes with listening ports first, then by memory); otherwise it filters by
// name / command line, or by listening port when the query is a number.
func (p *attachProvider) Discover(ctx context.Context, q string) ([]Candidate, error) {
	q = strings.TrimSpace(q)
	listen := p.col.listeners(ctx)
	port := 0
	if n, err := strconv.Atoi(q); err == nil && n > 0 && n < 65536 {
		port = n
	}

	var out []Candidate
	if port > 0 {
		for pid, ports := range listen {
			if !containsInt(ports, port) {
				continue
			}
			name := ""
			if pr, err := process.NewProcessWithContext(ctx, pid); err == nil {
				name, _ = pr.NameWithContext(ctx)
			}
			out = append(out, Candidate{Kind: store.LocalKindAttach, Name: name, PID: int(pid), State: StateRunning,
				Description: "监听端口 :" + q, Match: &store.LocalMatchRule{Port: port}, Procs: 1, Ports: []int{port}})
		}
	}

	type group struct {
		c       Candidate
		minPID  int32
		hasPort bool
	}
	groups := map[string]*group{}
	for _, pr := range listProcs(ctx, true) {
		if q != "" && !matchQuery(q, pr.name, pr.cmdline) {
			continue
		}
		g := groups[pr.name]
		if g == nil {
			desc := pr.cmdline
			if len(desc) > 160 {
				desc = desc[:160] + "…"
			}
			g = &group{c: Candidate{Kind: store.LocalKindAttach, Name: pr.name, PID: int(pr.pid), State: StateRunning,
				Description: desc, Match: &store.LocalMatchRule{Name: pr.name}, User: pr.user}, minPID: pr.pid}
			groups[pr.name] = g
		}
		if pr.pid < g.minPID { // the oldest process is usually the parent / main one
			g.minPID, g.c.PID = pr.pid, int(pr.pid)
			if desc := pr.cmdline; desc != "" {
				if len(desc) > 160 {
					desc = desc[:160] + "…"
				}
				g.c.Description = desc
			}
		}
		g.c.Procs++
		g.c.RSS += pr.rss
		for _, pt := range listen[pr.pid] {
			if !containsInt(g.c.Ports, pt) {
				g.c.Ports = append(g.c.Ports, pt)
			}
		}
	}
	list := make([]*group, 0, len(groups))
	for _, g := range groups {
		sort.Ints(g.c.Ports)
		g.hasPort = len(g.c.Ports) > 0
		list = append(list, g)
	}
	lq := strings.ToLower(q)
	nameRank := func(name string) int { // with a query: exact name, then name contains, then command line only
		n := strings.ToLower(name)
		switch {
		case n == lq:
			return 0
		case strings.Contains(n, lq):
			return 1
		}
		return 2
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if q != "" {
			if ra, rb := nameRank(a.c.Name), nameRank(b.c.Name); ra != rb {
				return ra < rb
			}
		}
		if q == "" && a.hasPort != b.hasPort {
			return a.hasPort
		}
		if q == "" && a.c.RSS != b.c.RSS {
			return a.c.RSS > b.c.RSS
		}
		return a.c.Name < b.c.Name
	})
	limit := 30
	if q == "" {
		limit = 80
	}
	for _, g := range list {
		if len(out) >= limit {
			break
		}
		out = append(out, g.c)
	}
	return out, nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (p *attachProvider) Status(ctx context.Context, svc *store.LocalService) (*Status, error) {
	roots, err := p.resolve(ctx, svc.Spec.Match)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		if st := p.sup.Status(svc.ID); st.State == StateStarting || st.State == StateFailed {
			return st, nil
		}
		return &Status{State: StateStopped, Detail: "未匹配到运行中的进程"}, nil
	}
	st := &Status{State: StateRunning, MainPID: roots[0], PIDs: roots}
	if pr, err := process.NewProcessWithContext(ctx, int32(roots[0])); err == nil {
		if ct, err := pr.CreateTimeWithContext(ctx); err == nil {
			st.Since = time.UnixMilli(ct)
		}
	}
	if len(roots) > 1 {
		st.SubState = strconv.Itoa(len(roots)) + " 个匹配进程"
	}
	return st, nil
}

// signalPIDs delivers sig to every pid, retrying with sudo when the process belongs to another user.
func signalPIDs(ctx context.Context, r Runner, pids []int, sig syscall.Signal) error {
	var firstErr error
	for _, pid := range pids {
		if pid <= 1 {
			continue
		}
		err := syscall.Kill(pid, sig)
		if errors.Is(err, syscall.EPERM) {
			_, err = r.Run(ctx, Cmd{Name: "kill", Args: []string{"-s", signalName(sig), strconv.Itoa(pid)}, Sudo: true})
		}
		if err != nil && !errors.Is(err, syscall.ESRCH) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGKILL:
		return "KILL"
	case syscall.SIGHUP:
		return "HUP"
	case syscall.SIGINT:
		return "INT"
	}
	return "TERM"
}

func (p *attachProvider) stop(ctx context.Context, svc *store.LocalService) error {
	if p.sup.running(svc.ID) != nil {
		return p.sup.Stop(ctx, svc.ID)
	}
	roots, err := p.resolve(ctx, svc.Spec.Match)
	if err != nil || len(roots) == 0 {
		return err
	}
	if err := signalPIDs(ctx, p.r, roots, syscall.SIGTERM); err != nil {
		return err
	}
	deadline := time.Now().Add(stopGracePeriod)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		left, _ := p.resolve(ctx, svc.Spec.Match)
		if len(left) == 0 {
			return nil
		}
	}
	left, _ := p.resolve(ctx, svc.Spec.Match)
	return signalPIDs(ctx, p.r, left, syscall.SIGKILL)
}

func (p *attachProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
	switch action {
	case "stop":
		return p.stop(ctx, svc)
	case "start", "restart":
		if action == "restart" {
			if err := p.stop(ctx, svc); err != nil {
				return err
			}
		}
		if strings.TrimSpace(svc.Spec.Command) == "" {
			return errors.New("绑定的进程未配置启动命令，只能停止；可在编辑服务中补充启动命令")
		}
		if roots, _ := p.resolve(ctx, svc.Spec.Match); len(roots) > 0 {
			return errors.New("匹配的进程已在运行中")
		}
		return p.sup.Start(svc)
	}
	return ErrUnsupported
}

func (p *attachProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
	var files []string
	if svc.Spec.LogPath != "" {
		files = append(files, expandHome(svc.Spec.LogPath))
	}
	if lp := p.sup.logPath(svc.ID); fileExists(lp) {
		files = append(files, lp)
	}
	if len(files) == 0 {
		return nil, errors.New("绑定的进程没有可追踪的日志：可在编辑服务中填写日志文件路径")
	}
	return tailFiles(ctx, p.r, files, follow, n, false)
}

func (p *attachProvider) ConfigFiles(context.Context, *store.LocalService) ([]string, error) {
	return nil, nil
}

func (p *attachProvider) LaunchSpec(_ context.Context, svc *store.LocalService) *launchSpec {
	return specLaunch(svc)
}
