// Package model 是穿透模块内部的配置模型。服务端参与同步，客户端、隧道与访问密钥均只在本机使用，
// 避免多端同时注册相同的端口、子域名和用户前缀。凭据只在仓储适配器中按开关导出。
package model

import "time"

// FrpServer 记录受管、接管或外部服务端，HostID 为弱引用，主机名称只用于展示。
type FrpServer struct {
	ID               string    `json:"id"`
	HostID           string    `json:"host_id"`
	HostName         string    `json:"host_name,omitempty"`
	Addr             string    `json:"addr"`
	BindPort         int       `json:"bind_port"`
	SubdomainHost    string    `json:"subdomain_host"`
	VhostHTTPPort    int       `json:"vhost_http_port"`
	AllowPorts       string    `json:"allow_ports"`
	DashboardPort    int       `json:"dashboard_port"`
	DashboardAddr    string    `json:"dashboard_addr"`
	DashboardUser    string    `json:"dashboard_user"`
	Version          string    `json:"version"`
	Managed          bool      `json:"managed"`
	ConfigPath       string    `json:"config_path"`
	Service          string    `json:"service"`
	Options          string    `json:"-"`
	CreatedAt        time.Time `json:"created_at"`
	Token            string    `json:"-"`
	DashboardPass    string    `json:"-"`
	HasToken         bool      `json:"has_token"`
	SecretUnreadable bool      `json:"secret_unreadable,omitempty"`
	External         bool      `json:"external"`
}

// FrpExternalPrefix 标识没有受管主机的外部服务端，不应据此尝试连接主机。
const FrpExternalPrefix = "external:"

// FrpClient 是单台设备或远端机器托管的客户端，空主机标识表示当前设备。
type FrpClient struct {
	ID               string    `json:"id"`
	ServerID         string    `json:"server_id"`
	HostID           string    `json:"host_id"`
	HostName         string    `json:"host_name,omitempty"`
	Name             string    `json:"name"`
	AdminPort        int       `json:"admin_port"`
	AdminUser        string    `json:"admin_user"`
	Version          string    `json:"version"`
	BinPath          string    `json:"bin_path"`
	Extra            string    `json:"extra"`
	Options          string    `json:"-"`
	InstanceKey      string    `json:"instance_key,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	AdminPass        string    `json:"-"`
	ProxyURL         string    `json:"-"`
	SecretUnreadable bool      `json:"secret_unreadable,omitempty"`
}

// IsLocal 无参数，返回客户端是否仅由当前设备运行，无错误。
func (c *FrpClient) IsLocal() bool { return c.HostID == "" }

// FrpProxy 描述客户端的单条隧道。访客用 TargetID 引用提供端，凭据不参与同步。
type FrpProxy struct {
	// Revision 只由本机数据库读取时计算，用于开关条件写入，不保存到表或备份。
	Revision         string    `json:"revision,omitempty"`
	ID               string    `json:"id"`
	ClientID         string    `json:"client_id"`
	Name             string    `json:"name"`
	Type             string    `json:"type"`
	LocalIP          string    `json:"local_ip"`
	LocalPort        int       `json:"local_port"`
	RemotePort       int       `json:"remote_port"`
	Subdomain        string    `json:"subdomain"`
	Enabled          bool      `json:"enabled"`
	Options          string    `json:"options_json,omitempty"`
	FallbackTo       string    `json:"fallback_to,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	SecretKey        string    `json:"secret_key,omitempty"`
	HTTPPass         string    `json:"-"`
	HasHTTPPass      bool      `json:"has_http_pass,omitempty"`
	SecretUnreadable bool      `json:"secret_unreadable,omitempty"`
	TargetID         string    `json:"target_id,omitempty"`
	BindPort         int       `json:"bind_port,omitempty"`
}
