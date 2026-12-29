package remoteaccess

import (
	"context"
	"time"

	"dashbord/modules/hostkit/model"
)

// NetworkSnapshot 描述宿主注入的当前组网状态快照（Tailscale / Headscale 视图）。
// 仅包含本机/远端执行上下文信息，绝不跨模块直接读取内部包。
type NetworkSnapshot struct {
	Enabled          bool          `json:"enabled"`
	Connected        bool          `json:"connected"`
	BackendState     string        `json:"backend_state"`
	Where            string        `json:"where"`
	Remote           bool          `json:"remote"`
	ExecHostID       string        `json:"exec_host_id,omitempty"`
	ControlURL       string        `json:"control_url"`
	NetworkID        string        `json:"network_id"`
	AccountScope     string        `json:"account_scope"`
	SourceNodeName   string        `json:"source_node_name,omitempty"`
	SourceUser       string        `json:"source_user,omitempty"`
	SelfIPs          []string      `json:"self_ips,omitempty"`
	AuthorizedRoutes []string      `json:"authorized_routes,omitempty"`
	Peers            []NetworkPeer `json:"peers"`
}

// NetworkPeer 描述当前组网中可见的单个设备节点。
type NetworkPeer struct {
	NodeID            string    `json:"node_id"`
	HostName          string    `json:"host_name"`
	DNSName           string    `json:"dns_name"`
	OS                string    `json:"os"`
	IPs               []string  `json:"ips"`
	Routes            []string  `json:"routes,omitempty"`
	Tags              []string  `json:"tags,omitempty"`
	Online            bool      `json:"online"`
	Active            bool      `json:"active"`
	Direct            bool      `json:"direct"`
	Relay             string    `json:"relay,omitempty"`
	LastSeen          time.Time `json:"last_seen"`
	CandidateHostID   string    `json:"candidate_host_id,omitempty"`
	CandidateHostName string    `json:"candidate_host_name,omitempty"`
	IsSelf            bool      `json:"is_self,omitempty"`
}

// NetworkCatalogPort 由宿主在装配阶段注入，用于获取当前组网设备视图。
type NetworkCatalogPort interface {
	Snapshot(ctx context.Context) (*NetworkSnapshot, error)
}

// ManagedSSHKey 描述宿主托管 SSH 密钥库中的条目（受控解析，绝不返回未授权密钥）。
type ManagedSSHKey struct {
	ID         string
	Name       string
	PrivateKey string
	Passphrase string
}

// CredentialResolverPort 由宿主注入，用于按弱引用解析已纳管主机或托管 SSH 密钥。
// 遵循方案 §3：关闭项目或部署模块时返回未找到，不阻断临时连接。
type CredentialResolverPort interface {
	GetHost(id string) (*model.Host, error)
	HostExists(id string) bool
	SSHKeyResolver
}

// SSHKeyResolver 只依赖宿主自有密钥库，避免宿主代查其他业务模块的私有仓储。
type SSHKeyResolver interface {
	GetSSHKey(id string) (*ManagedSSHKey, error)
	SSHKeyExists(id string) bool
}

// AuthStatePort 由宿主注入，提供当前面板登录代次与运行画像（桌面端/服务器模式）。
type AuthStatePort interface {
	AuthGeneration() string
	IsServerProfile() bool
	LocalInstallAllowed() error
	LocalServicesAllowed() error
}

// StaticNetworkCatalog 用于单测或未接入组网时的空目录实现。
type StaticNetworkCatalog struct {
	Snap *NetworkSnapshot
	Err  error
}

func (s StaticNetworkCatalog) Snapshot(context.Context) (*NetworkSnapshot, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	if s.Snap != nil {
		return s.Snap, nil
	}
	return &NetworkSnapshot{BackendState: "NoState"}, nil
}
