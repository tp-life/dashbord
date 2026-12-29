// Package domain 定义远程访问（remote_access）限界上下文的纯领域模型、值对象与领域服务。
// 本包仅依赖 Go 标准库，禁止依赖 HTTP、SQLite、SSH 客户端或外部 SDK。
package domain

import (
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// 标准领域错误，供应用层和 HTTP 层映射为确定的状态码与错误码。
var (
	ErrPolicyDenied     = errors.New("策略拒绝当前远程访问请求")
	ErrIdentityChanged  = errors.New("目标设备身份或主机指纹已变化，请重新核验")
	ErrCredentialSealed = errors.New("目标身份或绑定发生变化，原凭据已封存，请重新确认")
	ErrVersionConflict  = errors.New("数据已被其他操作修改，请刷新后重试")
	ErrSessionExpired   = errors.New("会话已过期或不可续接")
	ErrCapacityExceeded = errors.New("已达到当前并发上限")
	ErrNoRoute          = errors.New("目标不在当前已授权的可用路由范围内")
	ErrScopeMismatch    = errors.New("组网账号或控制面已切换，旧作用域连接已失效")
	ErrAuthRequired     = errors.New("需要重新验证登录态或实例归属")
	ErrInvalidInput     = errors.New("请求参数无效")
)

// VersionConflictError 携带服务端当前版本号的乐观锁冲突错误，供 HTTP 层在 409 响应中返回 current_version。
type VersionConflictError struct {
	CurrentVersion int
}

func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("%s（当前版本 %d）", ErrVersionConflict.Error(), e.CurrentVersion)
}

func (e *VersionConflictError) Unwrap() error { return ErrVersionConflict }

// 协议、用途与认证类型常量。
const (
	PurposeTerminal = "terminal"
	PurposeDesktop  = "desktop"
	PurposeFiles    = "files"

	ProtocolSSH          = "ssh"
	ProtocolTailscaleSSH = "tailscale_ssh"
	ProtocolSFTP         = "sftp"
	ProtocolRDP          = "rdp"
	ProtocolVNC          = "vnc"

	AuthTailscaleSSH = "tailscale_ssh"
	AuthPassword     = "password"
	AuthKeyFile      = "key_file"
	AuthManagedKey   = "managed_key"
	AuthKeyContent   = "key_content"
	AuthHostRef      = "host_ref"
	AuthNone         = "none"

	OpenModeEmbedded = "embedded"
	OpenModeNative   = "native"

	TargetKindNode   = "node"
	TargetKindSubnet = "subnet"
)

// 会话状态常量（对应设计方案 §4.1 生命周期状态机）。
const (
	SessionPreparing      = "preparing"
	SessionPendingConfirm = "pending_confirm"
	SessionConnecting     = "connecting"
	SessionConnected      = "connected"
	SessionResumable      = "resumable"
	SessionEnded          = "ended"
	SessionFailed         = "failed"
)

// uuidNamespaceRemoteAccess 与 workbench SyncDeterministicUUID5 对齐的命名空间（RFC 4122 DNS 派生）。
var uuidNamespaceRemoteAccess = [16]byte{
	0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
	0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8,
}

// DeterministicUUID5 根据命名空间与关键部分生成稳定的 UUIDv5 字符串，
// 保证多端同步时同一自然键在任何设备生成完全相同的实体 ID。
func DeterministicUUID5(parts ...string) string {
	h := sha1.New()
	_, _ = h.Write(uuidNamespaceRemoteAccess[:])
	_, _ = h.Write([]byte("remote_access:"))
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	sum := h.Sum(nil)
	sum[6] = (sum[6] & 0x0f) | 0x50 // version 5
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(sum[0:4]),
		binary.BigEndian.Uint16(sum[4:6]),
		binary.BigEndian.Uint16(sum[6:8]),
		binary.BigEndian.Uint16(sum[8:10]),
		sum[10:16],
	)
}

// DeviceIdentity 是可跨设备移植的稳定设备标识值对象。
// IP 和别名可变，不得作为节点主键；节点以规范化控制面、网络标识、账号作用域和稳定节点 ID 定位，
// 子网目标则在同一作用域下以规范化目标地址定位。
type DeviceIdentity struct {
	ControlURL   string `json:"control_url"`
	NetworkID    string `json:"network_id"`
	AccountScope string `json:"account_scope"`
	TargetKind   string `json:"target_kind"` // node | subnet
	TargetKey    string `json:"target_key"`  // 稳定节点 ID 或规范化子网目标地址
}

// Normalize 返回规范化后的设备身份。
func (id DeviceIdentity) Normalize() DeviceIdentity {
	kind := strings.ToLower(strings.TrimSpace(id.TargetKind))
	if kind != TargetKindSubnet {
		kind = TargetKindNode
	}
	key := strings.TrimSpace(id.TargetKey)
	if kind == TargetKindSubnet {
		key = NormalizeTargetAddr(key)
	}
	return DeviceIdentity{
		ControlURL:   NormalizeControlURL(id.ControlURL),
		NetworkID:    strings.ToLower(strings.TrimSpace(id.NetworkID)),
		AccountScope: strings.ToLower(strings.TrimSpace(id.AccountScope)),
		TargetKind:   kind,
		TargetKey:    key,
	}
}

// Valid 判断身份是否包含可用于持久化和跨端匹配的稳定标识。
func (id DeviceIdentity) Valid() bool {
	n := id.Normalize()
	return n.TargetKey != "" && (n.ControlURL != "" || n.NetworkID != "")
}

// ScopeKey 返回控制面 + 网络 + 账号构成的规范化作用域键。
func (id DeviceIdentity) ScopeKey() string {
	n := id.Normalize()
	return n.ControlURL + "|" + n.NetworkID + "|" + n.AccountScope
}

// SyncEntityID 返回该设备在同步引擎中的确定性实体 ID。
func (id DeviceIdentity) SyncEntityID() string {
	n := id.Normalize()
	return DeterministicUUID5("device", n.ControlURL, n.NetworkID, n.AccountScope, n.TargetKind, n.TargetKey)
}

// NormalizeControlURL 规范化 Tailscale / Headscale 控制面地址。
func NormalizeControlURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "https://controlplane.tailscale.com"
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(s, "/"))
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		scheme = "https"
	}
	host := strings.ToLower(u.Host)
	path := strings.TrimRight(u.Path, "/")
	return scheme + "://" + host + path
}

// NormalizeTargetAddr 规范化子网目标 IP 或主机名。
func NormalizeTargetAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.Unmap().String()
	}
	return strings.TrimSuffix(strings.ToLower(s), ".")
}

// RemoteDevice 是远程访问设备聚合根，持有稳定身份、用户别名、收藏与排序。
type RemoteDevice struct {
	ID         string         `json:"id"`
	Identity   DeviceIdentity `json:"identity"`
	Alias      string         `json:"alias,omitempty"`
	Favorite   bool           `json:"favorite"`
	SortOrder  int            `json:"sort_order"`
	Notes      string         `json:"notes,omitempty"`
	SubnetCIDR string         `json:"subnet_cidr,omitempty"` // 仅子网目标记录所属授权路由网段
	OSHint     string         `json:"os_hint,omitempty"`
	Version    int            `json:"version"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// ConnectionProfile 是单个目标身份的连接档案聚合根。
// 注意：敏感凭据存储在独立表 ra_profile_secrets 中，不与档案 JSON 混存。
type ConnectionProfile struct {
	ID               string         `json:"id"`
	DeviceID         string         `json:"device_id"`
	Name             string         `json:"name"`
	Purpose          string         `json:"purpose"`  // terminal | desktop | files
	Protocol         string         `json:"protocol"` // ssh | tailscale_ssh | sftp | rdp | vnc
	Username         string         `json:"username,omitempty"`
	Domain           string         `json:"domain,omitempty"` // RDP 域
	Port             int            `json:"port"`
	AuthType         string         `json:"auth_type"` // tailscale_ssh | password | key_file | managed_key | key_content | host_ref | none
	HostRefID        string         `json:"host_ref_id,omitempty"`
	SSHKeyRefID      string         `json:"ssh_key_ref_id,omitempty"`
	OpenMode         string         `json:"open_mode"` // embedded | native
	UseTmux          bool           `json:"use_tmux"`
	TmuxSessionName  string         `json:"tmux_session_name,omitempty"`
	ReadOnly         bool           `json:"read_only"`
	SaveCredential   bool           `json:"save_credential"`
	HasSavedSecret   bool           `json:"has_saved_secret"`
	CredentialSealed bool           `json:"credential_sealed"`
	Preferences      map[string]any `json:"preferences,omitempty"`
	Version          int            `json:"version"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// DefaultPort 返回协议对应的默认端口。
func DefaultPort(protocol string) int {
	switch protocol {
	case ProtocolRDP:
		return 3389
	case ProtocolVNC:
		return 5900
	default:
		return 22
	}
}

// Validate 校验档案基本合法性。
func (p *ConnectionProfile) Validate() error {
	if strings.TrimSpace(p.DeviceID) == "" {
		return fmt.Errorf("%w: device_id 不能为空", ErrInvalidInput)
	}
	if err := ValidateProtocol(p.Purpose, p.Protocol); err != nil {
		return err
	}
	if p.Port < 0 || p.Port > 65535 {
		return fmt.Errorf("%w: 端口超出有效范围", ErrInvalidInput)
	}
	if p.Port == 0 {
		p.Port = DefaultPort(p.Protocol)
	}
	if p.OpenMode == "" {
		p.OpenMode = OpenModeEmbedded
	}
	if p.OpenMode != OpenModeEmbedded && p.OpenMode != OpenModeNative {
		return fmt.Errorf("%w: 不支持的打开方式 %q", ErrInvalidInput, p.OpenMode)
	}
	switch p.AuthType {
	case AuthTailscaleSSH, AuthPassword, AuthKeyFile, AuthManagedKey, AuthKeyContent, AuthHostRef, AuthNone:
	default:
		return fmt.Errorf("%w: 不支持的认证方式 %q", ErrInvalidInput, p.AuthType)
	}
	return nil
}

// ProfileSecret 表示分离存储的加密凭据载荷。
type ProfileSecret struct {
	ProfileID      string `json:"profile_id"`
	CredentialType string `json:"credential_type"` // password | key_content | key_passphrase | vnc_password
	Password       string `json:"password,omitempty"`
	KeyContent     string `json:"key_content,omitempty"`
	KeyPassphrase  string `json:"key_passphrase,omitempty"`
	Cleared        bool   `json:"cleared,omitempty"` // 区分“未导出/缺省”与“用户明确清除”
}

// DefaultProfileBinding 记录设备在指定用途上的默认档案引用。
type DefaultProfileBinding struct {
	ID        string    `json:"id"`
	DeviceID  string    `json:"device_id"`
	Purpose   string    `json:"purpose"`
	ProfileID string    `json:"profile_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DefaultBindingSyncID 生成设备默认档案绑定的确定性实体 ID。
func DefaultBindingSyncID(deviceID, purpose string) string {
	return DeterministicUUID5("default", deviceID, purpose)
}

// DeviceGroup 表示设备分组或快捷命令分组。
type DeviceGroup struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // device | command
	Name      string    `json:"name"`
	SortOrder int       `json:"sort_order"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
}

// GroupMember 单独记录分组与成员的关系及组内顺序，避免多端并发编辑整组覆盖。
type GroupMember struct {
	ID        string    `json:"id"`
	GroupID   string    `json:"group_id"`
	ItemType  string    `json:"item_type"` // device | command
	ItemID    string    `json:"item_id"`
	SortOrder int       `json:"sort_order"`
	UpdatedAt time.Time `json:"updated_at"`
}

// MemberSyncID 生成分组成员关系的确定性实体 ID。
func MemberSyncID(groupID, itemType, itemID string) string {
	return DeterministicUUID5("member", groupID, itemType, itemID)
}

// CommandPlaceholder 描述快捷命令中的运行时占位参数。
type CommandPlaceholder struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	DefaultValue string `json:"default_value,omitempty"`
	Secret       bool   `json:"secret,omitempty"` // 敏感参数仅在运行时输入，绝不落盘
}

// QuickCommand 描述终端快捷命令模板。
type QuickCommand struct {
	ID           string               `json:"id"`
	BuiltinKey   string               `json:"builtin_key,omitempty"`
	Name         string               `json:"name"`
	GroupName    string               `json:"group_name"`
	Template     string               `json:"template"`
	Description  string               `json:"description,omitempty"`
	OSFilter     string               `json:"os_filter,omitempty"` // all | linux | darwin | windows
	Favorite     bool                 `json:"favorite"`
	SortOrder    int                  `json:"sort_order"`
	ReadOnly     bool                 `json:"read_only"`
	Sensitive    bool                 `json:"sensitive"`
	Placeholders []CommandPlaceholder `json:"placeholders,omitempty"`
	Version      int                  `json:"version"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

// BuiltinCommandSyncID 根据内置命令稳定标识派生确定性实体 ID。
func BuiltinCommandSyncID(builtinKey string) string {
	return DeterministicUUID5("command_builtin", builtinKey)
}

// RouteSnapshot 记录连接建立时的来源路径快照。
type RouteSnapshot struct {
	ExecMode       string `json:"exec_mode"` // local | server_relay | remote_host
	ExecHostID     string `json:"exec_host_id,omitempty"`
	ExecLabel      string `json:"exec_label"`
	TargetAddr     string `json:"target_addr"`
	TargetPort     int    `json:"target_port"`
	SourceNodeName string `json:"source_node_name,omitempty"`
	SourceUser     string `json:"source_user,omitempty"`
	ViaRelay       bool   `json:"via_relay"`
}

// FormatPath 返回面向用户展示的「经哪台机器 → 目标 → 登录身份」描述。
func (r RouteSnapshot) FormatPath(username string) string {
	src := strings.TrimSpace(r.ExecLabel)
	if src == "" {
		src = "本机"
	}
	target := net.JoinHostPort(r.TargetAddr, fmt.Sprintf("%d", r.TargetPort))
	if r.TargetPort <= 0 {
		target = r.TargetAddr
	}
	if strings.TrimSpace(username) != "" {
		return fmt.Sprintf("%s → %s → %s", src, target, username)
	}
	return fmt.Sprintf("%s → %s", src, target)
}

// RelayGrant 指定服务器中转模式下被明确授权的目标和协议白名单。
type RelayGrant struct {
	TargetKey string   `json:"target_key"` // 设备稳定标识或已授权子网地址
	Protocols []string `json:"protocols"`  // ssh | tailscale_ssh | sftp | rdp | vnc
}

// QuotaPolicy 定义本机并发与保留策略。
type QuotaPolicy struct {
	MaxTerminals            int `json:"max_terminals"`
	MaxDesktops             int `json:"max_desktops"`
	MaxTransfers            int `json:"max_transfers"`
	TerminalScrollbackLines int `json:"terminal_scrollback_lines"`
	TerminalBufferMaxBytes  int `json:"terminal_buffer_max_bytes"`
	TerminalDetachMinutes   int `json:"terminal_detach_minutes"`
	DesktopDetachSeconds    int `json:"desktop_detach_seconds"`
	ProbeCacheSeconds       int `json:"probe_cache_seconds"`
	HistoryRetentionDays    int `json:"history_retention_days"`
}

// DefaultQuotaPolicy 返回方案 §4.2 规定的默认资源配额。
func DefaultQuotaPolicy() QuotaPolicy {
	return QuotaPolicy{
		MaxTerminals:            20,
		MaxDesktops:             4,
		MaxTransfers:            3,
		TerminalScrollbackLines: 5000,
		TerminalBufferMaxBytes:  4 << 20, // 4 MiB 有界后端续接缓冲
		TerminalDetachMinutes:   30,
		DesktopDetachSeconds:    60,
		ProbeCacheSeconds:       60,
		HistoryRetentionDays:    30,
	}
}

// Normalized 补齐缺省配额并限定合理上下界。
func (q QuotaPolicy) Normalized() QuotaPolicy {
	def := DefaultQuotaPolicy()
	if q.MaxTerminals <= 0 {
		q.MaxTerminals = def.MaxTerminals
	}
	if q.MaxDesktops <= 0 {
		q.MaxDesktops = def.MaxDesktops
	}
	if q.MaxTransfers <= 0 {
		q.MaxTransfers = def.MaxTransfers
	}
	if q.TerminalScrollbackLines <= 0 {
		q.TerminalScrollbackLines = def.TerminalScrollbackLines
	}
	if q.TerminalBufferMaxBytes <= 0 {
		q.TerminalBufferMaxBytes = def.TerminalBufferMaxBytes
	}
	if q.TerminalDetachMinutes <= 0 {
		q.TerminalDetachMinutes = def.TerminalDetachMinutes
	}
	if q.DesktopDetachSeconds <= 0 {
		q.DesktopDetachSeconds = def.DesktopDetachSeconds
	}
	if q.ProbeCacheSeconds <= 0 {
		q.ProbeCacheSeconds = def.ProbeCacheSeconds
	}
	if q.HistoryRetentionDays <= 0 {
		q.HistoryRetentionDays = def.HistoryRetentionDays
	}
	return q
}

// AccessPolicy 是仅本机生效的远程访问安全策略聚合根。
// 默认关闭服务器中转、保存凭据、自动同步剪贴板与麦克风；默认允许文件传输与声音输出。
type AccessPolicy struct {
	RelayEnabled         bool         `json:"relay_enabled"`
	AllowSaveCredentials bool         `json:"allow_save_credentials"`
	AllowAutoClipboard   bool         `json:"allow_auto_clipboard"`
	AllowMicrophone      bool         `json:"allow_microphone"`
	AllowFileTransfer    bool         `json:"allow_file_transfer"`
	AllowAudioOutput     bool         `json:"allow_audio_output"`
	RelayGrants          []RelayGrant `json:"relay_grants"`
	Quotas               QuotaPolicy  `json:"quotas"`
	PolicyVersion        int64        `json:"policy_version"`
	UpdatedAt            time.Time    `json:"updated_at"`
}

// DefaultAccessPolicy 返回方案 §4 默认安全策略（最小权限原则）。
func DefaultAccessPolicy() AccessPolicy {
	return AccessPolicy{
		RelayEnabled:         false,
		AllowSaveCredentials: false,
		AllowAutoClipboard:   false,
		AllowMicrophone:      false,
		AllowFileTransfer:    true,
		AllowAudioOutput:     true,
		RelayGrants:          []RelayGrant{},
		Quotas:               DefaultQuotaPolicy(),
		PolicyVersion:        1,
	}
}

// TrustRecord 保存本机对某个目标协议端点的信任指纹以及本机私钥路径覆盖。
type TrustRecord struct {
	ID                   string    `json:"id"`
	DeviceID             string    `json:"device_id"`
	ScopeKey             string    `json:"scope_key"`
	Protocol             string    `json:"protocol"` // ssh | rdp | vnc
	Endpoint             string    `json:"endpoint"` // target_key:port
	Fingerprint          string    `json:"fingerprint"`
	LocalKeyPathOverride string    `json:"local_key_path_override,omitempty"`
	VerifiedAt           time.Time `json:"verified_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// GatewayConfig 描述仅本机生效的 RDP 网关（guacd）配置与运维归属。
type GatewayConfig struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Kind              string    `json:"kind"` // existing | docker | local | remote
	Addr              string    `json:"addr"` // 如 127.0.0.1:4822
	HostID            string    `json:"host_id,omitempty"`
	Managed           bool      `json:"managed"`
	Version           string    `json:"version,omitempty"`
	ContainerName     string    `json:"container_name,omitempty"`
	IdleStopMinutes   int       `json:"idle_stop_minutes"`
	AllowVirtualDrive bool      `json:"allow_virtual_drive"`
	TLSPin            string    `json:"tls_pin,omitempty"`
	Enabled           bool      `json:"enabled"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// HistoryEntry 描述仅本机保存的脱敏连接审计记录（不含命令、终端内容、画面、剪贴板和凭据）。
type HistoryEntry struct {
	SessionID     string     `json:"session_id"`
	DeviceID      string     `json:"device_id"`
	DeviceName    string     `json:"device_name"`
	Protocol      string     `json:"protocol"`
	Purpose       string     `json:"purpose"`
	Username      string     `json:"username,omitempty"`
	SourcePath    string     `json:"source_path"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at,omitempty"`
	DurationSec   int64      `json:"duration_sec"`
	Result        string     `json:"result"` // running | closed | failed | revoked | interrupted
	ErrorCategory string     `json:"error_category,omitempty"`
}

// RemoteSession 是运行态会话聚合根，管理控制权、状态转换、截止时间与终止原因。
type RemoteSession struct {
	ID                  string        `json:"id"`
	DeviceID            string        `json:"device_id"`
	DeviceName          string        `json:"device_name"`
	ProfileID           string        `json:"profile_id,omitempty"`
	Title               string        `json:"title"`
	Purpose             string        `json:"purpose"`
	Protocol            string        `json:"protocol"`
	OpenMode            string        `json:"open_mode"`
	Username            string        `json:"username,omitempty"`
	Route               RouteSnapshot `json:"route"`
	State               string        `json:"state"`
	ReadOnly            bool          `json:"read_only"`
	UseTmux             bool          `json:"use_tmux"`
	TmuxSession         string        `json:"tmux_session,omitempty"`
	CheckURL            string        `json:"check_url,omitempty"` // 仅在返回给发起者时填充
	ClientDigest        string        `json:"-"`                   // 客户端实例凭证摘要，不对外暴露
	AuthGeneration      string        `json:"-"`                   // 面板登录代次
	PolicyVersion       int64         `json:"policy_version"`
	ScopeKey            string        `json:"scope_key"`
	CreatedAt           time.Time     `json:"created_at"`
	ConnectedAt         *time.Time    `json:"connected_at,omitempty"`
	DetachedAt          *time.Time    `json:"detached_at,omitempty"`
	ResumeDeadline      *time.Time    `json:"resume_deadline,omitempty"`
	EndedAt             *time.Time    `json:"ended_at,omitempty"`
	TerminationReason   string        `json:"termination_reason,omitempty"`
	LastSeq             uint64        `json:"last_seq"`
	LocalForwardAddr    string        `json:"local_forward_addr,omitempty"`
	NativeLaunchPending bool          `json:"native_launch_pending,omitempty"`
}
