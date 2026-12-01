package frp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"
)

// Editing an adopted frps in place: its own config file is decoded into a generic tree, the
// settings form only touches the keys it knows about, and everything else (proxies plugins,
// extra ports, custom auth tweaks...) is written back unchanged, so existing clients keep working.

// ErrINIUnsupported is returned for legacy INI configs, which can only be edited as text.
var ErrINIUnsupported = errors.New("旧版 INI 格式的配置不支持表单编辑，请直接编辑配置文件")

func decodeTree(format, content string) (map[string]any, error) {
	m := map[string]any{}
	var err error
	switch format {
	case "yaml":
		err = yaml.Unmarshal([]byte(content), &m)
	case "json":
		err = json.Unmarshal([]byte(content), &m)
	case "toml":
		_, err = toml.Decode(content, &m)
	default:
		return nil, ErrINIUnsupported
	}
	if err != nil {
		return nil, fmt.Errorf("无法解析 %s 配置: %w", format, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func encodeTree(format string, m map[string]any, header string) (string, error) {
	var b bytes.Buffer
	switch format {
	case "toml":
		if header != "" {
			b.WriteString("# " + header + "\n")
		}
		enc := toml.NewEncoder(&b)
		enc.Indent = ""
		if err := enc.Encode(m); err != nil {
			return "", err
		}
	case "yaml":
		if header != "" {
			b.WriteString("# " + header + "\n")
		}
		enc := yaml.NewEncoder(&b)
		enc.SetIndent(2)
		if err := enc.Encode(m); err != nil {
			return "", err
		}
	case "json":
		out, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return "", err
		}
		b.Write(out)
		b.WriteString("\n")
	default:
		return "", ErrINIUnsupported
	}
	return b.String(), nil
}

// setPath sets a nested key, creating intermediate tables.
func setPath(m map[string]any, keys []string, v any) {
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	cur[keys[len(keys)-1]] = v
}

// delPath removes a nested key and the tables it leaves empty.
func delPath(m map[string]any, keys []string) {
	if len(keys) == 1 {
		delete(m, keys[0])
		return
	}
	next, ok := m[keys[0]].(map[string]any)
	if !ok {
		return
	}
	delPath(next, keys[1:])
	if len(next) == 0 {
		delete(m, keys[0])
	}
}

func setOrDel(m map[string]any, key string, v any, keep bool) {
	keys := strings.Split(key, ".")
	if keep {
		setPath(m, keys, v)
	} else {
		delPath(m, keys)
	}
}

func boolAt(m map[string]any, keys ...string) (bool, bool) {
	b, ok := at(m, keys...).(bool)
	return b, ok
}

// OptionsFromConfig fills the settings form from an existing frps config. Token and the API
// password are returned too; callers decide what to show.
func OptionsFromConfig(format, content string) (*ServerOptions, error) {
	if format == "ini" {
		return nil, ErrINIUnsupported
	}
	m, err := decodeTree(format, content)
	if err != nil {
		return nil, err
	}
	o := &ServerOptions{
		BindPort:          intAt(m, "bindPort"),
		Token:             strAt(m, "auth", "token"),
		SubdomainHost:     strAt(m, "subDomainHost"),
		VhostHTTPPort:     intAt(m, "vhostHTTPPort"),
		AllowPorts:        rangesAt(m).String(),
		DashboardPort:     intAt(m, "webServer", "port"),
		DashboardUser:     strAt(m, "webServer", "user"),
		DashboardPass:     strAt(m, "webServer", "password"),
		MaxPortsPerClient: intAt(m, "maxPortsPerClient"),
		KCPBindPort:       intAt(m, "kcpBindPort"),
		QUICBindPort:      intAt(m, "quicBindPort"),
		LogLevel:          strAt(m, "log", "level"),
		LogMaxDays:        intAt(m, "log", "maxDays"),
	}
	if o.BindPort == 0 {
		o.BindPort = 7000
	}
	o.TLSForce, _ = boolAt(m, "transport", "tls", "force")
	if v, ok := boolAt(m, "transport", "tcpMux"); ok {
		o.TCPMux = &v
	}
	return o, nil
}

var apiSecretBad = regexp.MustCompile(`["\\\x00-\x1f]`)

// NormalizeAdopted validates the form of an adopted server. It is looser than Normalize: the
// existing token, an absent web API or vhost port are all kept as they are.
func (o *ServerOptions) NormalizeAdopted() error {
	if err := validPort(o.BindPort, "监听端口"); err != nil {
		return err
	}
	if o.VhostHTTPPort != 0 {
		if err := validPort(o.VhostHTTPPort, "HTTP 虚拟主机端口"); err != nil {
			return err
		}
	}
	if o.DashboardPort != 0 {
		if err := validPort(o.DashboardPort, "管理 API 端口"); err != nil {
			return err
		}
	}
	seen := map[int]string{}
	for _, c := range []struct {
		p    int
		what string
	}{{o.BindPort, "监听端口"}, {o.VhostHTTPPort, "HTTP 虚拟主机端口"}, {o.DashboardPort, "管理 API 端口"}} {
		if c.p == 0 {
			continue
		}
		if prev, dup := seen[c.p]; dup {
			return fmt.Errorf("%s与%s不能相同", prev, c.what)
		}
		seen[c.p] = c.what
	}
	o.Token = strings.TrimSpace(o.Token)
	if len(o.Token) > 256 || strings.ContainsAny(o.Token, "\x00\r\n") {
		return errors.New("Token 格式不正确")
	}
	o.SubdomainHost = strings.TrimPrefix(strings.ToLower(strings.Trim(strings.TrimSpace(o.SubdomainHost), ".")), "*.")
	if o.SubdomainHost != "" && !hostnameRe.MatchString(o.SubdomainHost) {
		return fmt.Errorf("子域名根域格式不正确: %s", o.SubdomainHost)
	}
	ranges, err := ParsePortRanges(o.AllowPorts)
	if err != nil {
		return err
	}
	o.AllowPorts = ranges.String()
	if o.DashboardPort != 0 {
		if o.DashboardUser = strings.TrimSpace(o.DashboardUser); o.DashboardUser == "" {
			o.DashboardUser = "admin"
		}
		if o.DashboardPass == "" {
			o.DashboardPass = RandomSecret(12)
		}
		if apiSecretBad.MatchString(o.DashboardUser+o.DashboardPass) || strings.Contains(o.DashboardUser, ":") {
			return errors.New("管理 API 用户名 / 密码不能包含引号、反斜杠或控制字符（用户名也不能含冒号）")
		}
	}
	if o.MaxPortsPerClient < 0 {
		return errors.New("每个客户端最大端口数不能为负数")
	}
	for _, c := range []struct {
		p    int
		what string
	}{{o.KCPBindPort, "KCP 端口"}, {o.QUICBindPort, "QUIC 端口"}} {
		if c.p != 0 {
			if err := validPort(c.p, c.what); err != nil {
				return err
			}
		}
	}
	if o.LogLevel = strings.ToLower(strings.TrimSpace(o.LogLevel)); o.LogLevel != "" && !logLevels[o.LogLevel] {
		return fmt.Errorf("日志级别只能是 trace / debug / info / warn / error")
	}
	if o.LogMaxDays < 0 || o.LogMaxDays > 365 {
		return errors.New("日志保留天数需在 0-365 之间")
	}
	return nil
}

// PatchServerConfig writes the form values into an existing frps config and returns the new
// file content in the same format. Keys the form does not cover are left untouched.
func PatchServerConfig(format, content string, o *ServerOptions) (string, error) {
	m, err := decodeTree(format, content)
	if err != nil {
		return "", err
	}
	setOrDel(m, "bindPort", o.BindPort, true)
	setOrDel(m, "auth.token", o.Token, o.Token != "")
	setOrDel(m, "subDomainHost", o.SubdomainHost, o.SubdomainHost != "")
	setOrDel(m, "vhostHTTPPort", o.VhostHTTPPort, o.VhostHTTPPort != 0)
	ranges, _ := ParsePortRanges(o.AllowPorts)
	list := make([]map[string]any, 0, len(ranges))
	for _, r := range ranges {
		if r.Start == r.End {
			list = append(list, map[string]any{"single": r.Start})
		} else {
			list = append(list, map[string]any{"start": r.Start, "end": r.End})
		}
	}
	setOrDel(m, "allowPorts", list, len(list) > 0)
	if o.DashboardPort != 0 {
		if strAt(m, "webServer", "addr") == "" {
			setOrDel(m, "webServer.addr", "127.0.0.1", true)
		}
		setOrDel(m, "webServer.port", o.DashboardPort, true)
		setOrDel(m, "webServer.user", o.DashboardUser, true)
		setOrDel(m, "webServer.password", o.DashboardPass, true)
	} else {
		delete(m, "webServer")
	}
	setOrDel(m, "maxPortsPerClient", o.MaxPortsPerClient, o.MaxPortsPerClient > 0)
	setOrDel(m, "kcpBindPort", o.KCPBindPort, o.KCPBindPort > 0)
	setOrDel(m, "quicBindPort", o.QUICBindPort, o.QUICBindPort > 0)
	setOrDel(m, "log.level", o.LogLevel, o.LogLevel != "")
	setOrDel(m, "log.maxDays", o.LogMaxDays, o.LogMaxDays > 0)
	setOrDel(m, "transport.tls.force", true, o.TLSForce)
	if o.TCPMux != nil {
		setOrDel(m, "transport.tcpMux", *o.TCPMux, true)
	} else {
		delPath(m, []string{"transport", "tcpMux"})
	}
	return encodeTree(format, m, "Edited with Dashbord's settings form (comments are not kept; the previous file is backed up next to it)")
}

// HostBinary is the frps / frpc executable of the foreign instance on the host, used to run
// `verify` before a change ("" when it only exists inside a container).
func (d *Detection) HostBinary() string {
	if strings.HasPrefix(d.Service, "docker:") {
		return ""
	}
	if n, ok := strings.CutPrefix(d.Service, "systemd:"); ok {
		for _, u := range d.Units {
			if u.Name != n {
				continue
			}
			cmd := u.ExecStart
			if mm := execArgvRe.FindStringSubmatch(cmd); mm != nil {
				cmd = mm[1]
			}
			if f := strings.Fields(cmd); len(f) > 0 && path.IsAbs(f[0]) && safePathRe.MatchString(f[0]) {
				return f[0]
			}
		}
	}
	for _, p := range d.Processes {
		if !p.Managed && safePathRe.MatchString(p.Exe) {
			return p.Exe
		}
	}
	for p := range d.Binaries {
		if safePathRe.MatchString(p) {
			return p
		}
	}
	return ""
}

// restartCommand restarts the foreign instance through its service manager.
func (d *Detection) restartCommand() (string, error) {
	switch {
	case strings.HasPrefix(d.Service, "systemd:"):
		return "systemctl restart " + ShellSingleQuote(strings.TrimPrefix(d.Service, "systemd:")), nil
	case strings.HasPrefix(d.Service, "docker:"):
		return "docker restart " + ShellSingleQuote(strings.TrimPrefix(d.Service, "docker:")) + " >/dev/null", nil
	}
	return "", fmt.Errorf("该 %s 不是由 systemd 或 Docker 管理的，Dashbord 无法自动重启它；请手动修改配置并重启", d.Bin)
}

func (d *Detection) container() *DetectedContainer {
	name, ok := strings.CutPrefix(d.Service, "docker:")
	if !ok {
		return nil
	}
	for i := range d.Containers {
		if d.Containers[i].Name == name {
			return &d.Containers[i]
		}
	}
	return nil
}

// ReadyCheck says how to tell that the restarted frps works.
type ReadyCheck struct {
	APIHost  string // host-side address of the web API ("" = no API)
	APIPort  int
	User     string
	Pass     string
	BindPort int
}

// RenderAdoptedApplyScript replaces an adopted frps's config file with content (verify first when
// the binary is on the host), restarts it through its own service manager and restores the old
// file when it does not come back. The file is rewritten in place (same inode, owner and mode) so
// single-file Docker bind mounts see the change.
func RenderAdoptedApplyScript(d *Detection, content string, check ReadyCheck) (string, error) {
	if !safePathRe.MatchString(d.ConfigPath) || strings.Contains(d.ConfigPath, "/../") {
		return "", fmt.Errorf("配置路径不受支持: %s", d.ConfigPath)
	}
	restart, err := d.restartCommand()
	if err != nil {
		return "", err
	}
	var alive string
	if n, ok := strings.CutPrefix(d.Service, "systemd:"); ok {
		alive = "systemctl is-active --quiet " + ShellSingleQuote(n)
	} else {
		n := strings.TrimPrefix(d.Service, "docker:")
		alive = `[ "$(docker inspect -f '{{.State.Running}}' ` + ShellSingleQuote(n) + ` 2>/dev/null)" = true ]`
		if c := d.container(); c == nil || c.NetworkMode != "host" {
			check.APIPort, check.BindPort = 0, 0 // ports are not reachable as-is from the host
		}
	}
	bin := d.HostBinary()
	verifyPath := path.Join(path.Dir(d.ConfigPath), "dashbord-verify-"+path.Base(d.ConfigPath))

	var s scriptWriter
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.f(`CFG=%s`, ShellSingleQuote(d.ConfigPath))
	s.w(`[ -f "$CFG" ] || { echo "配置文件 $CFG 不存在" >&2; exit 1; }`)
	s.w(`NEW="$(mktemp)"; trap 'rm -f "$NEW"' EXIT`)
	s.f(`printf '%%s' %s | base64 -d > "$NEW"`, q(b64(content)))
	s.w(`if cmp -s "$NEW" "$CFG"; then log "配置没有变化，未重启"; exit 0; fi`)
	if bin != "" {
		s.f(`BIN=%s`, ShellSingleQuote(bin))
		s.f(`VER=%s`, ShellSingleQuote(verifyPath))
		s.w(`if [ -x "$BIN" ]; then`)
		s.w(`  cp "$NEW" "$VER"; chmod 0600 "$VER"`)
		s.w(`  if ! "$BIN" verify -c "$VER"; then rm -f "$VER"; echo "新配置校验失败，未做任何修改" >&2; exit 1; fi`)
		s.w(`  rm -f "$VER"; log "配置校验通过"`)
		s.w(`else log "未找到 $BIN，跳过预校验（启动失败会自动还原）"; fi`)
	} else {
		s.w(`log "frps 在容器内运行，跳过预校验（启动失败会自动还原）"`)
	}
	s.w(`BAK="$CFG.bak-dashbord-$(date +%Y%m%d%H%M%S)"`)
	s.w(`cp -a "$CFG" "$BAK"`)
	s.w(`cat "$NEW" > "$CFG"`)
	s.w(`restore() { cat "$BAK" > "$CFG"; ` + restart + ` || true; }`)
	s.f(`%s || { restore; echo "重启失败，已还原原配置" >&2; exit 1; }`, restart)
	s.w(`OK=0; for i in $(seq 1 20); do sleep 1`)
	s.w(`  ` + alive + ` || continue`)
	switch {
	case check.APIPort > 0:
		s.f(`  %s --max-time 2 http://%s:%d/api/serverinfo >/dev/null 2>&1 || continue`, CurlAuth(check.User, check.Pass), check.APIHost, check.APIPort)
	case check.BindPort > 0:
		s.f(`  if command -v ss >/dev/null 2>&1; then ss -ltnH 2>/dev/null | awk '{print $4}' | grep -qE ':%d$' || continue; fi`, check.BindPort)
	default:
		s.w(`  [ "$i" -ge 5 ] || continue`)
	}
	s.w(`  OK=1; break`)
	s.w(`done`)
	s.w(`if [ "$OK" != 1 ]; then`)
	if n, ok := strings.CutPrefix(d.Service, "systemd:"); ok {
		s.f(`  journalctl -u %s -n 20 --no-pager >&2 || true`, ShellSingleQuote(n))
	} else {
		s.f(`  docker logs --tail 20 %s >&2 2>&1 || true`, ShellSingleQuote(strings.TrimPrefix(d.Service, "docker:")))
	}
	s.w(`  restore; echo "frps 未能按新配置正常启动，已还原原配置并重启" >&2; exit 1`)
	s.w(`fi`)
	s.w(`log "frps 已按新配置运行，原配置备份为 $BAK"`)
	return s.b.String(), nil
}
