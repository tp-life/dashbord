package localsvc

import (
	"context"
	"os"
	"runtime"
	"sort"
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
	c := &collector{procs: map[int32]*cachedProc{}}
	if vm, err := mem.VirtualMemory(); err == nil {
		c.memTotal = vm.Total
	}
	return c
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

// usage aggregates CPU / memory / ports across pids.
func (c *collector) usage(ctx context.Context, pids []int32) Usage {
	u := Usage{Ports: []int{}}
	if len(pids) == 0 {
		return u
	}
	lis := c.listeners(ctx)
	portSet := map[int]bool{}
	for _, pid := range pids {
		cp := c.proc(ctx, pid)
		if cp == nil {
			continue
		}
		p := cp.p
		cp.mu.Lock()
		u.Procs++
		u.CPU += cp.percent(ctx)
		if mi, err := p.MemoryInfoWithContext(ctx); err == nil && mi != nil {
			u.RSS += mi.RSS
		}
		if n, err := p.NumThreadsWithContext(ctx); err == nil {
			u.Threads += n
		}
		cp.mu.Unlock()
		for _, port := range lis[pid] {
			portSet[port] = true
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
		cp.mu.Unlock()
		for _, ch := range t.children[pid] {
			if inSet[ch] {
				info.Children = append(info.Children, ch)
			}
		}
		out = append(out, info)
	}
	return out
}

func (c *collector) hostInfo(ctx context.Context) HostInfo {
	hi := HostInfo{Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), SampledAt: time.Now()}
	if h, err := host.InfoWithContext(ctx); err == nil {
		hi.Hostname, hi.OS, hi.Uptime = h.Hostname, h.OS, h.Uptime
		hi.Platform = strings.TrimSpace(h.Platform + " " + h.PlatformVersion)
		hi.Kernel = h.KernelVersion
	} else {
		hi.Hostname, _ = os.Hostname()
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
