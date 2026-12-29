// 部署菜单偏好归主机档案所有，连接器状态仅用于当前设备的显示判断。
package deploymodel

import "strings"

// HostExtensionKeys 按默认显示顺序定义允许编辑的主机扩展。
var HostExtensionKeys = []string{"tailscale", "headscale", "frps", "frpc", "proxynode"}

// HostExtensionConnectors 将扩展映射到跟随的连接器，空值表示内置扩展。
var HostExtensionConnectors = map[string]string{
	"tailscale": "tailscale",
	"headscale": "tailscale",
	"frps":      "",
	"frpc":      "",
	"proxynode": "proxyd",
}

// KnownHostBuiltinActions 列出允许固定到主机菜单的操作。
var KnownHostBuiltinActions = map[string]bool{
	"workbench.ops":        true,
	"workbench.sftp":       true,
	"workbench.extensions": true,
	"workbench.shortcuts":  true,
	"ssh.copy":             true,
	"init":                 true,
}

// HostActionsPrefs 保存扩展可见性、显示顺序和固定操作。
type HostActionsPrefs struct {
	Extensions     map[string]string `json:"extensions"`
	ExtensionOrder []string          `json:"extension_order"`
	PinnedBuiltin  []string          `json:"pinned_builtin"`
}

// HostActionsSettings 合并用户选择与实时状态，只有偏好进入同步载荷。
type HostActionsSettings struct {
	Prefs               HostActionsPrefs `json:"prefs"`
	ConnectorStates     map[string]bool  `json:"connector_states"`
	EffectiveExtensions map[string]bool  `json:"effective_extensions"`
}

// DefaultHostActionsPrefs 无参数，返回独立的初始偏好副本，无错误。
func DefaultHostActionsPrefs() HostActionsPrefs {
	ext := make(map[string]string, len(HostExtensionKeys))
	for _, k := range HostExtensionKeys {
		ext[k] = "auto"
	}
	order := append([]string(nil), HostExtensionKeys...)
	return HostActionsPrefs{
		Extensions:     ext,
		ExtensionOrder: order,
		PinnedBuiltin:  []string{"workbench.ops", "workbench.sftp", "ssh.copy"},
	}
}

// NormalizeHostActionsPrefs 接收 in（原始偏好），过滤无效项并补全缺省顺序。返回规范化副本，显式空列表表示不固定任何操作，无错误。
func NormalizeHostActionsPrefs(in HostActionsPrefs) HostActionsPrefs {
	out := HostActionsPrefs{
		Extensions:     make(map[string]string, len(HostExtensionKeys)),
		ExtensionOrder: make([]string, 0, len(HostExtensionKeys)),
		PinnedBuiltin:  make([]string, 0, len(in.PinnedBuiltin)),
	}
	for _, k := range HostExtensionKeys {
		mode := strings.ToLower(strings.TrimSpace(in.Extensions[k]))
		switch mode {
		case "auto", "show", "hide":
			out.Extensions[k] = mode
		default:
			out.Extensions[k] = "auto"
		}
	}

	seenOrder := make(map[string]bool, len(HostExtensionKeys))
	for _, k := range in.ExtensionOrder {
		k = strings.ToLower(strings.TrimSpace(k))
		if _, ok := HostExtensionConnectors[k]; ok && !seenOrder[k] {
			seenOrder[k] = true
			out.ExtensionOrder = append(out.ExtensionOrder, k)
		}
	}
	for _, k := range HostExtensionKeys {
		if !seenOrder[k] {
			out.ExtensionOrder = append(out.ExtensionOrder, k)
		}
	}

	// 旧数据缺失固定列表时才补默认值，保留用户主动清空的结果。
	if in.PinnedBuiltin == nil {
		out.PinnedBuiltin = append([]string(nil), DefaultHostActionsPrefs().PinnedBuiltin...)
	} else {
		seenPin := make(map[string]bool, len(in.PinnedBuiltin))
		for _, id := range in.PinnedBuiltin {
			id = strings.TrimSpace(id)
			if KnownHostBuiltinActions[id] && !seenPin[id] {
				seenPin[id] = true
				out.PinnedBuiltin = append(out.PinnedBuiltin, id)
			}
		}
	}
	return out
}

// ResolveHostExtensionVisibility 接收 prefs（偏好）和 connectorStates（连接器状态表），返回各扩展可见性。内置扩展默认展示，跟随连接器的扩展缺少状态时关闭，无错误。
func ResolveHostExtensionVisibility(prefs HostActionsPrefs, connectorStates map[string]bool) map[string]bool {
	norm := NormalizeHostActionsPrefs(prefs)
	res := make(map[string]bool, len(HostExtensionKeys))
	for _, k := range HostExtensionKeys {
		switch norm.Extensions[k] {
		case "show":
			res[k] = true
		case "hide":
			res[k] = false
		default:
			connID := HostExtensionConnectors[k]
			if connID == "" {
				res[k] = true
			} else {
				res[k] = connectorStates[connID]
			}
		}
	}
	return res
}
