// Package repository 定义项目可以保存、展示和跨设备传递的仓库身份，不负责执行 Git 命令。
package repository

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// SCP 风格地址允许 SSH 别名；盘符、路径分隔符和远程助手的双冒号不能当作主机。
var scpRemote = regexp.MustCompile(`^(?:[a-zA-Z0-9._-]+@)?(?:[a-zA-Z0-9._-]+|\[[0-9a-fA-F:]+\]):[^:].*$`)

// PortableRemote 从 raw（string，Git 展开后或历史记录中的地址）提取可携带的远端地址。
// 返回 string。无法可信解析、协议不支持或仅指向本机时返回空串，不抛错或回显原文。
func PortableRemote(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return ""
	}
	// 查询、片段可能带签名或令牌，不逐个猜测参数名。即使允许同步凭据也不保留这些内容。
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if !strings.Contains(raw, "://") {
		// 缺少双斜线的协议地址容易被误判为 SSH 别名，尤其是包含认证信息的残缺地址。
		host, path, _ := strings.Cut(raw, ":")
		switch strings.ToLower(host) {
		case "file", "http", "https", "ssh", "git+ssh", "ssh+git":
			return ""
		}
		if !scpRemote.MatchString(raw) || len(host) == 1 || strings.Contains(path, "@") {
			return ""
		}
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	switch u.Scheme {
	case "https", "http", "git":
		u.User = nil
	case "ssh", "git+ssh", "ssh+git":
		// SSH 用户名决定实际登录身份，保留它但不保留密码。
		if u.User != nil {
			u.User = url.User(u.User.Username())
		}
	default:
		return ""
	}
	return u.String()
}

// GitHubSlug 只接受 GitHub 的所有者与仓库名，兼容旧地址派生出的后缀和参数。
// 参数 raw（string）是旧字段或用户输入。返回规范化的 string，无法识别时返回空串，无异常。
func GitHubSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	// 允许常见的 GitHub SSH 地址和 HTTPS 链接。裸路径不能去掉前导斜线冒充仓库名。
	if strings.HasPrefix(strings.ToLower(raw), "git@github.com:") {
		raw = raw[len("git@github.com:"):]
	} else if strings.Contains(raw, "://") {
		u, err := url.Parse(PortableRemote(raw))
		if err != nil || !(strings.EqualFold(u.Hostname(), "github.com") || strings.EqualFold(u.Hostname(), "www.github.com")) {
			return ""
		}
		raw = strings.TrimPrefix(u.Path, "/")
	}
	slug := strings.TrimSuffix(strings.TrimRight(raw, "/"), ".git")
	if !githubSlug.MatchString(slug) || strings.HasSuffix(slug, "/.") || strings.HasSuffix(slug, "/..") {
		return ""
	}
	return slug
}

// 限制为两段仓库标识，避免把用户信息、本机目录或查询片段误用为平台接口路径。
var githubSlug = regexp.MustCompile(`^[a-zA-Z0-9_-]+/[a-zA-Z0-9._-]+$`)
