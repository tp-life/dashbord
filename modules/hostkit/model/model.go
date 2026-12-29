// Package model 只保留主机连接和平台识别所需的通用数据，主机档案、实例与产物由部署模块定义。
package model

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotFound 表示按标识未找到记录。
var ErrNotFound = errors.New("not found")

// LocalHostID 是运行当前进程的虚拟目标标识，只在内存中合成，不写入同步表。
const LocalHostID = "__local__"

// IsLocalHostID 接收 id（目标标识），返回是否为当前机器，空值返回否，无错误。
func IsLocalHostID(id string) bool {
	return trimSpace(id) == LocalHostID
}

// ExpandLocalPath 接收 p（本机路径），展开开头的用户主目录缩写。无法读取主目录时返回原值。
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

// Host 是仅供 SSH 和本机执行器使用的连接参数，不表示可持久化的主机档案。
// 凭据、跳板链和指纹写入回调仅在当前进程使用。禁止将任何字段通过 JSON 传给页面或同步引擎。
type Host struct {
	ID                   string                `json:"-"`
	Name                 string                `json:"-"`
	Host                 string                `json:"-"`
	Port                 int                   `json:"-"`
	Username             string                `json:"-"`
	AuthType             string                `json:"-"`
	KeyPath              string                `json:"-"`
	SSHKeyID             string                `json:"-"`
	LocalKeyPath         string                `json:"-"`
	UseSSHPassForSudo    bool                  `json:"-"`
	JumpHostID           string                `json:"-"`
	ViaProxy             bool                  `json:"-"`
	HostKeyFP            string                `json:"-"`
	OSInfo               string                `json:"-"`
	OSFamily             string                `json:"-"`
	Arch                 string                `json:"-"`
	UpdatedAt            time.Time             `json:"-"`
	Password             string                `json:"-"`
	KeyContent           string                `json:"-"`
	ManagedKeyPassphrase string                `json:"-"`
	SudoPassword         string                `json:"-"`
	JumpChain            []*Host               `json:"-"`
	SaveHostKeyFP        func(fp string) error `json:"-"`
}

// EffectiveSudoPassword 无参数，优先返回专用提权密码，仅在明确允许时复用登录密码，无可用凭据时返回空串。
func (h *Host) EffectiveSudoPassword() string {
	if h.SudoPassword != "" {
		return h.SudoPassword
	}
	if h.UseSSHPassForSudo && h.AuthType == "password" {
		return h.Password
	}
	return ""
}

// OS families detected by the host probe. Linux distributions are grouped by their package manager
// lineage; anything systemd-based that is not recognised falls back to OSLinux.
const (
	OSDebian = "debian"
	OSRHEL   = "rhel"
	OSArch   = "arch"
	OSSUSE   = "suse"
	OSAlpine = "alpine"
	OSLinux  = "linux"
	OSDarwin = "darwin"
)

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
