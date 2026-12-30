// 远端关联只描述仓库身份。解析、查重和版本判断都不读取本机 SSH 配置，也不依赖网络或数据库。
package repository

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Binding 保存可携带的克隆地址及从同一输入派生的平台标识。比较键只在本次操作内使用。
type Binding struct {
	Remote string
	GitHub string
	key    string
}

var (
	ErrInvalidBinding      = errors.New("请填写完整的远端仓库地址，去掉密码、令牌、查询参数和片段")
	ErrBindingChanged      = errors.New("项目版本、路径或仓库已变更，请刷新后重新选择")
	ErrDifferentRepository = errors.New("所选仓库与项目关联的远端不一致，请核对仓库地址")
)

// ParseBinding 接收 raw（string，用户输入或已有仓库地址），返回 Binding 和格式错误。
// 手动关联不能静默裁掉凭据或签名，否则会让用户误以为本机已保存认证资料。错误不携带输入。
func ParseBinding(raw string) (Binding, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, "?#") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 || strings.HasPrefix(raw, "-") {
		return Binding{}, ErrInvalidBinding
	}
	remote := PortableRemote(raw)
	if remote == "" {
		return Binding{}, ErrInvalidBinding
	}
	var host, path, port string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
			return Binding{}, ErrInvalidBinding
		}
		if u.User != nil {
			user := u.User.Username()
			_, password := u.User.Password()
			if password || u.Scheme != "ssh" || user == "" || strings.HasPrefix(user, "-") ||
				strings.ContainsAny(user, "@:/\\") || strings.IndexFunc(user, unicode.IsControl) >= 0 || strings.IndexFunc(user, unicode.IsSpace) >= 0 {
				return Binding{}, ErrInvalidBinding
			}
		}
		host, path, port = u.Hostname(), u.Path, u.Port()
		// 默认端口与省略端口等价。保留自建实例的非标准端口，防止同名项目在不同实例之间误匹配。
		if port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 {
				return Binding{}, ErrInvalidBinding
			}
			port = strconv.Itoa(int(n))
			if port == map[string]string{"https": "443", "http": "80", "ssh": "22", "git": "9418"}[u.Scheme] {
				port = ""
			}
		}
	} else {
		// SCP 写法中主机可能带有 SSH 用户名，比较时用户名不代表仓库归属。
		host, path, _ = strings.Cut(raw, ":")
		if _, h, ok := strings.Cut(host, "@"); ok {
			host = h
		}
	}
	host = strings.ToLower(host)
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(path, "\\?#") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return Binding{}, ErrInvalidBinding
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return Binding{}, ErrInvalidBinding
		}
	}
	ref := Binding{Remote: remote, key: host + "\x00" + port + "\x00" + path}
	// 只有明确的公共平台域名才能派生协作目标。自建服务允许多级命名空间并保留路径大小写。
	if host == "github.com" || host == "www.github.com" || host == "ssh.github.com" {
		if port != "" && !(host == "ssh.github.com" && port == "443") || !githubSlug.MatchString(path) {
			return Binding{}, ErrInvalidBinding
		}
		ref.GitHub = path
		ref.key = "github.com\x00\x00" + strings.ToLower(path)
	}
	return ref, nil
}

// Matches 接收 remote、slug（string，另一项目的便携地址和历史平台标识），返回是否指向同一仓库。
// 历史记录可能仅有平台标识，地址无法解析时仍可据此识别。无异常，不把两个空值当成匹配。
func (b Binding) Matches(remote, slug string) bool {
	other, err := ParseBinding(remote)
	return err == nil && b.key == other.key || b.GitHub != "" && strings.EqualFold(b.GitHub, GitHubSlug(slug))
}

// CheckTarget 接收 expected、actual（time.Time，原始与当前版本）、archived（bool）和 local、remote、slug
// （string，当前绑定）。空项目才允许初次关联，返回冲突错误或 nil。既有绑定只能通过独立的换绑流程修改。
func CheckTarget(expected, actual time.Time, archived bool, local, remote, slug string) error {
	if expected.IsZero() || !actual.Equal(expected) || archived || local != "" || remote != "" || slug != "" {
		return ErrBindingChanged
	}
	return nil
}

// CheckCheckout 核对 remote、slug（string，原有仓库）与 candidate、resolved（string，准备绑定的地址和可信平台标识）。
// 返回不匹配错误或 nil。空项目允许本机目录，已有仓库允许同地址、同仓库协议切换及本机已解析的 GitHub 别名。
func CheckCheckout(remote, slug, candidate, resolved string) error {
	if remote == "" && slug == "" || remote != "" && remote == candidate {
		return nil
	}
	if remote == "" && slug != "" {
		remote = "https://github.com/" + slug + ".git"
	}
	ref, err := ParseBinding(remote)
	if err == nil && ref.Matches(candidate, resolved) {
		return nil
	}
	return ErrDifferentRepository
}
