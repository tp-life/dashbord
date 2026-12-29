// Package disclosure 定义单次项目助手可以选择的仓库相对路径，不依赖工作区、Git 或传输协议。
package disclosure

import (
	"strings"
	"unicode"

	"dashbord/modules/hostkit/safetext"
)

// AllowedPath 接受 Git 返回的相对文件名（string），返回是否可列出并由用户选择，无异常。
// 路径不做清洗替换，以免多个不同的真实文件被折叠为同一个可授权的显示名称。
func AllowedPath(name string) bool {
	if len(name) > 256 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 || safetext.Clean(name) != name {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return false
		}
		switch strings.SplitN(part, ".", 2)[0] {
		case "env", "keys", "auth", "netrc", "kubeconfig", "keystore", "cert", "certs", "id_dsa", "config", "settings":
			return false
		}
	}
	return true
}
