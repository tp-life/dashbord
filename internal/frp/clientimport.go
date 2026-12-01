package frp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Importing an existing frpc configuration: tunnels Dashbord can represent become managed tunnels,
// everything else (visitors, plugins, transport tweaks, includes...) is kept verbatim as extra
// TOML appended to the generated config, so the client keeps behaving exactly as before.

// ImportedClient is an existing frpc config split into managed tunnels and verbatim extras.
type ImportedClient struct {
	Format     string   `json:"format"`
	ServerAddr string   `json:"server_addr"`
	ServerPort int      `json:"server_port"`
	AuthMethod string   `json:"auth_method"`
	Token      string   `json:"-"`
	HasToken   bool     `json:"has_token"`
	User       string   `json:"user"`
	Proxies    []Proxy  `json:"proxies"`
	Kept       []string `json:"kept"` // proxies / visitors kept verbatim, with the reason
	Warnings   []string `json:"warnings"`

	rest  map[string]any            // non-proxy keys kept verbatim
	kept  []map[string]any          // proxies kept verbatim
	raw   map[string]map[string]any // raw table of each managed proxy, by name
	isINI bool
}

// managedProxyKeys are the only keys a proxy may have to be managed by Dashbord.
var managedProxyKeys = map[string]bool{"name": true, "type": true, "localIP": true, "localPort": true, "remotePort": true, "subdomain": true}

// clientOwnKeys are written by Dashbord itself and dropped from an import.
var clientOwnKeys = []string{"serverAddr", "serverPort", "user", "webServer", "log", "loginFailExit"}

// ParseClientConfig splits an frpc config. baseDir is the directory of the original file, used to
// make relative includes absolute ("" = leave them).
func ParseClientConfig(format, content, baseDir string) (*ImportedClient, error) {
	if format == "ini" {
		return parseClientINI(content)
	}
	m, err := decodeTree(format, content)
	if err != nil {
		return nil, err
	}
	ic := &ImportedClient{Format: format, raw: map[string]map[string]any{}, Proxies: []Proxy{}, Kept: []string{}, Warnings: []string{}}
	ic.ServerAddr = strAt(m, "serverAddr")
	ic.ServerPort = intAt(m, "serverPort")
	ic.User = strAt(m, "user")
	if to := strAt(m, "log", "to"); to != "" && to != "console" {
		ic.Warnings = append(ic.Warnings, "原配置把日志写到 "+to+"，导入后改为输出到服务日志")
	}
	if strAt(m, "webServer", "addr") != "" || intAt(m, "webServer", "port") != 0 {
		ic.Warnings = append(ic.Warnings, "原配置的管理 API（webServer）由 Dashbord 重新设置为仅监听 127.0.0.1")
	}

	// Auth: token auth is rendered by Dashbord; anything else is kept as is.
	auth, _ := m["auth"].(map[string]any)
	ic.AuthMethod = strAt(m, "auth", "method")
	if ic.AuthMethod == "" {
		ic.AuthMethod = "token"
	}
	if ic.AuthMethod == "token" {
		ic.Token = strAt(m, "auth", "token")
		var other []string
		for k := range auth {
			if k != "method" && k != "token" {
				other = append(other, "auth."+k)
			}
		}
		if len(other) > 0 {
			sort.Strings(other)
			ic.Warnings = append(ic.Warnings, "以下认证选项不会保留: "+strings.Join(other, ", "))
		}
		delete(m, "auth")
	} else {
		ic.Warnings = append(ic.Warnings, "该客户端使用 "+ic.AuthMethod+" 认证，认证配置原样保留")
	}
	ic.HasToken = ic.Token != ""
	for _, k := range clientOwnKeys {
		delete(m, k)
	}

	if inc, ok := m["includes"].([]any); ok && baseDir != "" {
		for i, v := range inc {
			if s, ok := v.(string); ok && !path.IsAbs(s) && !strings.HasPrefix(s, "{{") {
				inc[i] = path.Join(baseDir, s)
			}
		}
		ic.Warnings = append(ic.Warnings, "includes 引用的文件里的隧道不会出现在 Dashbord 中，但会照常生效")
	}

	names := map[string]bool{}
	for _, t := range tableList(m["proxies"]) {
		name, _ := t["name"].(string)
		if reason := ic.manageable(t, names); reason != "" {
			ic.kept = append(ic.kept, t)
			ic.Kept = append(ic.Kept, fmt.Sprintf("%s（%s）", orUnnamed(name), reason))
			continue
		}
		names[name] = true
		ic.raw[name] = t
		ic.Proxies = append(ic.Proxies, Proxy{
			Name: name, Type: strings.ToLower(toStr(t["type"])), LocalIP: toStr(t["localIP"]), LocalPort: toInt(t["localPort"]),
			RemotePort: toInt(t["remotePort"]), Subdomain: toStr(t["subdomain"]),
		})
	}
	delete(m, "proxies")
	for _, t := range tableList(m["visitors"]) {
		ic.Kept = append(ic.Kept, fmt.Sprintf("%s（visitor）", orUnnamed(toStr(t["name"]))))
	}
	ic.rest = m
	return ic, ic.finish()
}

func orUnnamed(s string) string {
	if s == "" {
		return "（未命名）"
	}
	return s
}

func toStr(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// manageable reports why a proxy table must be kept verbatim ("" = Dashbord can manage it).
func (ic *ImportedClient) manageable(t map[string]any, names map[string]bool) string {
	var extra []string
	for k := range t {
		if !managedProxyKeys[k] {
			extra = append(extra, k)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return "含有 " + strings.Join(extra, ", ")
	}
	name, _ := t["name"].(string)
	if !nameRe.MatchString(name) {
		return "名称不符合 Dashbord 规则"
	}
	if names[name] {
		return "名称重复"
	}
	p := Proxy{Name: name, Type: toStr(t["type"]), LocalIP: toStr(t["localIP"]), LocalPort: toInt(t["localPort"]),
		RemotePort: toInt(t["remotePort"]), Subdomain: toStr(t["subdomain"])}
	if p.Type == "" {
		p.Type = TypeTCP
		t["type"] = TypeTCP
	}
	if err := p.Normalize("placeholder.invalid", nil); err != nil {
		return err.Error()
	}
	return ""
}

func (ic *ImportedClient) finish() error {
	var err error
	if ic.ServerAddr, err = NormalizeHost(ic.ServerAddr); err != nil {
		return fmt.Errorf("配置中的服务端地址（serverAddr）: %w", err)
	}
	if ic.ServerPort == 0 {
		ic.ServerPort = 7000
	}
	if err := validPort(ic.ServerPort, "服务端端口"); err != nil {
		return err
	}
	if ic.User != "" && !nameRe.MatchString(ic.User) {
		return fmt.Errorf("配置中的 user（%s）只能包含字母数字、_-", ic.User)
	}
	for i := range ic.Proxies {
		_ = ic.Proxies[i].Normalize("placeholder.invalid", nil)
	}
	return nil
}

// Demote moves a managed proxy back to the verbatim part (e.g. its server cannot validate it).
func (ic *ImportedClient) Demote(name, reason string) {
	for i, p := range ic.Proxies {
		if p.Name != name {
			continue
		}
		ic.Proxies = append(ic.Proxies[:i], ic.Proxies[i+1:]...)
		if t := ic.raw[name]; t != nil && !ic.isINI {
			ic.kept = append(ic.kept, t)
			ic.Kept = append(ic.Kept, fmt.Sprintf("%s（%s）", name, reason))
		} else {
			ic.Warnings = append(ic.Warnings, fmt.Sprintf("隧道 %s 未导入：%s", name, reason))
		}
		delete(ic.raw, name)
		return
	}
}

// Extra renders the verbatim part as TOML ("" when there is nothing to keep).
func (ic *ImportedClient) Extra() (string, error) {
	m := map[string]any{}
	for k, v := range ic.rest {
		m[k] = v
	}
	if len(ic.kept) > 0 {
		m["proxies"] = ic.kept
	}
	if len(m) == 0 {
		return "", nil
	}
	var b bytes.Buffer
	enc := toml.NewEncoder(&b)
	enc.Indent = ""
	if err := enc.Encode(m); err != nil {
		return "", fmt.Errorf("无法保留原有配置: %w", err)
	}
	return strings.TrimSpace(b.String()), nil
}

// ValidateClientExtra checks hand-edited extra TOML of a client: it must parse and must not set
// what Dashbord renders itself.
func ValidateClientExtra(extra string, tokenAuth bool) error {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return nil
	}
	if len(extra) > 64000 {
		return errors.New("保留配置过长")
	}
	m := map[string]any{}
	if _, err := toml.Decode(extra, &m); err != nil {
		return fmt.Errorf("保留配置不是有效的 TOML: %w", err)
	}
	for _, k := range clientOwnKeys {
		if _, ok := m[k]; ok {
			return fmt.Errorf("保留配置中不能设置 %s（由 Dashbord 生成）", k)
		}
	}
	if _, ok := m["auth"]; ok && tokenAuth {
		return errors.New("保留配置中不能设置 auth（Token 认证由 Dashbord 生成）")
	}
	if strings.Contains(extra, managedMarker) {
		return errors.New("保留配置中不能包含 Dashbord 标记行")
	}
	return nil
}

// ValidateClientExtraForOptions checks extra TOML against both Dashbord-owned keys and any
// transport settings already set via the client settings form (avoiding duplicate TOML tables/keys).
func ValidateClientExtraForOptions(extra string, o *ClientOptions) error {
	if err := ValidateClientExtra(extra, o.Token != ""); err != nil {
		return err
	}
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return nil
	}
	hasFormTransport := o.Protocol != "" || o.TLSEnable != nil || o.TCPMux != nil || o.PoolCount > 0 || o.HeartbeatInterval > 0 || o.HeartbeatTimeout > 0
	if !hasFormTransport {
		return nil
	}
	m := map[string]any{}
	if _, err := toml.Decode(extra, &m); err != nil {
		return fmt.Errorf("保留配置不是有效的 TOML: %w", err)
	}
	if _, ok := m["transport"]; ok {
		return errors.New("附加配置中已包含 transport 设置；请在表单中修改传输参数并移除附加配置里的 transport，避免 TOML 重复定义")
	}
	return nil
}

// parseClientINI converts the common part of a legacy INI frpc config. Only plain tcp / udp /
// http proxies can be converted; everything else is reported and skipped.
func parseClientINI(content string) (*ImportedClient, error) {
	content = strings.TrimPrefix(content, "\uFEFF")
	ic := &ImportedClient{Format: "ini", isINI: true, raw: map[string]map[string]any{}, Proxies: []Proxy{}, Kept: []string{}, Warnings: []string{}}
	sections := map[string]map[string]string{}
	var order []string
	cur := ""
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			cur = strings.TrimSpace(line[1 : len(line)-1])
			if sections[cur] == nil {
				sections[cur] = map[string]string{}
				order = append(order, cur)
			}
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && cur != "" {
			sections[cur][strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	common := sections["common"]
	if common == nil {
		return nil, errors.New("INI 配置中没有 [common] 段")
	}
	ic.ServerAddr, ic.Token, ic.User = common["server_addr"], common["token"], common["user"]
	ic.ServerPort, _ = strconv.Atoi(common["server_port"])
	ic.AuthMethod = common["authentication_method"]
	if ic.AuthMethod == "" {
		ic.AuthMethod = "token"
	}
	if ic.AuthMethod != "token" {
		return nil, fmt.Errorf("INI 配置使用 %s 认证，无法自动转换", ic.AuthMethod)
	}
	ic.HasToken = ic.Token != ""
	known := map[string]bool{"server_addr": true, "server_port": true, "token": true, "user": true, "authentication_method": true,
		"admin_addr": true, "admin_port": true, "admin_user": true, "admin_pwd": true, "log_file": true, "log_level": true, "log_max_days": true, "login_fail_exit": true}
	var dropped []string
	for k := range common {
		if !known[k] {
			dropped = append(dropped, k)
		}
	}
	if len(dropped) > 0 {
		sort.Strings(dropped)
		ic.Warnings = append(ic.Warnings, "[common] 中以下选项未转换: "+strings.Join(dropped, ", "))
	}
	iniKeys := map[string]bool{"type": true, "local_ip": true, "local_port": true, "remote_port": true, "subdomain": true}
	for _, name := range order {
		if name == "common" {
			continue
		}
		s := sections[name]
		var extra []string
		for k := range s {
			if !iniKeys[k] {
				extra = append(extra, k)
			}
		}
		lp, _ := strconv.Atoi(s["local_port"])
		rp, _ := strconv.Atoi(s["remote_port"])
		p := Proxy{Name: name, Type: s["type"], LocalIP: s["local_ip"], LocalPort: lp, RemotePort: rp, Subdomain: s["subdomain"]}
		if p.Type == "" {
			p.Type = TypeTCP
		}
		reason := ""
		if len(extra) > 0 {
			sort.Strings(extra)
			reason = "含有 " + strings.Join(extra, ", ")
		} else if err := p.Normalize("placeholder.invalid", nil); err != nil {
			reason = err.Error()
		}
		if reason != "" {
			ic.Warnings = append(ic.Warnings, fmt.Sprintf("隧道 %s 未导入：%s（INI 格式无法原样保留，请导入后手动添加）", name, reason))
			continue
		}
		ic.Proxies = append(ic.Proxies, p)
	}
	ic.rest = map[string]any{}
	return ic, ic.finish()
}
