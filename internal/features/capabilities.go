package features

// Host capabilities: which host-bound features work on the machine this Dashbord process runs on.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
// Capabilities are pure runtime state derived from the environment (DASHBORD_PROFILE,
// DASHBORD_ALLOW_EXEC) and from probing installed binaries / service managers. Nothing here is
// persisted in dashbord.db or app_settings, nothing emits to sync_outbox, and nothing is part of
// snapshots or full-device backups: each machine (desktop vs remote server) answers for itself.
//
// Capabilities are independent of feature switches (Registry.Gate, 409 module_disabled): a feature
// switch is the user's choice, a capability is what the host allows. Missing capabilities answer
// 403 {"error":"capability_unavailable"} and the web UI shows "在此主机不可用" without an enable button.

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"dashbord/internal/httpx"
)

// CapStatus is the availability of a capability on this host.
type CapStatus string

const (
	CapAvailable   CapStatus = "available"
	CapUnavailable CapStatus = "unavailable" // the host cannot do it (missing binary, wrong platform, wrong profile)
	CapRestricted  CapStatus = "restricted"  // the host could, but policy forbids it (server profile without DASHBORD_ALLOW_EXEC)
)

// CapExec is the shell-equivalent capability group: running commands, reading/writing arbitrary
// files and controlling services on this host.
const CapExec = "exec"

// Well-known capability IDs (shared with the web UI, see web/src/shell/features.tsx).
const (
	CapLocalServices  = "local.services"   // 本机服务 module (systemd / launchd / docker / processes / sudo config edits)
	CapProjectScripts = "projects.scripts" // project scripts, release & CI files written into local repos
	CapLocalBuild     = "deploy.build"     // local build & pack before deploying
	CapFileBrowser    = "deploy.fs"        // browse this host's filesystem, ~/.ssh keys, local artifacts
	CapCodeRunner     = "practice.run"     // compile & run practice code
	CapLocalTerminal  = "terminal.local"   // shell on this host (proxyd terminal)
	CapLocalInstall   = "connectors.install"
	CapPrivateNet     = "net.private"  // outbound requests to loopback / private / metadata addresses (HTTP debugger)
	CapLocalFrpc      = "frp.local"    // frpc running on this machine
	CapAutostart      = "autostart"    // install / remove this panel's own service unit
	CapToolBinaries   = "tools.binary" // configure & self-update helper binaries (yt-dlp, go) and plugin dev-link paths
)

// Capability is the runtime view of one capability.
type Capability struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Status CapStatus `json:"status"`
	Reason string    `json:"reason,omitempty"`
	Hint   string    `json:"hint,omitempty"`
	Exec   bool      `json:"exec,omitempty"` // part of the exec group
}

// Probe reports whether the host itself supports a capability (exec policy is applied separately).
// Return CapAvailable, or CapUnavailable with a reason.
type Probe func() (CapStatus, string)

type capDef struct {
	id, title string
	exec      bool
	probe     Probe
	hint      string
}

// ErrCapability is wrapped by Check errors.
var ErrCapability = errors.New("capability unavailable")

// CapabilityError carries the capability that blocked an operation.
type CapabilityError struct{ Cap Capability }

func (e *CapabilityError) Error() string {
	msg := e.Cap.Title + " 在此主机不可用"
	if e.Cap.Reason != "" {
		msg += "：" + e.Cap.Reason
	}
	return msg
}

func (e *CapabilityError) Unwrap() error { return ErrCapability }

// HTTPResponse is the 403 body WriteUnavailable sends; compiled modules write it without
// importing this package.
func (e *CapabilityError) HTTPResponse() (int, any) {
	return http.StatusForbidden, unavailableBody(e.Cap)
}

// Capabilities is the host capability registry.
type Capabilities struct {
	server    bool
	allowExec bool

	mu       sync.Mutex
	defs     map[string]*capDef
	order    []string
	cache    map[string]Capability
	cachedAt time.Time
}

const capCacheTTL = 30 * time.Second

// NewCapabilities builds the registry. server is the server profile; allowExec is DASHBORD_ALLOW_EXEC.
func NewCapabilities(server, allowExec bool) *Capabilities {
	c := &Capabilities{server: server, allowExec: allowExec, defs: map[string]*capDef{}}
	c.Register(CapExec, "高危执行能力", false, nil)
	return c
}

// Register declares a capability. exec marks it as part of the exec group (restricted in the server
// profile unless DASHBORD_ALLOW_EXEC is set). probe may be nil (always supported by the host).
func (c *Capabilities) Register(id, title string, exec bool, probe Probe) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.defs[id]; !ok {
		c.order = append(c.order, id)
	}
	c.defs[id] = &capDef{id: id, title: title, exec: exec, probe: probe}
	c.cache = nil
}

// SetHint attaches a "how to enable" hint to an unavailable capability.
func (c *Capabilities) SetHint(id, hint string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.defs[id]; d != nil {
		d.hint = hint
		c.cache = nil
	}
}

// ExecAllowed reports whether the exec group is open on this host.
func (c *Capabilities) ExecAllowed() bool {
	if c == nil {
		return true
	}
	return !c.server || c.allowExec
}

func (c *Capabilities) evaluate(d *capDef) Capability {
	out := Capability{ID: d.id, Title: d.title, Status: CapAvailable, Exec: d.exec || d.id == CapExec, Hint: d.hint}
	if (d.exec || d.id == CapExec) && !c.ExecAllowed() {
		out.Status = CapRestricted
		out.Reason = "服务器模式下默认关闭可在服务器上执行命令、读写文件的能力"
		out.Hint = "确有需要时，在服务器的服务环境中设置 DASHBORD_ALLOW_EXEC=1 并重启 Dashbord"
		return out
	}
	if d.probe != nil {
		if st, reason := d.probe(); st != "" && st != CapAvailable {
			out.Status = st
			out.Reason = reason
		}
	}
	return out
}

func (c *Capabilities) snapshot() map[string]Capability {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache != nil && time.Since(c.cachedAt) < capCacheTTL {
		return c.cache
	}
	m := make(map[string]Capability, len(c.defs))
	for _, id := range c.order {
		m[id] = c.evaluate(c.defs[id])
	}
	c.cache, c.cachedAt = m, time.Now()
	return m
}

// Get returns one capability. Unknown IDs are reported available (nothing registered to block them).
func (c *Capabilities) Get(id string) Capability {
	if c == nil {
		return Capability{ID: id, Status: CapAvailable}
	}
	if cp, ok := c.snapshot()[id]; ok {
		return cp
	}
	return Capability{ID: id, Title: id, Status: CapAvailable}
}

// Available reports whether capability id can be used now.
func (c *Capabilities) Available(id string) bool { return c.Get(id).Status == CapAvailable }

// Check returns a *CapabilityError when id is not available, for guards inside modules.
func (c *Capabilities) Check(id string) error {
	cp := c.Get(id)
	if cp.Status == CapAvailable {
		return nil
	}
	return &CapabilityError{Cap: cp}
}

// List returns every capability in registration order.
func (c *Capabilities) List() []Capability {
	if c == nil {
		return nil
	}
	snap := c.snapshot()
	c.mu.Lock()
	ids := append([]string(nil), c.order...)
	c.mu.Unlock()
	out := make([]Capability, 0, len(ids))
	for _, id := range ids {
		out = append(out, snap[id])
	}
	return out
}

// WriteUnavailable answers a request blocked by capability cp.
func WriteUnavailable(w http.ResponseWriter, cp Capability) {
	httpx.WriteJSON(w, http.StatusForbidden, unavailableBody(cp))
}

func unavailableBody(cp Capability) map[string]any {
	return map[string]any{
		"error":      (&CapabilityError{Cap: cp}).Error(),
		"code":       "capability_unavailable",
		"capability": cp.ID,
		"status":     cp.Status,
		"reason":     cp.Reason,
		"hint":       cp.Hint,
	}
}

// Require is middleware rejecting requests while capability id is unavailable.
func (c *Capabilities) Require(id string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cp := c.Get(id); cp.Status != CapAvailable {
				WriteUnavailable(w, cp)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// HandleList serves GET /api/capabilities.
func (c *Capabilities) HandleList(w http.ResponseWriter, _ *http.Request) {
	list := c.List()
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID == CapExec && list[j].ID != CapExec })
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"profile":      map[bool]string{true: "server", false: "desktop"}[c.server],
		"exec_allowed": c.ExecAllowed(),
		"capabilities": list,
	})
}

// String implements fmt.Stringer for logs.
func (cp Capability) String() string { return fmt.Sprintf("%s=%s", cp.ID, cp.Status) }
