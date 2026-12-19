package store

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// LocalHostID is the reserved virtual host identifier representing the machine running this Dashbord
// instance. It is synthesized in memory and never stored in the synced `hosts` table (AGENTS.md §1).
const LocalHostID = "__local__"

// IsLocalHostID reports whether id refers to the built-in local deployment target.
func IsLocalHostID(id string) bool {
	return trimSpace(id) == LocalHostID
}

// ExpandLocalPath expands a leading "~" or "~/" against the current user's home directory.
func ExpandLocalPath(p string) string {
	p = trimSpace(p)
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// DefaultLocalAppDir returns the default rootless directory (~/.dashbord/apps/<slug>) for local deployments.
func DefaultLocalAppDir(slug, instSlug string) string {
	base := "~/.dashbord/apps/" + slug
	if instSlug != "" {
		base += "-" + instSlug
	}
	return base
}

type InstalledTools struct {
	Caddy  bool `json:"caddy"`
	Docker bool `json:"docker"`
	Node   bool `json:"node"`
	Python bool `json:"python"`
	UV     bool `json:"uv"`
	Rsync  bool `json:"rsync"`
	Nginx  bool `json:"nginx"`
	// Tailscale is true when the tailscale CLI is installed.
	Tailscale bool `json:"tailscale"`
}

// ComponentStatus describes the probed install/runtime state of an optional host component.
type ComponentStatus struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Managed   bool   `json:"managed,omitempty"` // installed/managed by Dashbord
	Version   string `json:"version,omitempty"`
	Summary   string `json:"summary,omitempty"` // e.g. listen port, unit name, or tailnet IP
}

// HostComponents holds the probed state of manageable infrastructure components on a host.
type HostComponents struct {
	Tailscale ComponentStatus `json:"tailscale"`
	Headscale ComponentStatus `json:"headscale"`
	Frps      ComponentStatus `json:"frps"`
	Frpc      ComponentStatus `json:"frpc"`
	ProxyNode ComponentStatus `json:"proxynode"` // Xray VLESS+Reality (/usr/local/etc/xray/config.json)
}

type Host struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	GroupName         string         `json:"group_name"`
	Host              string         `json:"host"`
	Port              int            `json:"port"`
	Username          string         `json:"username"`
	AuthType          string         `json:"auth_type"` // password | key_file | key_content | managed_key
	KeyPath           string         `json:"key_path"`
	SSHKeyID          string         `json:"ssh_key_id"`
	SSHKeyName        string         `json:"ssh_key_name,omitempty"`
	LocalKeyPath      string         `json:"local_key_path,omitempty"`   // machine-local override for key_file (never synced)
	KeyFileMissing    bool           `json:"key_file_missing,omitempty"` // gentle UI warning when key_file doesn't exist on this machine
	UseSSHPassForSudo bool           `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string         `json:"jump_host_id"`
	JumpHostName      string         `json:"jump_host_name,omitempty"`
	ViaProxy          bool           `json:"via_proxy"` // first SSH hop goes through proxyd's SOCKS5 port
	HostKeyFP         string         `json:"host_key_fp"`
	HasPassword       bool           `json:"has_password"`
	HasKeyContent     bool           `json:"has_key_content"`
	HasSudoPassword   bool           `json:"has_sudo_password"`
	OSInfo            string         `json:"os_info"`
	OSFamily          string         `json:"os_family"` // debian | rhel | arch | suse | alpine | linux | darwin ("" = not probed yet)
	Arch              string         `json:"arch"`      // amd64 | arm64
	LastBootTime      string         `json:"last_boot_time"`
	PreviousBootTime  string         `json:"previous_boot_time"`
	RebootedRecently  bool           `json:"rebooted_recently"`
	UptimeText        string         `json:"uptime_text"`
	CPUUsage          float64        `json:"cpu_usage"`
	MemUsage          float64        `json:"mem_usage"`
	DiskUsage         float64        `json:"disk_usage"`
	InstalledTools    InstalledTools `json:"installed_tools"`
	Components        HostComponents `json:"components"`
	TailscaleIPs      []string       `json:"tailscale_ips"` // the host's own tailnet addresses, from the last probe
	Status            string         `json:"status"`        // online | offline | unknown
	LastError         string         `json:"last_error"`
	LastCheckedAt     *time.Time     `json:"last_checked_at"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`

	// Decrypted secrets & resolved SSH bastion hops (never serialized to JSON)
	Password             string                `json:"-"`
	KeyContent           string                `json:"-"`
	ManagedKeyPassphrase string                `json:"-"`
	SudoPassword         string                `json:"-"`
	JumpChain            []*Host               `json:"-"`
	SaveHostKeyFP        func(fp string) error `json:"-"`
}

// EffectiveSudoPassword returns the sudo password to use for privilege elevation.
func (h *Host) EffectiveSudoPassword() string {
	if h.SudoPassword != "" {
		return h.SudoPassword
	}
	if h.UseSSHPassForSudo && h.AuthType == "password" {
		return h.Password
	}
	return ""
}

type HostInput struct {
	Name         string `json:"name"`
	GroupName    string `json:"group_name"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	AuthType     string `json:"auth_type"`
	Password     string `json:"password"`
	KeyPath      string `json:"key_path"`
	SSHKeyID     string `json:"ssh_key_id"`
	LocalKeyPath string `json:"local_key_path"`
	KeyContent   string `json:"key_content"`
	SudoPassword string `json:"sudo_password"`
	// ClearPassword / ClearSudoPassword remove a saved secret (an empty field keeps it).
	ClearPassword     bool   `json:"clear_password,omitempty"`
	ClearSudoPassword bool   `json:"clear_sudo_password,omitempty"`
	UseSSHPassForSudo bool   `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string `json:"jump_host_id"`
	ViaProxy          bool   `json:"via_proxy"`
}

type DockerConfig struct {
	DeployMode    string   `json:"deploy_mode"`    // image | dockerfile | compose
	Image         string   `json:"image"`          // Registry image (image mode) or custom tag
	Dockerfile    string   `json:"dockerfile"`     // Relative path to Dockerfile (default: "Dockerfile")
	ComposeFile   string   `json:"compose_file"`   // Relative path to compose file (default: "docker-compose.yml")
	ContainerName string   `json:"container_name"` // Defaults to ServiceName
	Ports         []string `json:"ports"`          // e.g. ["127.0.0.1:8080:8080"]
	Volumes       []string `json:"volumes"`        // e.g. ["./data:/app/data"]
	Network       string   `json:"network"`        // e.g. "", "host", "bridge", or custom network
	RestartPolicy string   `json:"restart_policy"` // unless-stopped | always | on-failure | no
	Command       string   `json:"command"`        // Optional container command override
	ExtraArgs     string   `json:"extra_args"`     // Optional extra docker run flags
	PullAlways    bool     `json:"pull_always"`    // Pull latest base/image before start
	BuildArgs     []EnvVar `json:"build_args"`     // Optional --build-arg KEY=VAL
}

type ArtifactMapping struct {
	Source     string `json:"source"`     // Relative to project local_dir OR absolute cross-folder path
	Target     string `json:"target"`     // Relative destination inside remote release dir (e.g. "server", ".", "public")
	Executable bool   `json:"executable"` // chmod +x on file
}

const (
	SharedModeSeedOnce        = "seed_once"        // Upload on first deploy to shared/<path>, skip packing & preserve remote thereafter
	SharedModeProtectedConfig = "protected_config" // Upload on first deploy to shared/<path>, keep remote by default, opt-in overwrite on deploy
)

type SharedPathRule struct {
	Path string `json:"path"` // Relative path inside release dir, e.g. "uploads", "data/app.db", "config.yaml"
	Mode string `json:"mode"` // seed_once | protected_config
}

type Project struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"` // binary | frontend | script | docker | legacy
	Description         string            `json:"description"`
	LocalDir            string            `json:"local_dir"`
	BuildCommand        string            `json:"build_command"`
	ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string          `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule  `json:"shared_paths"`
	DefaultRemoteDir    string            `json:"default_remote_dir"`
	DefaultExecStart    string            `json:"default_exec_start"`
	PostExtractCmd      string            `json:"post_extract_cmd"`
	KeepReleases        int               `json:"keep_releases"`
	DefaultEnvVars      []EnvVar          `json:"default_env_vars"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`

	// Project-hub metadata (项目 module). The deploy module's full-replace UpdateProject leaves
	// these alone; they are written through UpdateProjectMeta / SetProjectGit.
	Kind          string        `json:"kind"` // deploy | code (code: managed as a repository only, no deploy config yet)
	RepoRemote    string        `json:"repo_remote"`
	GithubRepo    string        `json:"github_repo"` // owner/name
	DefaultBranch string        `json:"default_branch"`
	GitAccountID  string        `json:"git_account_id"`
	Tags          []string      `json:"tags"`
	NoteID        string        `json:"note_id"`
	Archived      bool          `json:"archived"`
	Pinned        bool          `json:"pinned"`
	Links         []ProjectLink `json:"links"`
	Git           *GitSnapshot  `json:"git,omitempty"`
}

// ProjectLink is a quick-access external link attached to a project (docs, staging, prototype, monitor, etc.).
type ProjectLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Artifact struct {
	ID         string            `json:"id"`
	ProjectID  string            `json:"project_id"`
	Version    string            `json:"version"`
	Arch       string            `json:"arch"`
	SourceType string            `json:"source_type"` // build | upload
	FilePath   string            `json:"file_path"`
	SizeBytes  int64             `json:"size_bytes"`
	SHA256     string            `json:"sha256"`
	Manifest   map[string]string `json:"manifest"`
	GitCommit  string            `json:"git_commit"`
	Notes      string            `json:"notes"`
	Pinned     bool              `json:"pinned"`
	CreatedAt  time.Time         `json:"created_at"`
}

type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type ConfigFile struct {
	Path    string `json:"path"` // Relative to remote current dir (stored in shared/<path>)
	Content string `json:"content"`
}

type CaddyUpstream struct {
	Path        string `json:"path"`         // e.g. "/api/*"
	Target      string `json:"target"`       // e.g. "127.0.0.1:8080"
	StripPrefix bool   `json:"strip_prefix"` // use handle_path instead of handle
	WebSocket   bool   `json:"websocket"`    // flush_interval -1 for unbuffered streaming (WebSocket works natively)
}

type CaddyHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type CaddyConfig struct {
	Mode            string          `json:"mode"`                    // domain | domain_http | domain_custom_https | port | internal_tls
	ListenAddr      string          `json:"listen_addr"`             // e.g. "coin.tping.life", "coin.tping.life:8443", ":8090"
	EnableGzip      *bool           `json:"enable_gzip"`             // defaults to true when nil
	ServeStatic     bool            `json:"serve_static"`            // Serve static files from current/ (or StaticRoot)
	StaticRoot      string          `json:"static_root,omitempty"`   // Optional custom filesystem directory overriding <remote_dir>/current
	StaticSub       string          `json:"static_sub"`              // Optional subfolder inside current/
	StaticPrefix    string          `json:"static_prefix,omitempty"` // Optional URL mount prefix (e.g. "/" or "/admin")
	SPAFallback     bool            `json:"spa_fallback"`            // try_files {path} /index.html
	BrowseFiles     bool            `json:"browse_files"`            // file_server browse
	Upstreams       []CaddyUpstream `json:"upstreams"`
	MaxBodySize     string          `json:"max_body_size"`     // e.g. "50MB", "100MB"
	EnableCORS      bool            `json:"enable_cors"`       // add standard CORS response headers
	EnableAccessLog bool            `json:"enable_access_log"` // write /var/log/caddy/<slug>.access.log
	BasicAuthUser   string          `json:"basic_auth_user"`   // optional HTTP Basic Auth username
	BasicAuthPass   string          `json:"basic_auth_pass"`   // plaintext or $2a$ bcrypt hash
	CustomHeaders   []CaddyHeader   `json:"custom_headers"`
	ExtraDirectives string          `json:"extra_directives"` // extra Caddyfile lines appended inside site block
	UseRaw          bool            `json:"use_raw"`
	RawSnippet      string          `json:"raw_snippet"`
}

type Deployment struct {
	ID                 string           `json:"id"`
	ProjectID          string           `json:"project_id"`
	HostID             string           `json:"host_id"`
	InstanceName       string           `json:"instance_name"`
	ProjectName        string           `json:"project_name,omitempty"`
	ProjectSlug        string           `json:"project_slug,omitempty"`
	ProjectServiceType string           `json:"project_service_type,omitempty"`
	HostName           string           `json:"host_name,omitempty"`
	HostAddress        string           `json:"host_address,omitempty"`
	HostStatus         string           `json:"host_status,omitempty"`
	HostRebooted       bool             `json:"host_rebooted,omitempty"`
	RemoteDir          string           `json:"remote_dir"`
	ProcessMode        string           `json:"process_mode"` // process | systemd | static | docker | legacy
	ServiceName        string           `json:"service_name"`
	ExecStart          string           `json:"exec_start"`
	RunUser            string           `json:"run_user"`
	AutoStart          bool             `json:"auto_start"`
	EnvVars            []EnvVar         `json:"env_vars"`
	ConfigFiles        []ConfigFile     `json:"config_files"`
	SharedDirs         []string         `json:"shared_dirs"`
	SharedPaths        []SharedPathRule `json:"shared_paths"`
	DockerConfig       DockerConfig     `json:"docker_config"`
	LegacyCheckCmd     string           `json:"legacy_check_cmd"`
	LegacyStartCmd     string           `json:"legacy_start_cmd"`
	LegacyStopCmd      string           `json:"legacy_stop_cmd"`
	LegacyLogPath      string           `json:"legacy_log_path"`
	HealthCheckType    string           `json:"health_check_type"` // none | tcp | http
	HealthCheckTarget  string           `json:"health_check_target"`
	HealthCheckTimeout int              `json:"health_check_timeout"`
	CaddyEnabled       bool             `json:"caddy_enabled"`
	CaddyConfig        CaddyConfig      `json:"caddy_config"`
	LocalServiceID     string           `json:"local_service_id,omitempty"`
	CurrentRelease     string           `json:"current_release"`
	RuntimeStatus      string           `json:"runtime_status"` // running | stopped | failed | unknown
	LastStatusMsg      string           `json:"last_status_msg"`
	LastDeployedAt     *time.Time       `json:"last_deployed_at"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
}

func cleanRelativeSharedPath(raw string) (string, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.Trim(s, "/")
	if s == "" {
		return "", false
	}
	c := path.Clean(s)
	if c == "" || c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "/") {
		return "", false
	}
	if c == ".env" || c == ".manifest.json" {
		return "", false
	}
	for _, seg := range strings.Split(c, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return c, true
}

// GuessSharedPathMode infers whether relPath looks like a config file ("protected_config") or a seed
// directory/data file ("seed_once").
func GuessSharedPathMode(relPath string) string {
	base := strings.ToLower(path.Base(strings.TrimSpace(relPath)))
	ext := strings.ToLower(path.Ext(base))
	switch ext {
	case ".yaml", ".yml", ".toml", ".ini", ".conf", ".cfg", ".properties":
		return SharedModeProtectedConfig
	}
	if strings.HasPrefix(base, ".env.") || strings.Contains(base, "config") && (ext == ".json" || ext == ".js" || ext == ".cjs") || base == "appsettings.json" || base == "settings.json" {
		return SharedModeProtectedConfig
	}
	return SharedModeSeedOnce
}

// NormalizeSharedPaths cleans, deduplicates (last mode wins for duplicate path), and removes nested
// descendants whose ancestor path is already managed so symlinks never nest inside themselves.
func NormalizeSharedPaths(raw []SharedPathRule) []SharedPathRule {
	cleaned := make([]SharedPathRule, 0, len(raw))
	idxByPath := make(map[string]int, len(raw))
	for _, item := range raw {
		c, ok := cleanRelativeSharedPath(item.Path)
		if !ok {
			continue
		}
		mode := strings.ToLower(strings.TrimSpace(item.Mode))
		if mode != SharedModeProtectedConfig {
			mode = SharedModeSeedOnce
		}
		if idx, exists := idxByPath[c]; exists {
			cleaned[idx].Mode = mode
			continue
		}
		idxByPath[c] = len(cleaned)
		cleaned = append(cleaned, SharedPathRule{Path: c, Mode: mode})
	}
	out := make([]SharedPathRule, 0, len(cleaned))
	for _, cand := range cleaned {
		hasAncestor := false
		for _, other := range cleaned {
			if other.Path != cand.Path && strings.HasPrefix(cand.Path, other.Path+"/") {
				hasAncestor = true
				break
			}
		}
		if !hasAncestor {
			out = append(out, cand)
		}
	}
	return out
}

// EffectiveSharedPaths merges project-level default SharedPaths, legacy Deployment.SharedDirs, and
// instance-level Deployment.SharedPaths (instance overrides project on matching path).
func EffectiveSharedPaths(proj *Project, dep *Deployment) []SharedPathRule {
	combined := make([]SharedPathRule, 0)
	if proj != nil {
		combined = append(combined, proj.SharedPaths...)
	}
	if dep != nil {
		for _, d := range dep.SharedDirs {
			combined = append(combined, SharedPathRule{Path: d, Mode: SharedModeSeedOnce})
		}
		combined = append(combined, dep.SharedPaths...)
	}
	return NormalizeSharedPaths(combined)
}

// NormalizeSharedDirs cleans, deduplicates, and filters relative directory paths mounted under
// <remote_dir>/shared/<dir>. If both an ancestor (e.g. "storage") and a descendant ("storage/uploads")
// are provided, only the ancestor is kept so symlinks never nest inside themselves.
func NormalizeSharedDirs(raw []string) []string {
	cleaned := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		c, ok := cleanRelativeSharedPath(item)
		if !ok || seen[c] {
			continue
		}
		seen[c] = true
		cleaned = append(cleaned, c)
	}
	out := make([]string, 0, len(cleaned))
	for _, cand := range cleaned {
		hasAncestor := false
		for _, other := range cleaned {
			if other != cand && strings.HasPrefix(cand, other+"/") {
				hasAncestor = true
				break
			}
		}
		if !hasAncestor {
			out = append(out, cand)
		}
	}
	return out
}

// EffectiveRemoteDir returns the concrete deployment root path, expanding "~/" for local deployments
// while leaving remote host paths untouched.
func (d *Deployment) EffectiveRemoteDir() string {
	if d == nil {
		return ""
	}
	if IsLocalHostID(d.HostID) {
		return ExpandLocalPath(d.RemoteDir)
	}
	return d.RemoteDir
}

// CaddyKey returns the unique filename slug for /etc/caddy/conf.d/<key>.caddy.
// Keeps backward compatibility (<project_slug>) when InstanceName is empty.
func (d *Deployment) CaddyKey() string {
	base := d.ProjectSlug
	if base == "" {
		base = d.ServiceName
	}
	if base == "" {
		base = "app"
	}
	inst := sanitizeIdentifier(d.InstanceName)
	if inst == "" {
		return base
	}
	return base + "-" + inst
}

// EffectiveContainerName returns the Docker container/compose project name for this deployment.
func (d *Deployment) EffectiveContainerName() string {
	if c := sanitizeIdentifier(d.DockerConfig.ContainerName); c != "" {
		return c
	}
	if s := sanitizeIdentifier(d.ServiceName); s != "" {
		return s
	}
	return "dashbord-" + d.CaddyKey()
}

// MergeEnvVars merges service-level defaults with per-instance overrides (instance wins on duplicate key).
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	out := make([]EnvVar, 0, len(defaults)+len(overrides))
	idxByKey := make(map[string]int, len(defaults)+len(overrides))
	add := func(list []EnvVar) {
		for _, kv := range list {
			k := trimSpace(kv.Key)
			if k == "" {
				continue
			}
			if idx, ok := idxByKey[k]; ok {
				out[idx].Value = kv.Value
			} else {
				idxByKey[k] = len(out)
				out = append(out, EnvVar{Key: k, Value: kv.Value})
			}
		}
	}
	add(defaults)
	add(overrides)
	return out
}

func trimSpace(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// SanitizeIdentifier normalizes an instance name or label into a lowercase slug identifier.
func SanitizeIdentifier(s string) string { return sanitizeIdentifier(s) }

func sanitizeIdentifier(s string) string {
	s = trimSpace(s)
	if s == "" {
		return ""
	}
	buf := make([]byte, 0, len(s))
	lastDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c = c + ('a' - 'A')
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			buf = append(buf, c)
			lastDash = false
		} else if !lastDash && len(buf) > 0 {
			buf = append(buf, '-')
			lastDash = true
		}
	}
	for len(buf) > 0 && buf[len(buf)-1] == '-' {
		buf = buf[:len(buf)-1]
	}
	return string(buf)
}

type Release struct {
	ID           string     `json:"id"`
	DeploymentID string     `json:"deployment_id"`
	ArtifactID   string     `json:"artifact_id"`
	Version      string     `json:"version"`
	Action       string     `json:"action"` // deploy | rollback | config_sync
	Status       string     `json:"status"` // running | success | failed
	LogOutput    string     `json:"log_output"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

type InitScript struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Category         string    `json:"category"` // builtin | custom
	Script           string    `json:"script"`
	Platforms        string    `json:"platforms"`           // comma list of OS families (linux | debian | rhel | darwin ...); "" = any
	PinnedToHostMenu bool      `json:"pinned_to_host_menu"` // show in host row quick menu
	ExecMode         string    `json:"exec_mode"`           // task | terminal
	SortOrder        int       `json:"sort_order"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type CloudflareConfig struct {
	Configured      bool   `json:"configured"`
	TokenMasked     string `json:"token_masked"`
	DefaultZoneID   string `json:"default_zone_id"`
	DefaultZoneName string `json:"default_zone_name"`
	DefaultProxied  bool   `json:"default_proxied"`

	// Decrypted secret (never serialized to JSON)
	APIToken string `json:"-"`
}

type CloudflareConfigInput struct {
	APIToken        string `json:"api_token"`
	ClearToken      bool   `json:"clear_token"`
	DefaultZoneID   string `json:"default_zone_id"`
	DefaultZoneName string `json:"default_zone_name"`
	DefaultProxied  bool   `json:"default_proxied"`
}

type PanelSettings struct {
	PasswordEnabled    bool `json:"password_enabled"`
	EnvTokenEnabled    bool `json:"env_token_enabled"`
	AutoInspectMinutes int  `json:"auto_inspect_minutes"` // 0 = disabled
	// RepoRefreshMinutes is how often the 项目 module re-reads every local repository's git status
	// (0 = disabled). Local-only like the rest of the panel settings: it paces this machine's own
	// background work and is not synced.
	RepoRefreshMinutes int `json:"repo_refresh_minutes"`
}

type PanelSettingsInput struct {
	NewPassword        string `json:"new_password"`
	ClearPassword      bool   `json:"clear_password"`
	AutoInspectMinutes *int   `json:"auto_inspect_minutes"`
	RepoRefreshMinutes *int   `json:"repo_refresh_minutes"` // 0 = disabled
}
