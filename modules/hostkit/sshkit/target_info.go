// 目标机的通用平台与公网地址探测，不依赖任何业务模块的配置。
package sshkit

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"dashbord/modules/hostkit/model"
)

// 共享运营商地址不是公网可达地址，不能用于外部客户端或公共域名。
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// IsPublicIP 接收 s（地址字符串），返回是否为公网单播地址。解析失败时返回否。
func IsPublicIP(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}

// PickPublicAddress 按 address（主机地址）、override（指定目标）和 detect（探测函数）选择公网地址。
// 调用方先校验手动值。已有公网地址时不访问外部探测服务，返回目标、来源与探测错误。
func PickPublicAddress(address, override string, detect func() (string, error)) (ip, how string, err error) {
	if o := strings.TrimSpace(override); o != "" {
		return o, "手动指定", nil
	}
	if addr := strings.TrimSpace(address); IsPublicIP(addr) {
		return addr, "机器地址", nil
	}
	detected, err := detect()
	if err != nil {
		return "", "", fmt.Errorf("机器地址 %s 不是公网 IP，自动探测目标机器公网 IP 失败: %w；可在「解析目标 IP」中手动填写", address, err)
	}
	return detected, "自动探测的目标机器公网出口 IP", nil
}

// 优先探测 IPv4，按顺序尝试多个公网回显服务。每次最多八秒，避免单一服务不可达时无限阻塞。
const detectPublicIPScript = `get() { if command -v curl >/dev/null 2>&1; then curl -fsS --max-time 8 "$@" 2>/dev/null; elif command -v wget >/dev/null 2>&1; then shift; wget -qO- -T 8 "$@" 2>/dev/null; fi; }
ip="$(get -4 https://1.1.1.1/cdn-cgi/trace | sed -n 's/^ip=//p')"
[ -n "$ip" ] || ip="$(get -4 https://api.ipify.org)"
[ -n "$ip" ] || ip="$(get -4 https://ifconfig.me)"
[ -n "$ip" ] || ip="$(get -6 https://[2606:4700:4700::1111]/cdn-cgi/trace | sed -n 's/^ip=//p')"
printf '%s' "$ip"`

// DetectPublicIP 使用 client（SSH 客户端）查询远端出口，返回已校验的公网 IP 或命令、网络和格式错误。
func DetectPublicIP(client *Client) (string, error) {
	out, err := client.Run(detectPublicIPScript)
	ip := strings.TrimSpace(out)
	if err != nil && ip == "" {
		return "", fmt.Errorf("探测命令执行失败: %w", err)
	}
	if !IsPublicIP(ip) {
		if ip == "" {
			return "", errors.New("目标机器无法访问外网 IP 查询服务（1.1.1.1 / ipify / ifconfig.me）")
		}
		return "", fmt.Errorf("探测结果不是有效公网 IP: %q", ip)
	}
	return ip, nil
}

// HostRunner 只暴露当前主机和只读平台探测需要的命令接口。
type HostRunner interface {
	Host() *model.Host
	Run(cmd string) (string, error)
}

// IsDarwinHost 接收 c（目标连接），返回是否为苹果系统。未巡检的主机才补查平台，命令失败按未识别处理。
func IsDarwinHost(c HostRunner) bool {
	if h := c.Host(); h != nil && h.OSFamily != "" {
		return h.IsDarwin()
	}
	out, _ := c.Run("uname -s")
	return strings.TrimSpace(out) == "Darwin"
}
