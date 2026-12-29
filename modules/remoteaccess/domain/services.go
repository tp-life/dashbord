package domain

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// AccessRequest 是策略判定领域服务的显式输入。
type AccessRequest struct {
	TargetKind       string
	TargetKey        string
	TargetIP         string
	Protocol         string
	Purpose          string
	ViaServerRelay   bool
	WantFileTransfer bool
	WantAudioOutput  bool
	WantAutoClip     bool
	WantMicrophone   bool
	AuthorizedRoutes []string // 当前网络已批准且可用的子网路由 CIDR 列表
}

// EvaluateAccess 根据本机 AccessPolicy 判定一次远程访问请求是否被允许。
// 任何未明确授权的中转目标或不在已授权路由内的子网地址均会被拒绝。
func EvaluateAccess(policy AccessPolicy, req AccessRequest) error {
	if req.TargetKind == TargetKindSubnet {
		if !IsAddrInRoutes(req.TargetIP, req.AuthorizedRoutes) {
			return fmt.Errorf("%w: 子网目标 %s 未命中当前已授权的可用路由", ErrNoRoute, req.TargetIP)
		}
	}
	if req.ViaServerRelay {
		if !policy.RelayEnabled {
			return fmt.Errorf("%w: 服务器中转默认关闭，请先在「远程访问 · 安全」中明确开启并授权目标与协议", ErrPolicyDenied)
		}
		if !hasRelayGrant(policy.RelayGrants, req.TargetKey, req.Protocol) {
			return fmt.Errorf("%w: 目标 %s 未获得协议 %s 的服务器中转授权", ErrPolicyDenied, req.TargetKey, req.Protocol)
		}
	}
	if (req.Purpose == PurposeFiles || req.Protocol == ProtocolSFTP || req.WantFileTransfer) && !policy.AllowFileTransfer {
		return fmt.Errorf("%w: 本机安全策略已关闭文件传输能力", ErrPolicyDenied)
	}
	if req.WantAutoClip && !policy.AllowAutoClipboard {
		return fmt.Errorf("%w: 自动同步剪贴板默认关闭，请在安全设置中授权", ErrPolicyDenied)
	}
	if req.WantMicrophone && !policy.AllowMicrophone {
		return fmt.Errorf("%w: 麦克风重定向已由本机策略禁用", ErrPolicyDenied)
	}
	return nil
}

func hasRelayGrant(grants []RelayGrant, targetKey, protocol string) bool {
	tk := strings.TrimSpace(targetKey)
	proto := strings.ToLower(strings.TrimSpace(protocol))
	for _, g := range grants {
		if strings.TrimSpace(g.TargetKey) != tk {
			continue
		}
		for _, p := range g.Protocols {
			if strings.ToLower(strings.TrimSpace(p)) == proto {
				return true
			}
		}
	}
	return false
}

// IsAddrInRoutes 判断目标 IP 是否落在当前网络已授权、可用的子网路由 CIDR 列表中。
func IsAddrInRoutes(rawAddr string, routes []string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawAddr))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, r := range routes {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(r))
		if err != nil {
			continue
		}
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// CredentialCheckInput 描述凭据适用性检查的显式输入。
type CredentialCheckInput struct {
	Profile           *ConnectionProfile
	Trust             *TrustRecord
	ObservedHostKeyFP string
	ScopeChanged      bool
	HostBindingChange bool
}

// ValidateCredentialUse 校验档案凭据是否可自动用于本次连接。
// 当节点重装、指纹变化、作用域切换或关联机器变更时，阻断自动使用凭据并要求用户重新核实。
func ValidateCredentialUse(in CredentialCheckInput) error {
	if in.Profile == nil {
		return nil
	}
	if in.Profile.CredentialSealed {
		return ErrCredentialSealed
	}
	if in.ScopeChanged || in.HostBindingChange {
		return ErrCredentialSealed
	}
	if in.Trust != nil && in.Trust.Fingerprint != "" && in.ObservedHostKeyFP != "" && in.Trust.Fingerprint != in.ObservedHostKeyFP {
		return fmt.Errorf("%w: 预期 %s，实际 %s", ErrIdentityChanged, in.Trust.Fingerprint, in.ObservedHostKeyFP)
	}
	return nil
}

// ResumeCheckInput 描述会话续接资格判断的显式输入。
type ResumeCheckInput struct {
	Session              *RemoteSession
	ClientDigest         string
	CurrentAuthGen       string
	CurrentScopeKey      string
	CurrentPolicyVersion int64
	Policy               AccessPolicy
	Now                  time.Time
	ViaServerRelay       bool
	TargetKind           string
	TargetKey            string
	TargetIP             string
	AuthorizedRoutes     []string
}

// CanResumeSession 校验调用方是否具备在有效期内续接指定会话的资格。
// 锁定/注销后登录代次变更，或客户端实例凭证不匹配、超出保留期限、策略撤权或切换网络时一律拒绝。
func CanResumeSession(in ResumeCheckInput) error {
	s := in.Session
	if s == nil {
		return ErrSessionExpired
	}
	if s.State == SessionEnded || s.State == SessionFailed {
		return fmt.Errorf("%w: 会话已结束", ErrSessionExpired)
	}
	if in.ClientDigest == "" || s.ClientDigest == "" || in.ClientDigest != s.ClientDigest {
		return fmt.Errorf("%w: 无法证明当前客户端对该会话的归属", ErrAuthRequired)
	}
	if s.AuthGeneration != "" && in.CurrentAuthGen != "" && s.AuthGeneration != in.CurrentAuthGen {
		// 登录代次变化（例如重新登录）后，仅允许在原保留期限内且通过策略复核的原实例重新签发。
		if s.ResumeDeadline != nil && in.Now.After(*s.ResumeDeadline) {
			return fmt.Errorf("%w: 会话已超过保留期限", ErrSessionExpired)
		}
	}
	if s.ResumeDeadline != nil && in.Now.After(*s.ResumeDeadline) {
		return fmt.Errorf("%w: 会话已超过保留期限", ErrSessionExpired)
	}
	if s.ScopeKey != "" && in.CurrentScopeKey != "" && s.ScopeKey != in.CurrentScopeKey {
		return fmt.Errorf("%w: 当前组网上下文已变化，原会话不可续接", ErrPolicyDenied)
	}
	if err := EvaluateAccess(in.Policy, AccessRequest{
		TargetKind:       in.TargetKind,
		TargetKey:        in.TargetKey,
		TargetIP:         in.TargetIP,
		Protocol:         s.Protocol,
		Purpose:          s.Purpose,
		ViaServerRelay:   in.ViaServerRelay,
		AuthorizedRoutes: in.AuthorizedRoutes,
	}); err != nil {
		return err
	}
	return nil
}

// BuiltinQuickCommands 返回首版内置的只读诊断快捷命令模板（系统、Docker、网络）。
func BuiltinQuickCommands() []QuickCommand {
	return []QuickCommand{
		{
			ID:          BuiltinCommandSyncID("sys.disk_mem"),
			BuiltinKey:  "sys.disk_mem",
			Name:        "磁盘与内存概览",
			GroupName:   "系统诊断",
			Template:    "df -h && (free -h 2>/dev/null || vm_stat | head -n 6)",
			Description: "查看挂载磁盘占用与内存使用情况（只读）",
			OSFilter:    "all",
			SortOrder:   10,
			ReadOnly:    true,
		},
		{
			ID:          BuiltinCommandSyncID("sys.ports"),
			BuiltinKey:  "sys.ports",
			Name:        "监听端口列表",
			GroupName:   "网络诊断",
			Template:    "ss -tlnp 2>/dev/null || lsof -nP -iTCP -sTCP:LISTEN",
			Description: "列出当前正在监听的 TCP 端口（只读）",
			OSFilter:    "all",
			SortOrder:   20,
			ReadOnly:    true,
		},
		{
			ID:          BuiltinCommandSyncID("sys.systemd_failed"),
			BuiltinKey:  "sys.systemd_failed",
			Name:        "异常系统服务",
			GroupName:   "系统诊断",
			Template:    "systemctl --failed --no-pager 2>/dev/null || launchctl list | awk 'NR==1 || ($2 != \"0\" && $2 != \"-\")'",
			Description: "检查失败的 systemd 单元或 launchd 任务（只读）",
			OSFilter:    "all",
			SortOrder:   30,
			ReadOnly:    true,
		},
		{
			ID:          BuiltinCommandSyncID("docker.ps"),
			BuiltinKey:  "docker.ps",
			Name:        "Docker 容器状态",
			GroupName:   "Docker",
			Template:    "docker ps -a --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}'",
			Description: "查看所有 Docker 容器运行状态与端口映射（只读）",
			OSFilter:    "all",
			SortOrder:   40,
			ReadOnly:    true,
		},
		{
			ID:          BuiltinCommandSyncID("docker.logs"),
			BuiltinKey:  "docker.logs",
			Name:        "查看容器近期日志",
			GroupName:   "Docker",
			Template:    "docker logs --tail {{lines}} {{container}}",
			Description: "查看指定容器最近日志，运行时填入容器名与行数（只读）",
			OSFilter:    "all",
			SortOrder:   50,
			ReadOnly:    true,
			Placeholders: []CommandPlaceholder{
				{Key: "container", Label: "容器名称"},
				{Key: "lines", Label: "日志行数", DefaultValue: "100"},
			},
		},
		{
			ID:          BuiltinCommandSyncID("net.tailscale_status"),
			BuiltinKey:  "net.tailscale_status",
			Name:        "Tailscale 状态与路由",
			GroupName:   "网络诊断",
			Template:    "tailscale status",
			Description: "查看目标节点上的 Tailscale 连接状态（只读）",
			OSFilter:    "all",
			SortOrder:   60,
			ReadOnly:    true,
		},
		{
			ID:          BuiltinCommandSyncID("sys.journal_tail"),
			BuiltinKey:  "sys.journal_tail",
			Name:        "查看服务日志",
			GroupName:   "系统诊断",
			Template:    "journalctl -u {{service}} -n {{lines}} --no-pager",
			Description: "按服务名查看最近 systemd 日志（只读）",
			OSFilter:    "linux",
			SortOrder:   70,
			ReadOnly:    true,
			Placeholders: []CommandPlaceholder{
				{Key: "service", Label: "服务名称"},
				{Key: "lines", Label: "日志行数", DefaultValue: "80"},
			},
		},
	}
}
