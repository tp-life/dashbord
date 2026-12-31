// 部署主机的静态档案、巡检快照和编辑输入。连接基础库只接收执行时创建的独立参数。
package deploymodel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"dashbord/modules/hostkit/model"
)

// InstalledTools 记录最近一次主机巡检的工具清单，仅作本机展示，不进入同步载荷。
type InstalledTools struct {
	Caddy  bool `json:"caddy"`
	Docker bool `json:"docker"`
	Node   bool `json:"node"`
	Python bool `json:"python"`
	UV     bool `json:"uv"`
	Rsync  bool `json:"rsync"`
	Nginx  bool `json:"nginx"`
	// 安装状态独立于是否已加入网络。
	Tailscale bool `json:"tailscale"`
}

// ComponentStatus 是组件的运行快照，不携带完整配置和凭据。
type ComponentStatus struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Managed   bool   `json:"managed,omitempty"`
	Version   string `json:"version,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// HostComponents 仅保存最近一次可用的组件状态，缺席的提供者不能把历史结果清空。
type HostComponents struct {
	Tailscale ComponentStatus `json:"tailscale"`
	Headscale ComponentStatus `json:"headscale"`
	Frps      ComponentStatus `json:"frps"`
	Frpc      ComponentStatus `json:"frpc"`
	ProxyNode ComponentStatus `json:"proxynode"`
}

// InspectionRoute 保存地址以外的连接范围，不含密码、私钥或本机路径。仅用于核对运行证据归属。
type InspectionRoute struct {
	Port                 int
	Username, JumpHostID string
	ViaProxy             bool
}

// InspectionRoute 无参数，返回本机巡检路径的可比较副本，无错误。运行指标和显示名称变化不影响路径。
func (h *Host) InspectionRoute() InspectionRoute {
	return InspectionRoute{Port: h.Port, Username: h.Username, JumpHostID: h.JumpHostID, ViaProxy: h.ViaProxy}
}

// InspectionKey 无参数，返回当前主机与全部跳板的公开连接路径摘要。链路不完整或编码失败时返回空串。
// 此值只用于页面比对，不能代替身份认证。排除密码、密钥、磁盘路径和巡检时间，不写数据库或同步载荷。
func (h *Host) InspectionKey() string {
	if h == nil || h.ID == "" || h.JumpUnavailable {
		return ""
	}
	type endpoint struct {
		ID, Address, Fingerprint string
		Route                    InspectionRoute
	}
	// 跳板从最外层排到目标的上一跳。逐一检查引用，可以拒绝缺段、逆序以及误用未展开的主机档案。
	route := make([]endpoint, 0, len(h.JumpChain)+1)
	previous := ""
	for _, node := range h.JumpChain {
		if node == nil || node.ID == "" || node.JumpHostID != previous {
			return ""
		}
		route = append(route, endpoint{node.ID, node.Host, node.HostKeyFP, node.InspectionRoute()})
		previous = node.ID
	}
	if h.JumpHostID != previous {
		return ""
	}
	route = append(route, endpoint{h.ID, h.Host, h.HostKeyFP, h.InspectionRoute()})
	raw, err := json.Marshal(route)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// Host 是部署主机档案。静态配置由 hosts 适配器导出，连接凭据、路径覆盖及巡检结果各自遵循同步策略。
type Host struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	GroupName         string `json:"group_name"`
	Host              string `json:"host"`
	Port              int    `json:"port"`
	Username          string `json:"username"`
	AuthType          string `json:"auth_type"`
	KeyPath           string `json:"key_path"`
	SSHKeyID          string `json:"ssh_key_id"`
	SSHKeyName        string `json:"ssh_key_name,omitempty"`
	LocalKeyPath      string `json:"local_key_path,omitempty"`
	KeyFileMissing    bool   `json:"key_file_missing,omitempty"`
	UseSSHPassForSudo bool   `json:"use_ssh_pass_for_sudo"`
	// JumpUnavailable 仅用于提示当前跳板链不完整，不进入主机同步载荷。
	JumpUnavailable  bool           `json:"jump_unavailable,omitempty"`
	JumpHostID       string         `json:"jump_host_id"`
	JumpHostName     string         `json:"jump_host_name,omitempty"`
	ViaProxy         bool           `json:"via_proxy"`
	HostKeyFP        string         `json:"host_key_fp"`
	HasPassword      bool           `json:"has_password"`
	HasKeyContent    bool           `json:"has_key_content"`
	HasSudoPassword  bool           `json:"has_sudo_password"`
	OSInfo           string         `json:"os_info"`
	OSFamily         string         `json:"os_family"`
	Arch             string         `json:"arch"`
	LastBootTime     string         `json:"last_boot_time"`
	PreviousBootTime string         `json:"previous_boot_time"`
	RebootedRecently bool           `json:"rebooted_recently"`
	UptimeText       string         `json:"uptime_text"`
	CPUUsage         float64        `json:"cpu_usage"`
	MemUsage         float64        `json:"mem_usage"`
	DiskUsage        float64        `json:"disk_usage"`
	InstalledTools   InstalledTools `json:"installed_tools"`
	Components       HostComponents `json:"components"`
	TailscaleIPs     []string       `json:"tailscale_ips"`
	Status           string         `json:"status"`
	LastError        string         `json:"last_error"`
	LastCheckedAt    *time.Time     `json:"last_checked_at"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`

	Password             string `json:"-"`
	KeyContent           string `json:"-"`
	ManagedKeyPassphrase string `json:"-"`
	SudoPassword         string `json:"-"`
	// 本机仅携带按次请求认证的函数，不持有明文。远端和跳板连接不得调用该端口。
	LocalSudo     model.LocalSudoSource `json:"-"`
	JumpChain     []*Host               `json:"-"`
	SaveHostKeyFP func(fp string) error `json:"-"`
}

// HostInput 保留既有表单字段。空密码表示保留旧值，显式清除必须由独立标记表达。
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

	ClearPassword     bool   `json:"clear_password,omitempty"`
	ClearSudoPassword bool   `json:"clear_sudo_password,omitempty"`
	UseSSHPassForSudo bool   `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string `json:"jump_host_id"`
	ViaProxy          bool   `json:"via_proxy"`
}

// IsDarwin 无参数，返回目标是否为苹果系统。空主机或未探测时返回否，无错误。
func (h *Host) IsDarwin() bool { return h != nil && h.OSFamily == model.OSDarwin }

// TargetOS 无参数，返回构建使用的操作系统，兼容未探测的 Linux 主机，无错误。
func (h *Host) TargetOS() string {
	if h.IsDarwin() {
		return "darwin"
	}
	return "linux"
}

// TargetPlatform 无参数，返回兼容旧产物的目标平台键，架构未知时按通用库默认值处理，无错误。
func (h *Host) TargetPlatform() string {
	arch := h.Arch
	if arch == "" {
		arch = "amd64"
	}
	return model.JoinPlatform(h.TargetOS(), arch)
}

// LocalHost 接收 source（本机认证端口），返回虚拟主机，不读取口令、不写入存储，无错误。
// 该目标不进入主机列表和备份，执行器在真正需要提权时才解析输入。
func LocalHost(source model.LocalSudoSource) *Host {
	t := model.LocalHost()
	return &Host{ID: t.ID, Name: t.Name, GroupName: "本机", Host: t.Host, Username: t.Username,
		OSInfo: t.OSInfo, OSFamily: t.OSFamily, Arch: t.Arch, Status: "online", LocalSudo: source}
}

// endpoint 无参数，返回单跳 SSH 参数。空引用保持为空，不复制运行状态、菜单和探测结果，不产生错误。
func (h *Host) endpoint() *model.Host {
	if h == nil {
		return nil
	}
	// 仅本机目标携带执行期端口，远端和跳板只使用自身的连接数据。
	if model.IsLocalHostID(h.ID) {
		return &model.Host{ID: h.ID, Name: h.Name, Host: h.Host, Username: h.Username,
			OSInfo: h.OSInfo, OSFamily: h.OSFamily, Arch: h.Arch, LocalSudo: h.LocalSudo}
	}
	return &model.Host{
		ID:                   h.ID,
		Name:                 h.Name,
		Host:                 h.Host,
		Port:                 h.Port,
		Username:             h.Username,
		AuthType:             h.AuthType,
		KeyPath:              h.KeyPath,
		SSHKeyID:             h.SSHKeyID,
		LocalKeyPath:         h.LocalKeyPath,
		UseSSHPassForSudo:    h.UseSSHPassForSudo,
		JumpHostID:           h.JumpHostID,
		ViaProxy:             h.ViaProxy,
		HostKeyFP:            h.HostKeyFP,
		OSInfo:               h.OSInfo,
		OSFamily:             h.OSFamily,
		Arch:                 h.Arch,
		UpdatedAt:            h.UpdatedAt,
		Password:             h.Password,
		KeyContent:           h.KeyContent,
		ManagedKeyPassphrase: h.ManagedKeyPassphrase,
		SudoPassword:         h.SudoPassword,
		SaveHostKeyFP:        h.SaveHostKeyFP,
	}
}

// EffectiveSudoPassword 无参数，返回当前目标可用的提权密码，未设置时返回空串，无错误。
// 直接复用拨号端的选择规则，不解析跳板，确保巡检提示与实际提权方式一致。
func (h *Host) EffectiveSudoPassword() string { return h.endpoint().EffectiveSudoPassword() }

// Connection 无参数，返回当前档案的独立拨号快照，空档案返回 nil，无错误。
// 仓储已按最外层到目标排列跳板。仅复制一层，防止重复展开嵌套链或让连接池的指纹更新污染正在展示的档案。
func (h *Host) Connection() *model.Host {
	target := h.endpoint()
	if target == nil || model.IsLocalHostID(target.ID) {
		return target
	}
	for _, hop := range h.JumpChain {
		// 连接校验由拨号层处理。保留非法跳板以便拒绝，不能默默删去跳板改成直连。
		endpoint := hop.endpoint()
		if endpoint != nil {
			endpoint.LocalSudo = nil
		}
		target.JumpChain = append(target.JumpChain, endpoint)
	}
	return target
}
