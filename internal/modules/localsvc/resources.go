package localsvc

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// collector reads process / host metrics. It keeps gopsutil Process handles between samples so that
// CPU percentages are computed over the sampling interval instead of the whole process lifetime.
type collector struct {
	mu    sync.Mutex
	procs map[int32]*cachedProc

	listenMu   sync.Mutex
	listenAt   time.Time
	listenPort map[int32][]int

	memTotal uint64

	hostMetaOnce sync.Once
	hostMeta     struct {
		hostname string
		os       string
		platform string
		kernel   string
	}

	// Overridable in tests for the macOS cross-user ps fallback.
	goos  string
	euid  uint32
	runPS func(ctx context.Context, args ...string) ([]byte, error)
}

type cachedProc struct {
	p        *process.Process
	created  int64
	lastSeen time.Time

	mu sync.Mutex // gopsutil Process getters mutate internal caches: hold mu around every use of p
}

func (cp *cachedProc) percent(ctx context.Context) float64 {
	v, _ := cp.p.PercentWithContext(ctx, 0)
	return v
}

func newCollector() *collector {
	c := &collector{
		procs: map[int32]*cachedProc{},
		goos:  runtime.GOOS,
		euid:  uint32(os.Geteuid()),
		runPS: execPS,
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		c.memTotal = vm.Total
	}
	return c
}

func execPS(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ps", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.Output()
}

func (c *collector) proc(ctx context.Context, pid int32) *cachedProc {
	c.mu.Lock()
	defer c.mu.Unlock()
	created := int64(0)
	if cp, ok := c.procs[pid]; ok {
		cp.mu.Lock()
		created, _ = cp.p.CreateTimeWithContext(ctx)
		cp.mu.Unlock()
		if created == cp.created {
			cp.lastSeen = time.Now()
			return cp
		}
	}
	p, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		delete(c.procs, pid)
		return nil
	}
	created, _ = p.CreateTimeWithContext(ctx)
	cp := &cachedProc{p: p, created: created, lastSeen: time.Now()}
	cp.percent(ctx) // prime the CPU counter (cp not shared yet)
	c.procs[pid] = cp
	return cp
}

// prune drops handles of processes not looked at recently.
func (c *collector) prune(maxAge time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for pid, cp := range c.procs {
		if time.Since(cp.lastSeen) > maxAge {
			delete(c.procs, pid)
		}
	}
}

// procTable maps every pid to its parent, to expand a service's root pids into its full process tree.
type procTable struct {
	parent   map[int32]int32
	children map[int32][]int32
}

func (c *collector) table(ctx context.Context) *procTable {
	t := &procTable{parent: map[int32]int32{}, children: map[int32][]int32{}}
	pids, err := process.PidsWithContext(ctx)
	if err != nil {
		return t
	}
	for _, pid := range pids {
		pp, err := ppidOf(ctx, pid)
		if err != nil {
			continue
		}
		t.parent[pid] = pp
		t.children[pp] = append(t.children[pp], pid)
	}
	return t
}

func ppidOf(ctx context.Context, pid int32) (int32, error) {
	p := &process.Process{Pid: pid}
	return p.PpidWithContext(ctx)
}

func (t *procTable) alive(pid int32) bool {
	_, ok := t.parent[pid]
	return ok
}

// expand returns roots plus all their descendants (deduplicated, sorted).
func (t *procTable) expand(roots []int) []int32 {
	seen := map[int32]bool{}
	queue := make([]int32, 0, len(roots))
	for _, r := range roots {
		if r > 0 {
			queue = append(queue, int32(r))
		}
	}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		if _, ok := t.parent[pid]; !ok && len(t.parent) > 0 {
			continue // process is gone
		}
		seen[pid] = true
		queue = append(queue, t.children[pid]...)
	}
	out := make([]int32, 0, len(seen))
	for pid := range seen {
		out = append(out, pid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// listeners maps pid -> listening TCP ports. Cached for a few seconds since it is comparatively expensive
// (on macOS gopsutil shells out to lsof).
func (c *collector) listeners(ctx context.Context) map[int32][]int {
	c.listenMu.Lock()
	defer c.listenMu.Unlock()
	ttl := 4 * time.Second
	if runtime.GOOS == "darwin" {
		ttl = 15 * time.Second
	}
	if c.listenPort != nil && time.Since(c.listenAt) < ttl {
		return c.listenPort
	}
	out := map[int32][]int{}
	conns, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err == nil {
		seen := map[[2]int]bool{}
		for _, cn := range conns {
			if cn.Status != "LISTEN" || cn.Pid == 0 {
				continue
			}
			k := [2]int{int(cn.Pid), int(cn.Laddr.Port)}
			if seen[k] {
				continue
			}
			seen[k] = true
			out[cn.Pid] = append(out[cn.Pid], int(cn.Laddr.Port))
		}
		for pid := range out {
			sort.Ints(out[pid])
		}
	}
	c.listenPort = out
	c.listenAt = time.Now()
	return out
}

// psStat holds per-process fields fetched from macOS /bin/ps when gopsutil's proc_pidinfo /
// KERN_PROCARGS2 calls are denied on another user's (e.g. root) process.
type psStat struct {
	cpu     float64
	rss     uint64
	threads int32
	cmdline string
}

func (c *collector) isOtherUserDarwin(ctx context.Context, p *process.Process) bool {
	if c.goos != "darwin" || c.euid == 0 {
		return false
	}
	uids, err := p.UidsWithContext(ctx)
	return err == nil && len(uids) > 0 && uids[0] != c.euid
}

func (c *collector) darwinPSStats(ctx context.Context, pids []int32) map[int32]psStat {
	if len(pids) == 0 || c.runPS == nil {
		return nil
	}
	parts := make([]string, len(pids))
	want := make(map[int32]bool, len(pids))
	for i, pid := range pids {
		parts[i] = strconv.FormatInt(int64(pid), 10)
		want[pid] = true
	}
	csv := strings.Join(parts, ",")
	b, err := c.runPS(ctx, "-ww", "-p", csv, "-o", "pid=,pcpu=,rss=,args=")
	if err != nil && len(b) == 0 {
		return nil
	}
	stats := parseDarwinPS(b)
	if tb, terr := c.runPS(ctx, "-M", "-p", csv, "-o", "pid="); len(tb) > 0 || terr == nil {
		for pid, n := range parseDarwinPSThreads(tb, want) {
			st := stats[pid]
			st.threads = n
			stats[pid] = st
		}
	}
	return stats
}

func cutField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, "", true
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}

// parseDarwinPS parses lines of `ps -ww -p <pids> -o pid=,pcpu=,rss=,args=`.
func parseDarwinPS(b []byte) map[int32]psStat {
	out := map[int32]psStat{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		pidStr, rest, ok := cutField(line)
		if !ok {
			continue
		}
		cpuStr, rest, ok := cutField(rest)
		if !ok {
			continue
		}
		rssStr, rest, ok := cutField(rest)
		if !ok {
			continue
		}
		pid, err := strconv.ParseInt(pidStr, 10, 32)
		if err != nil || pid <= 0 {
			continue
		}
		cpuVal, _ := strconv.ParseFloat(cpuStr, 64)
		rssKiB, _ := strconv.ParseUint(rssStr, 10, 64)
		cmd := strings.TrimSpace(rest)
		if cmd == "<defunct>" {
			cmd = ""
		}
		out[int32(pid)] = psStat{cpu: cpuVal, rss: rssKiB * 1024, cmdline: cmd}
	}
	return out
}

// parseDarwinPSThreads counts thread rows per PID from `ps -M -p <pids> -o pid=`.
// macOS `ps -M` prints its default thread columns followed by the requested pid column at the end.
func parseDarwinPSThreads(b []byte, want map[int32]bool) map[int32]int32 {
	out := map[int32]int32{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		pid, err := strconv.ParseInt(fields[len(fields)-1], 10, 32)
		if err != nil || pid <= 0 || !want[int32(pid)] {
			continue
		}
		out[int32(pid)]++
	}
	return out
}

// usage aggregates CPU / memory / ports across pids.
func (c *collector) usage(ctx context.Context, pids []int32) Usage {
	u := Usage{Ports: []int{}}
	if len(pids) == 0 {
		return u
	}
	lis := c.listeners(ctx)
	portSet := map[int]bool{}
	var needPS []int32
	for _, pid := range pids {
		cp := c.proc(ctx, pid)
		if cp == nil {
			continue
		}
		p := cp.p
		cp.mu.Lock()
		u.Procs++
		cpuPct := cp.percent(ctx)
		var rss uint64
		if mi, err := p.MemoryInfoWithContext(ctx); err == nil && mi != nil {
			rss = mi.RSS
		}
		threads, _ := p.NumThreadsWithContext(ctx)
		otherUser := rss == 0 && threads == 0 && c.isOtherUserDarwin(ctx, p)
		cp.mu.Unlock()
		if otherUser {
			needPS = append(needPS, pid)
		} else {
			u.CPU += cpuPct
			u.RSS += rss
			u.Threads += threads
		}
		for _, port := range lis[pid] {
			portSet[port] = true
		}
	}
	if len(needPS) > 0 {
		for _, st := range c.darwinPSStats(ctx, needPS) {
			u.CPU += st.cpu
			u.RSS += st.rss
			u.Threads += st.threads
		}
	}
	for port := range portSet {
		u.Ports = append(u.Ports, port)
	}
	sort.Ints(u.Ports)
	if c.memTotal > 0 {
		u.MemPct = float64(u.RSS) / float64(c.memTotal) * 100
	}
	return u
}

func (c *collector) procInfos(ctx context.Context, pids []int32, t *procTable) []ProcInfo {
	lis := c.listeners(ctx)
	inSet := map[int32]bool{}
	for _, pid := range pids {
		inSet[pid] = true
	}
	out := make([]ProcInfo, 0, len(pids))
	var needPS []int32
	psIdx := map[int32]int{}
	for _, pid := range pids {
		cp := c.proc(ctx, pid)
		if cp == nil {
			continue
		}
		p := cp.p
		cp.mu.Lock()
		info := ProcInfo{PID: pid, Ports: lis[pid]}
		if info.Ports == nil {
			info.Ports = []int{}
		}
		info.PPID = t.parent[pid]
		info.Name, _ = p.NameWithContext(ctx)
		info.Cmdline, _ = p.CmdlineWithContext(ctx)
		info.User, _ = p.UsernameWithContext(ctx)
		if st, err := p.StatusWithContext(ctx); err == nil && len(st) > 0 {
			info.Status = st[0]
		}
		info.CPU = cp.percent(ctx)
		if mi, err := p.MemoryInfoWithContext(ctx); err == nil && mi != nil {
			info.RSS = mi.RSS
		}
		info.Threads, _ = p.NumThreadsWithContext(ctx)
		info.FDs, _ = p.NumFDsWithContext(ctx)
		if ct, err := p.CreateTimeWithContext(ctx); err == nil {
			info.Started = time.UnixMilli(ct)
		}
		otherUser := (info.RSS == 0 && info.Threads == 0 || info.Cmdline == "") && c.isOtherUserDarwin(ctx, p)
		cp.mu.Unlock()
		for _, ch := range t.children[pid] {
			if inSet[ch] {
				info.Children = append(info.Children, ch)
			}
		}
		if otherUser {
			needPS = append(needPS, pid)
			psIdx[pid] = len(out)
		}
		out = append(out, info)
	}
	if len(needPS) > 0 {
		for pid, st := range c.darwinPSStats(ctx, needPS) {
			idx, ok := psIdx[pid]
			if !ok {
				continue
			}
			if out[idx].RSS == 0 && out[idx].Threads == 0 {
				out[idx].CPU = st.cpu
				out[idx].RSS = st.rss
				out[idx].Threads = st.threads
			}
			if out[idx].Cmdline == "" && st.cmdline != "" {
				out[idx].Cmdline = st.cmdline
			}
		}
	}
	return out
}

func (c *collector) staticHostMeta(ctx context.Context) (hostname, osName, platform, kernel string) {
	c.hostMetaOnce.Do(func() {
		c.hostMeta.os = runtime.GOOS
		c.hostMeta.hostname, _ = os.Hostname()
		// Avoid host.InfoWithContext on every sample: on macOS it forks sw_vers and ioreg and
		// enumerates all PIDs just to compute fields that never change during a process lifetime.
		if p, _, ver, err := host.PlatformInformationWithContext(ctx); err == nil {
			c.hostMeta.platform = strings.TrimSpace(p + " " + ver)
		}
		if k, err := host.KernelVersionWithContext(ctx); err == nil {
			c.hostMeta.kernel = k
		}
	})
	return c.hostMeta.hostname, c.hostMeta.os, c.hostMeta.platform, c.hostMeta.kernel
}

func (c *collector) hostInfo(ctx context.Context) HostInfo {
	hi := HostInfo{Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), SampledAt: time.Now()}
	hi.Hostname, hi.OS, hi.Platform, hi.Kernel = c.staticHostMeta(ctx)
	if up, err := host.UptimeWithContext(ctx); err == nil {
		hi.Uptime = up
	}
	if v, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(v) > 0 {
		hi.CPU = v[0]
	}
	if l, err := load.AvgWithContext(ctx); err == nil {
		hi.Load1, hi.Load5, hi.Load15 = l.Load1, l.Load5, l.Load15
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		hi.MemTotal, hi.MemUsed, hi.MemPct = vm.Total, vm.Used, vm.UsedPercent
	}
	root := "/"
	if runtime.GOOS == "darwin" {
		root = "/System/Volumes/Data"
		if _, err := os.Stat(root); err != nil {
			root = "/"
		}
	}
	if du, err := disk.UsageWithContext(ctx, root); err == nil {
		hi.DiskTotal, hi.DiskUsed, hi.DiskPct = du.Total, du.Used, du.UsedPercent
	}
	return hi
}
