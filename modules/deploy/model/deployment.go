// Package deploymodel 定义部署拥有的运行配置、产物和执行记录。保留历史 JSON 键和零值语义，
// 项目模板只通过版本化投影进入部署，不再经主机连接库共享。
package deploymodel

import (
	"path"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/hostkit/model"
)

// DefaultLocalAppDir 按 slug 和 instSlug（字符串）生成本机默认目录，无错误。省略实例时保持历史路径。
func DefaultLocalAppDir(slug, instSlug string) string {
	base := "~/.dashbord/apps/" + slug
	if instSlug != "" {
		base += "-" + instSlug
	}
	return base
}

const (
	SharedModeSeedOnce        = "seed_once"
	SharedModeProtectedConfig = "protected_config"
)

// EnvVar 进程环境或构建参数，值可能包含凭据。
type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// DockerConfig 实例的容器启动和构建配置。
type DockerConfig struct {
	DeployMode    string   `json:"deploy_mode"`
	Image         string   `json:"image"`
	Dockerfile    string   `json:"dockerfile"`
	ComposeFile   string   `json:"compose_file"`
	ContainerName string   `json:"container_name"`
	Ports         []string `json:"ports"`
	Volumes       []string `json:"volumes"`
	Network       string   `json:"network"`
	RestartPolicy string   `json:"restart_policy"`
	Command       string   `json:"command"`
	ExtraArgs     string   `json:"extra_args"`
	PullAlways    bool     `json:"pull_always"`
	BuildArgs     []EnvVar `json:"build_args"`
}

// ArtifactMapping 构建输出到包内相对路径的映射。
type ArtifactMapping struct {
	Source     string `json:"source"`
	Target     string `json:"target"`
	Executable bool   `json:"executable"`
}

// SharedPathRule 发布间共享路径的初始化与保护策略。
type SharedPathRule struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

// Artifact 已经归档的产物，项目标识只作关联。
type Artifact struct {
	// 构建摘要随本机文件记录保留。保护原因与引用数每次查询时重算，不能作为删除授权。
	BuildDigest string            `json:"build_digest,omitempty"`
	Protection  string            `json:"protection,omitempty"`
	References  int               `json:"references"`
	ID          string            `json:"id"`
	ProjectID   string            `json:"project_id"`
	Version     string            `json:"version"`
	Arch        string            `json:"arch"`
	SourceType  string            `json:"source_type"`
	FilePath    string            `json:"file_path"`
	SizeBytes   int64             `json:"size_bytes"`
	SHA256      string            `json:"sha256"`
	Manifest    map[string]string `json:"manifest"`
	GitCommit   string            `json:"git_commit"`
	Notes       string            `json:"notes"`
	Pinned      bool              `json:"pinned"`
	CreatedAt   time.Time         `json:"created_at"`
}

// ConfigFile 实例共享目录下的配置文件，内容按凭据处理。
type ConfigFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// CaddyUpstream 反向代理路径与上游。
type CaddyUpstream struct {
	Path        string `json:"path"`
	Target      string `json:"target"`
	StripPrefix bool   `json:"strip_prefix"`
	WebSocket   bool   `json:"websocket"`
}

// CaddyHeader 站点响应头键值对。
type CaddyHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// CaddyConfig 部署实例的站点配置。
type CaddyConfig struct {
	Mode            string          `json:"mode"`
	ListenAddr      string          `json:"listen_addr"`
	EnableGzip      *bool           `json:"enable_gzip"`
	ServeStatic     bool            `json:"serve_static"`
	StaticRoot      string          `json:"static_root,omitempty"`
	StaticSub       string          `json:"static_sub"`
	StaticPrefix    string          `json:"static_prefix,omitempty"`
	SPAFallback     bool            `json:"spa_fallback"`
	BrowseFiles     bool            `json:"browse_files"`
	Upstreams       []CaddyUpstream `json:"upstreams"`
	MaxBodySize     string          `json:"max_body_size"`
	EnableCORS      bool            `json:"enable_cors"`
	EnableAccessLog bool            `json:"enable_access_log"`
	BasicAuthUser   string          `json:"basic_auth_user"`
	BasicAuthPass   string          `json:"basic_auth_pass"`
	CustomHeaders   []CaddyHeader   `json:"custom_headers"`
	ExtraDirectives string          `json:"extra_directives"`
	UseRaw          bool            `json:"use_raw"`
	RawSnippet      string          `json:"raw_snippet"`
}

// Deployment 部署实例聚合，关联项目与主机的展示字段不参与同步。
type Deployment struct {
	// SyncPending 由本机仓储读取时计算，客户端提交的值没有写入权限，也不会进入同步正文。
	SyncPending  bool   `json:"sync_pending,omitempty"`
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	HostID       string `json:"host_id"`
	InstanceName string `json:"instance_name"`
	// 环境的名称和风险经部署仓储解析，仅标识随远端实例同步。缺失或不可用时均需人工确认。
	EnvironmentID      string `json:"environment_id,omitempty"`
	EnvironmentName    string `json:"environment_name,omitempty"`
	EnvironmentRisk    string `json:"environment_risk,omitempty"`
	ProjectName        string `json:"project_name,omitempty"`
	ProjectSlug        string `json:"project_slug,omitempty"`
	ProjectServiceType string `json:"project_service_type,omitempty"`
	// HostMissing 只描述当前主机目录中的解析结果，不能随项目同步或覆盖历史发布状态。
	HostMissing bool   `json:"host_missing,omitempty"`
	HostName    string `json:"host_name,omitempty"`
	HostAddress string `json:"host_address,omitempty"`
	// 巡检路由仅由本机读取，用来识别同地址换端口、账号或跳板。不能由页面传入，也不属于便携实例配置。
	ProbeRoute         InspectionRoute  `json:"-"`
	HostStatus         string           `json:"host_status,omitempty"`
	HostRebooted       bool             `json:"host_rebooted,omitempty"`
	RemoteDir          string           `json:"remote_dir"`
	ProcessMode        string           `json:"process_mode"`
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
	HealthCheckType    string           `json:"health_check_type"`
	HealthCheckTarget  string           `json:"health_check_target"`
	HealthCheckTimeout int              `json:"health_check_timeout"`
	CaddyEnabled       bool             `json:"caddy_enabled"`
	CaddyConfig        CaddyConfig      `json:"caddy_config"`
	LocalServiceID     string           `json:"local_service_id,omitempty"`
	// 当前确认版本只共享内容标识，异机不能借此推断本地存在文件或获得执行权。
	CurrentArtifactSHA256 string     `json:"current_artifact_sha256,omitempty"`
	CurrentRelease        string     `json:"current_release"`
	RuntimeStatus         string     `json:"runtime_status"`
	LastStatusMsg         string     `json:"last_status_msg"`
	LastDeployedAt        *time.Time `json:"last_deployed_at"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// MatchesInspectionHost 接收 h（*Host，本轮主机档案），返回是否仍可将巡检归给当前实例，无错误。
// 本机没有远端档案。远端在读取实例和拨号之间可能换址，不能拿旧实例的检查命令访问新的目标。
func (d *Deployment) MatchesInspectionHost(h *Host) bool {
	if d == nil || d.HostMissing {
		return false
	}
	if model.IsLocalHostID(d.HostID) {
		return true
	}
	return h != nil && h.ID == d.HostID && !h.JumpUnavailable && h.Host == d.HostAddress && h.InspectionRoute() == d.ProbeRoute
}

// cleanRelativeSharedPath 将 raw（路径字符串）清理成共享相对路径，返回结果和是否可用。拒绝目录穿越及部署保留文件。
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

// GuessSharedPathMode 按 relPath（相对路径字符串）推断共享策略，返回策略名，不识别的路径默认只初始化一次，无错误。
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

// NormalizeSharedPaths 按 raw（[]SharedPathRule）返回清理后的规则。重复路径以最后一个模式为准，去掉子路径避免嵌套链接，无错误。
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

// NormalizeSharedDirs 接收 raw（[]string），返回清理去重后的目录，保留祖先路径以免重复挂载，非法路径忽略。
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

// EffectiveRemoteDir 无参数，返回实际发布根目录。只对本机展开家目录，解析失败时保留原值。
func (d *Deployment) EffectiveRemoteDir() string {
	if d == nil {
		return ""
	}
	if model.IsLocalHostID(d.HostID) {
		return model.ExpandLocalPath(d.RemoteDir)
	}
	return d.RemoteDir
}

// CaddyKey 无参数，返回站点配置文件标识。单实例沿用旧项目短名，无错误。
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

// EffectiveContainerName 无参数，返回容器或编排项目名称。未显式指定时按服务名或站点名回退，无错误。
func (d *Deployment) EffectiveContainerName() string {
	if c := sanitizeIdentifier(d.DockerConfig.ContainerName); c != "" {
		return c
	}
	if s := sanitizeIdentifier(d.ServiceName); s != "" {
		return s
	}
	return "dashbord-" + d.CaddyKey()
}

// MergeEnvVars 合并 defaults 与 overrides（[]EnvVar），返回新列表，不改变输入。实例同名键覆盖默认值，忽略空键，无错误。
func MergeEnvVars(defaults, overrides []EnvVar) []EnvVar {
	out := make([]EnvVar, 0, len(defaults)+len(overrides))
	idxByKey := make(map[string]int, len(defaults)+len(overrides))
	// 按顺序追加 list（[]EnvVar），修改本次调用独占的输出，不返回错误。
	add := func(list []EnvVar) {
		for _, kv := range list {
			k := strings.Trim(kv.Key, " \t\n\r")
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

// SanitizeIdentifier 将 s（实例名称字符串）转换为小写标识，无法使用时返回空串，无错误。
func SanitizeIdentifier(s string) string { return sanitizeIdentifier(s) }

// sanitizeIdentifier 将 s（字符串）中的连续分隔符收敛为短横线，返回兼容旧目录的标识，无错误。
func sanitizeIdentifier(s string) string {
	s = strings.Trim(s, " \t\n\r")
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

// Release 单次发布、回滚或配置生效的执行记录。
type Release struct {
	// 本机执行证据不随实例配置同步。旧记录不从日志反推恢复结果。
	Recovery     *delivery.RecoveryReport `json:"recovery,omitempty"`
	ID           string                   `json:"id"`
	DeploymentID string                   `json:"deployment_id"`
	ArtifactID   string                   `json:"artifact_id"`
	Version      string                   `json:"version"`
	Action       string                   `json:"action"`
	Status       string                   `json:"status"`
	LogOutput    string                   `json:"log_output"`
	StartedAt    time.Time                `json:"started_at"`
	FinishedAt   *time.Time               `json:"finished_at"`
}

// InitScript 部署模块管理的主机初始化脚本。
type InitScript struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Category         string    `json:"category"`
	Script           string    `json:"script"`
	Platforms        string    `json:"platforms"`
	PinnedToHostMenu bool      `json:"pinned_to_host_menu"`
	ExecMode         string    `json:"exec_mode"`
	SortOrder        int       `json:"sort_order"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// ProjectRef 激活本机进程所需的项目投影，仅在部署内部使用。
type ProjectRef struct {
	ID             string
	Name           string
	DefaultEnvVars []EnvVar
}
