package model

import (
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// FrpServerSyncEntityID returns the deterministic sync entity ID for an FrpServer so two devices
// managing or registering the same frps converge to the same sync entity without duplicate rows.
// Managed/adopted servers key by host_id; external servers key by normalized addr:bind_port.
func FrpServerSyncEntityID(v *FrpServer) string {
	if v == nil {
		return ""
	}
	if !v.External && !strings.HasPrefix(v.HostID, FrpExternalPrefix) && strings.TrimSpace(v.HostID) != "" {
		return wbstore.SyncDeterministicUUID5("frp-server-host", strings.TrimSpace(v.HostID))
	}
	return wbstore.SyncDeterministicUUID5("frp-server-ext", strings.ToLower(strings.TrimSpace(v.Addr)), strconv.Itoa(v.BindPort))
}

// FrpServer is an frps on a managed host: installed by Dashbord (Managed) or an existing one
// that was adopted (its process and config stay under the user's control).
type FrpServer struct {
	ID            string `json:"id"`
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name,omitempty"` // filled by ListFrpServers
	Addr          string `json:"addr"`                // address frpc dials (public IP or domain)
	BindPort      int    `json:"bind_port"`
	SubdomainHost string `json:"subdomain_host"`
	VhostHTTPPort int    `json:"vhost_http_port"`
	AllowPorts    string `json:"allow_ports"`
	DashboardPort int    `json:"dashboard_port"` // 0 = no web API (adopted servers only)
	DashboardAddr string `json:"dashboard_addr"` // address the API listens on, as seen from the host
	DashboardUser string `json:"dashboard_user"`
	Version       string `json:"version"`
	Managed       bool   `json:"managed"`     // false = adopted: Dashbord never rewrites its config
	ConfigPath    string `json:"config_path"` // config file on the host
	Service       string `json:"service"`     // systemd:<unit> | docker:<container> | process
	// Options holds the full install / settings form (JSON) of a managed server, for the settings dialog.
	Options   string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	// Decrypted secrets, never serialized.
	Token            string `json:"-"`
	DashboardPass    string `json:"-"`
	HasToken         bool   `json:"has_token"`
	SecretUnreadable bool   `json:"secret_unreadable,omitempty"`
	External         bool   `json:"external"` // derived: not on a managed host (known only from an imported frpc config)
}

// FrpExternalPrefix marks the host_id of a server that is not on a managed host.
const FrpExternalPrefix = "external:"

// NewExternalFrpHostID returns a unique host_id for an external server record.
func NewExternalFrpHostID() string { return FrpExternalPrefix + uuid.NewString() }

// FrpClient is an frpc managed by Dashbord, on a managed host or (HostID == "") on this machine.
//
// Multi-device sync policy (AGENTS.md §1.1-3 — explicitly excluded):
// frp_clients and frp_proxies are strictly excluded from multi-device sync because syncing client
// tunnel definitions across devices causes remote port, subdomain, and frpc user-prefix collisions
// on shared frps servers. Cross-device port/subdomain collision avoidance uses live frps API state.
type FrpClient struct {
	ID        string `json:"id"`
	ServerID  string `json:"server_id"`
	HostID    string `json:"host_id"` // "" = local
	HostName  string `json:"host_name,omitempty"`
	Name      string `json:"name"` // frp "user", prefixes proxy names on the server
	AdminPort int    `json:"admin_port"`
	AdminUser string `json:"admin_user"`
	Version   string `json:"version"`
	// BinPath is an frpc already installed on this machine that Dashbord runs instead of
	// downloading its own ("" = Dashbord's copy). Local clients only.
	BinPath string `json:"bin_path"`
	// Extra is TOML kept verbatim from an imported config, appended to the generated frpc.toml.
	Extra string `json:"extra"`
	// Options holds the client form settings (JSON: transport, log, loginFailExit).
	Options          string    `json:"-"`
	InstanceKey      string    `json:"instance_key,omitempty"` // "" for primary/legacy client; non-empty isolates extra clients on the same machine
	CreatedAt        time.Time `json:"created_at"`
	AdminPass        string    `json:"-"`
	ProxyURL         string    `json:"-"` // proxy frpc dials the server through (may hold a password)
	SecretUnreadable bool      `json:"secret_unreadable,omitempty"`
}

// IsLocal reports whether the client runs on the panel's own machine.
func (c *FrpClient) IsLocal() bool { return c.HostID == "" }

// FrpProxy is one tunnel of a client.
// Explicitly excluded from multi-device sync alongside FrpClient (see FrpClient comment).
type FrpProxy struct {
	ID         string    `json:"id"`
	ClientID   string    `json:"client_id"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	LocalIP    string    `json:"local_ip"`
	LocalPort  int       `json:"local_port"`
	RemotePort int       `json:"remote_port"`
	Subdomain  string    `json:"subdomain"`
	Enabled    bool      `json:"enabled"`
	Options    string    `json:"options_json,omitempty"` // JSON: custom_domains, locations, http_user, transport encryption/compression/bandwidth, healthCheck
	FallbackTo string    `json:"fallback_to,omitempty"`  // visitor xtcp -> stcp fallback visitor name
	CreatedAt  time.Time `json:"created_at"`

	// P2P (stcp / xtcp / sudp): the provider side shares SecretKey with its visitors.
	SecretKey        string `json:"secret_key,omitempty"`
	HTTPPass         string `json:"-"`
	HasHTTPPass      bool   `json:"has_http_pass,omitempty"`
	SecretUnreadable bool   `json:"secret_unreadable,omitempty"`
	// Visitor side (Type "visitor"): TargetID is the stcp / xtcp / sudp tunnel it opens, BindPort the
	// local port on the visitor's machine (LocalIP is the bind address).
	TargetID string `json:"target_id,omitempty"`
	BindPort int    `json:"bind_port,omitempty"`
}
