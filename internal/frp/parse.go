package frp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"
)

// ServerSettings are the parts of an existing frps configuration Dashbord needs to adopt it.
type ServerSettings struct {
	Format        string `json:"format"` // toml | ini | yaml | json
	BindPort      int    `json:"bind_port"`
	AuthMethod    string `json:"auth_method"` // token | oidc | ""
	Token         string `json:"-"`
	HasToken      bool   `json:"has_token"`
	SubdomainHost string `json:"subdomain_host"`
	VhostHTTPPort int    `json:"vhost_http_port"`
	AllowPorts    string `json:"allow_ports"`    // single range "a-b" or "" (see Warnings)
	DashboardAddr string `json:"dashboard_addr"` // "" when the web API is disabled
	DashboardPort int    `json:"dashboard_port"`
	DashboardUser string `json:"dashboard_user"`
	DashboardPass string `json:"-"`
	// Warnings lists things Dashbord cannot represent (multiple port ranges, oidc auth...).
	Warnings []string `json:"warnings,omitempty"`
}

// ConfigFormat infers the config format from a file name.
func ConfigFormat(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".ini":
		return "ini"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	}
	return "toml"
}

// ParseServerConfig reads an frps config of any format frp supports (v1 TOML/YAML/JSON or legacy INI).
func ParseServerConfig(format, content string) (*ServerSettings, error) {
	if format == "ini" {
		return parseServerINI(content), nil
	}
	m := map[string]any{}
	var err error
	switch format {
	case "yaml":
		err = yaml.Unmarshal([]byte(content), &m)
	case "json":
		err = json.Unmarshal([]byte(content), &m)
	default:
		format = "toml"
		_, err = toml.Decode(content, &m)
	}
	if err != nil {
		return nil, fmt.Errorf("无法解析 %s 配置: %w", format, err)
	}
	st := &ServerSettings{Format: format}
	st.BindPort = intAt(m, "bindPort")
	if st.BindPort == 0 {
		st.BindPort = 7000
	}
	st.AuthMethod = strAt(m, "auth", "method")
	if st.AuthMethod == "" {
		st.AuthMethod = "token"
	}
	st.Token = strAt(m, "auth", "token")
	st.SubdomainHost = strAt(m, "subDomainHost")
	st.VhostHTTPPort = intAt(m, "vhostHTTPPort")
	st.DashboardPort = intAt(m, "webServer", "port")
	if st.DashboardPort > 0 {
		st.DashboardAddr = strAt(m, "webServer", "addr")
		if st.DashboardAddr == "" {
			st.DashboardAddr = "127.0.0.1"
		}
		st.DashboardUser = strAt(m, "webServer", "user")
		st.DashboardPass = strAt(m, "webServer", "password")
	}
	var ranges []PortRange
	if arr, ok := at(m, "allowPorts").([]any); ok {
		for _, it := range arr {
			r, _ := it.(map[string]any)
			if r == nil {
				continue
			}
			if single := toInt(r["single"]); single > 0 {
				ranges = append(ranges, PortRange{single, single})
			} else if a, b := toInt(r["start"]), toInt(r["end"]); a > 0 && b >= a {
				ranges = append(ranges, PortRange{a, b})
			}
		}
	}
	st.setRanges(ranges)
	st.finish()
	return st, nil
}

func parseServerINI(content string) *ServerSettings {
	common := map[string]string{}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if section != "common" {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			common[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	atoi := func(k string) int { n, _ := strconv.Atoi(common[k]); return n }
	st := &ServerSettings{Format: "ini", BindPort: atoi("bind_port"), Token: common["token"], SubdomainHost: common["subdomain_host"],
		VhostHTTPPort: atoi("vhost_http_port"), AuthMethod: common["authentication_method"]}
	if st.BindPort == 0 {
		st.BindPort = 7000
	}
	if st.AuthMethod == "" {
		st.AuthMethod = "token"
	}
	if st.DashboardPort = atoi("dashboard_port"); st.DashboardPort > 0 {
		st.DashboardAddr = common["dashboard_addr"]
		if st.DashboardAddr == "" {
			st.DashboardAddr = "0.0.0.0"
		}
		st.DashboardUser, st.DashboardPass = common["dashboard_user"], common["dashboard_pwd"]
	}
	var ranges []PortRange
	for _, part := range strings.Split(common["allow_ports"], ",") {
		if r, err := ParsePortRange(part); err == nil && r != nil {
			ranges = append(ranges, *r)
		}
	}
	st.setRanges(ranges)
	st.finish()
	return st
}

func (st *ServerSettings) setRanges(ranges []PortRange) {
	switch len(ranges) {
	case 0:
	case 1:
		st.AllowPorts = fmt.Sprintf("%d-%d", ranges[0].Start, ranges[0].End)
	default:
		sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
		st.Warnings = append(st.Warnings, fmt.Sprintf("服务端配置了 %d 段允许端口，Dashbord 不在本地校验远程端口，超出范围时由 frps 拒绝", len(ranges)))
	}
}

func (st *ServerSettings) finish() {
	st.HasToken = st.Token != ""
	if st.AuthMethod != "token" {
		st.Warnings = append(st.Warnings, "服务端使用 "+st.AuthMethod+" 认证，Dashbord 只支持 token 认证的客户端")
	}
	if st.DashboardPort == 0 {
		st.Warnings = append(st.Warnings, "未开启管理 API（webServer），无法显示在线客户端与流量")
	}
}

// at walks nested maps by keys.
func at(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func strAt(m map[string]any, keys ...string) string {
	if s, ok := at(m, keys...).(string); ok {
		return s
	}
	return ""
}

func intAt(m map[string]any, keys ...string) int { return toInt(at(m, keys...)) }

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}
