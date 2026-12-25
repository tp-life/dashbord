package frp

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// DetectedUnit is a systemd service whose name contains frps / frpc.
type DetectedUnit struct {
	Name      string `json:"name"`
	Active    string `json:"active"`
	Enabled   string `json:"enabled"`
	Path      string `json:"path"`
	Managed   bool   `json:"managed"` // written by Dashbord
	ExecStart string `json:"exec_start"`
}

// DetectedContainer is a Docker container whose name or image mentions frps / frpc.
type DetectedContainer struct {
	Name        string   `json:"name"`
	Image       string   `json:"image"`
	State       string   `json:"state"`
	NetworkMode string   `json:"network_mode"`
	Mounts      []string `json:"mounts"` // source:destination
	Cmd         string   `json:"cmd"`
}

// DetectedProcess is a running frps / frpc process.
type DetectedProcess struct {
	PID     int    `json:"pid"`
	Exe     string `json:"exe"`
	Cmdline string `json:"cmdline"`
	Config  string `json:"config"`
	Managed bool   `json:"managed"`
}

// DetectedFile is a config file found at a well-known location.
type DetectedFile struct {
	Path    string `json:"path"`
	Managed bool   `json:"managed"`
}

// Detection describes the frps / frpc already present on a host.
type Detection struct {
	Bin        string              `json:"bin"`
	Units      []DetectedUnit      `json:"units"`
	Containers []DetectedContainer `json:"containers"`
	Processes  []DetectedProcess   `json:"processes"`
	Files      []DetectedFile      `json:"files"`
	Binaries   map[string]string   `json:"binaries"` // path -> version
	// Listening are the TCP ports in use on the host -> owning process ("" = unknown).
	Listening map[int]string `json:"listening"`

	// Derived.
	Foreign    bool   `json:"foreign"`     // an instance not installed by Dashbord exists
	Managed    bool   `json:"managed"`     // a Dashbord-installed instance exists
	Running    bool   `json:"running"`     // the foreign instance is running
	Service    string `json:"service"`     // systemd:<unit> | docker:<container> | process | ""
	ConfigPath string `json:"config_path"` // host path of the foreign instance's config ("" = unknown)
	Version    string `json:"version"`
	Summary    string `json:"summary"`
}

// DetectScript renders the sudo probe for bin ("frps" | "frpc").
func DetectScript(bin string) string {
	if bin != "frps" && bin != "frpc" {
		return "exit 1\n"
	}
	return strings.ReplaceAll(`set -u
B=__BIN_NAME__
M="managed by Dashbord"
for p in $(pgrep -x "$B" 2>/dev/null); do
  if [ -r /proc/$p/cmdline ]; then
    echo "__PROC__=$p|$(readlink -f /proc/$p/exe 2>/dev/null)|$(tr '\0' ' ' </proc/$p/cmdline 2>/dev/null)"
  else
    c="$(ps -o command= -p "$p" 2>/dev/null)"
    echo "__PROC__=$p|${c%% *}|$c"
  fi
done
if command -v systemctl >/dev/null 2>&1; then
  { systemctl list-units --all --type=service --no-legend --plain 2>/dev/null | awk '{print $1}'; systemctl list-unit-files --type=service --no-legend 2>/dev/null | awk '{print $1}'; } | grep -i "$B" | grep '\.service$' | sort -u | while read -r u; do
    f="$(systemctl show -p FragmentPath "$u" 2>/dev/null | sed 's/^FragmentPath=//')"
    m=no; [ -n "$f" ] && grep -qi "$M" "$f" 2>/dev/null && m=yes
    x="$(systemctl show -p ExecStart "$u" 2>/dev/null | sed 's/^ExecStart=//' | tr '\n' ' ')"
    echo "__UNIT__=$u|$(systemctl is-active "$u" 2>/dev/null)|$(systemctl is-enabled "$u" 2>/dev/null)|$f|$m|$x"
  done
fi
if [ "$(uname -s)" = Darwin ]; then
  # launchd jobs (LaunchDaemons, and per-user LaunchAgents such as Homebrew's "brew services").
  for f in /Library/LaunchDaemons/*.plist /Library/LaunchAgents/*.plist /Users/*/Library/LaunchAgents/*.plist; do
    [ -f "$f" ] || continue
    grep -qi "$B" "$f" 2>/dev/null || continue
    l="$(/usr/libexec/PlistBuddy -c 'Print :Label' "$f" 2>/dev/null)"; [ -n "$l" ] || continue
    case "$f" in /Library/LaunchDaemons/*) d=system;; /Library/LaunchAgents/*) d="gui/$(stat -f %u /dev/console)";; *) d="gui/$(stat -f %u "$f")";; esac
    m=no; grep -qi "$M" "$f" 2>/dev/null && m=yes
    x="$(/usr/libexec/PlistBuddy -c 'Print :ProgramArguments' "$f" 2>/dev/null | sed '1d;$d' | tr '\n' ' ')"
    a=inactive; launchctl print "$d/$l" 2>/dev/null | grep -q 'state = running' && a=active
    echo "__UNIT__=launchd:$d/$l|$a||$f|$m|$x"
  done
fi
if command -v docker >/dev/null 2>&1; then
  docker ps -a --format '{{.Names}}|{{.Image}}|{{.State}}' 2>/dev/null | grep -i "$B" | while IFS='|' read -r n i s; do
    echo "__DOCKER__=$n|$i|$s|$(docker inspect -f '{{.HostConfig.NetworkMode}}' "$n" 2>/dev/null)|$(docker inspect -f '{{range .Mounts}}{{.Source}}:{{.Destination}},{{end}}' "$n" 2>/dev/null)|$(docker inspect -f '{{join .Config.Cmd " "}}' "$n" 2>/dev/null)"
  done
fi
for f in /etc/frp/"$B".* /etc/"$B".* /usr/local/etc/frp/"$B".* /usr/local/etc/"$B".* /opt/homebrew/etc/frp/"$B".* /opt/homebrew/etc/"$B".* /opt/frp*/"$B".* /usr/local/frp*/"$B".* /root/frp*/"$B".* /home/*/frp*/"$B".* /Users/*/frp*/"$B".*; do
  [ -f "$f" ] || continue
  case "$f" in *.toml|*.ini|*.yaml|*.yml|*.json)
    m=no; grep -q '^# Managed by Dashbord' "$f" 2>/dev/null && m=yes
    echo "__FILE__=$f|$m";;
  esac
done
if command -v ss >/dev/null 2>&1; then
  ss -Htlnp 2>/dev/null | awk '{print $4"|"$NF}' | while IFS='|' read -r a u; do
    echo "__LISTEN__=${a##*:}|$(echo "$u" | grep -o 'users:(("[^"]*"' | head -n1 | sed 's/users:(("//;s/"$//')"
  done
elif command -v lsof >/dev/null 2>&1; then
  lsof -nP -iTCP -sTCP:LISTEN 2>/dev/null | awk 'NR>1 {print $9"|"$1}' | while IFS='|' read -r a u; do
    echo "__LISTEN__=${a##*:}|$u"
  done
fi
for b in $(command -v "$B" 2>/dev/null) /usr/local/bin/"$B" /usr/bin/"$B" /opt/homebrew/bin/"$B"; do
  [ -x "$b" ] && echo "__BIN__=$b|$("$b" --version 2>/dev/null | head -n1)"
done
exit 0
`, "__BIN_NAME__", bin)
}

var execArgvRe = regexp.MustCompile(`argv\[\]=([^;]*)`)

// ConfigArg extracts the -c / --config value from a command line.
func ConfigArg(cmdline string) string {
	if m := execArgvRe.FindStringSubmatch(cmdline); m != nil {
		cmdline = m[1]
	}
	f := strings.Fields(cmdline)
	for i, a := range f {
		switch {
		case (a == "-c" || a == "--config") && i+1 < len(f):
			return f[i+1]
		case strings.HasPrefix(a, "--config="):
			return strings.TrimPrefix(a, "--config=")
		case strings.HasPrefix(a, "-c") && len(a) > 2 && !strings.HasPrefix(a, "-c="):
			return a[2:]
		case strings.HasPrefix(a, "-c="):
			return strings.TrimPrefix(a, "-c=")
		}
	}
	return ""
}

// ParseDetection turns the probe output into a Detection and works out the foreign instance.
func ParseDetection(bin, out string) *Detection {
	d := &Detection{Bin: bin, Binaries: map[string]string{}, Listening: map[int]string{}}
	split := func(s string, n int) []string {
		p := strings.SplitN(s, "|", n)
		for len(p) < n {
			p = append(p, "")
		}
		return p
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "__PROC__":
			p := split(val, 3)
			pid, _ := strconv.Atoi(p[0])
			cmd := strings.TrimSpace(p[2])
			d.Processes = append(d.Processes, DetectedProcess{PID: pid, Exe: p[1], Cmdline: cmd, Config: ConfigArg(cmd)})
		case "__UNIT__":
			p := split(val, 6)
			d.Units = append(d.Units, DetectedUnit{Name: p[0], Active: p[1], Enabled: p[2], Path: p[3], Managed: p[4] == "yes", ExecStart: strings.TrimSpace(p[5])})
		case "__DOCKER__":
			p := split(val, 6)
			var mounts []string
			for _, m := range strings.Split(p[4], ",") {
				if m = strings.TrimSpace(m); m != "" {
					mounts = append(mounts, m)
				}
			}
			d.Containers = append(d.Containers, DetectedContainer{Name: p[0], Image: p[1], State: p[2], NetworkMode: p[3], Mounts: mounts, Cmd: strings.TrimSpace(p[5])})
		case "__FILE__":
			p := split(val, 2)
			d.Files = append(d.Files, DetectedFile{Path: p[0], Managed: p[1] == "yes"})
		case "__LISTEN__":
			p := split(val, 2)
			if port, err := strconv.Atoi(p[0]); err == nil && port > 0 {
				if d.Listening[port] == "" {
					d.Listening[port] = strings.TrimSpace(p[1])
				}
			}
		case "__BIN__":
			p := split(val, 2)
			d.Binaries[p[0]] = strings.TrimSpace(p[1])
		}
	}
	d.derive()
	return d
}

func (d *Detection) managedFile(p string) bool {
	for _, f := range d.Files {
		if f.Path == p {
			return f.Managed
		}
	}
	return false
}

// hostPath maps a path inside a container to the host through its bind mounts.
func hostPath(c DetectedContainer, inner string) string {
	best, bestDst := "", ""
	for _, m := range c.Mounts {
		src, dst, ok := strings.Cut(m, ":")
		if !ok {
			continue
		}
		if inner == dst || strings.HasPrefix(inner, strings.TrimSuffix(dst, "/")+"/") {
			if len(dst) > len(bestDst) {
				best, bestDst = src+strings.TrimPrefix(inner, dst), dst
			}
		}
	}
	return best
}

// service is how Detection.Service names the unit: systemd:<unit> or launchd:<domain>/<label>.
func (u DetectedUnit) service() string {
	if strings.HasPrefix(u.Name, "launchd:") {
		return u.Name
	}
	return "systemd:" + u.Name
}

func (d *Detection) derive() {
	ourUnit := d.Bin + ".service"
	var foreignUnits []DetectedUnit
	for _, u := range d.Units {
		if u.Managed {
			d.Managed = true
		} else {
			foreignUnits = append(foreignUnits, u)
		}
	}
	// A process belongs to Dashbord when it runs a Dashbord-written config under our unit.
	var foreignProcs []DetectedProcess
	for i := range d.Processes {
		p := &d.Processes[i]
		p.Managed = d.managedFile(p.Config)
		if !p.Managed {
			foreignProcs = append(foreignProcs, *p)
		}
	}
	var foreignFiles []DetectedFile
	for _, f := range d.Files {
		if f.Managed {
			d.Managed = true
		} else {
			foreignFiles = append(foreignFiles, f)
		}
	}
	d.Foreign = len(foreignUnits) > 0 || len(d.Containers) > 0 || len(foreignProcs) > 0

	// Which service runs the foreign instance, and where is its config?
	cfg := ""
	for _, u := range foreignUnits {
		if u.Active == "active" || u.Active == "activating" {
			d.Service, d.Running, cfg = u.service(), true, ConfigArg(u.ExecStart)
			break
		}
	}
	if d.Service == "" {
		for _, c := range d.Containers {
			if c.State == "running" {
				d.Service, d.Running = "docker:"+c.Name, true
				cfg = d.containerConfig(c)
				break
			}
		}
	}
	if d.Service == "" && len(foreignProcs) > 0 {
		d.Service, d.Running, cfg = "process", true, foreignProcs[0].Config
	}
	if d.Service == "" && len(foreignUnits) > 0 {
		d.Service, cfg = foreignUnits[0].service(), ConfigArg(foreignUnits[0].ExecStart)
	}
	if d.Service == "" && len(d.Containers) > 0 {
		d.Service = "docker:" + d.Containers[0].Name
		cfg = d.containerConfig(d.Containers[0])
	}
	if cfg == "" && len(foreignProcs) > 0 && !strings.HasPrefix(d.Service, "docker:") {
		cfg = foreignProcs[0].Config
	}
	if cfg == "" && d.Foreign && len(foreignFiles) > 0 {
		cfg = foreignFiles[0].Path
	}
	if cfg != "" && !path.IsAbs(cfg) {
		cfg = "" // relative to an unknown working directory
	}
	d.ConfigPath = cfg

	// Version: the foreign process binary, else any binary found.
	for _, p := range foreignProcs {
		if v := d.Binaries[p.Exe]; v != "" {
			d.Version = v
		}
	}
	if d.Version == "" {
		for p, v := range d.Binaries {
			if v != "" && (d.Version == "" || p != binDir+"/"+d.Bin) {
				d.Version = v
			}
		}
	}

	switch {
	case !d.Foreign && d.Managed:
		d.Summary = "已有 Dashbord 安装的 " + d.Bin
	case !d.Foreign:
		d.Summary = ""
	default:
		where := map[string]string{"process": "独立进程"}[d.Service]
		if n, ok := strings.CutPrefix(d.Service, "systemd:"); ok {
			where = "systemd 服务 " + n
		} else if n, ok := strings.CutPrefix(d.Service, "launchd:"); ok {
			where = "launchd 服务 " + n
		} else if n, ok := strings.CutPrefix(d.Service, "docker:"); ok {
			where = "Docker 容器 " + n
		}
		state := "未运行"
		if d.Running {
			state = "运行中"
		}
		d.Summary = fmt.Sprintf("检测到已有的 %s（%s，%s", d.Bin, where, state)
		if d.Version != "" {
			d.Summary += "，v" + d.Version
		}
		if d.ConfigPath != "" {
			d.Summary += "，配置 " + d.ConfigPath
		}
		d.Summary += "）"
		for _, u := range foreignUnits {
			if u.Name == ourUnit {
				d.Summary += "；其服务名与 Dashbord 使用的 " + ourUnit + " 相同"
			}
		}
	}
}

func (d *Detection) containerConfig(c DetectedContainer) string {
	if arg := ConfigArg(c.Cmd); arg != "" {
		if p := hostPath(c, arg); p != "" {
			return p
		}
	}
	for _, m := range c.Mounts {
		src, _, _ := strings.Cut(m, ":")
		if strings.HasPrefix(path.Base(src), d.Bin+".") {
			return src
		}
	}
	return ""
}

var safePathRe = regexp.MustCompile(`^/[A-Za-z0-9._@+/-]{1,400}$`)

// ReadFileScript prints a root-only file base64 encoded.
func ReadFileScript(p string) (string, error) {
	if !safePathRe.MatchString(p) || strings.Contains(p, "/../") {
		return "", fmt.Errorf("配置路径不受支持: %s", p)
	}
	return "set -euo pipefail\ntest -f " + ShellSingleQuote(p) + "\nbase64 -w0 " + ShellSingleQuote(p) + " 2>/dev/null || base64 " + ShellSingleQuote(p) + " | tr -d '\\n'\n", nil
}

// RenderStopScript stops and disables every foreign instance found by d (used before replacing it).
// Unit files are kept, except one named like Dashbord's own unit, which is backed up and removed.
func RenderStopScript(d *Detection) string {
	var s scriptWriter
	s.w(`set -u`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.w(`TS="$(date +%Y%m%d%H%M%S)"`)
	for _, u := range d.Units {
		if u.Managed {
			continue
		}
		if job, ok := strings.CutPrefix(u.Name, "launchd:"); ok {
			// bootout stops it now; disable keeps launchd (and `brew services`) from loading it again.
			s.f(`launchctl bootout %s >/dev/null 2>&1 || true; launchctl disable %s >/dev/null 2>&1 || true; log "已停止并禁用原有 launchd 服务 %s"`, ShellSingleQuote(job), ShellSingleQuote(job), job)
			continue
		}
		s.f(`systemctl disable --now %s >/dev/null 2>&1 || true; log "已停止并禁用原有服务 %s"`, ShellSingleQuote(u.Name), u.Name)
		if u.Name == d.Bin+".service" && strings.HasPrefix(u.Path, "/etc/systemd/system/") && safePathRe.MatchString(u.Path) {
			s.f(`mv -f %s %s.bak-dashbord-$TS && log "原服务文件已备份为 %s.bak-dashbord-$TS"`, ShellSingleQuote(u.Path), ShellSingleQuote(u.Path), u.Path)
		}
	}
	s.w(`command -v systemctl >/dev/null 2>&1 && systemctl daemon-reload >/dev/null 2>&1 || true`)
	for _, c := range d.Containers {
		n := ShellSingleQuote(c.Name)
		s.f(`docker update --restart=no %s >/dev/null 2>&1 || true; docker stop %s >/dev/null 2>&1 || true; log "已停止原有容器 %s（保留容器，未删除）"`, n, n, c.Name)
	}
	for _, p := range d.Processes {
		if !p.Managed {
			s.f(`kill %d 2>/dev/null && log "已结束原有进程 %d" || true`, p.PID, p.PID)
		}
	}
	s.w(`sleep 1`)
	return s.b.String()
}

// ErrCannotEnableAPI explains why Dashbord cannot turn on an adopted server's web API by itself.
var ErrCannotEnableAPI = errors.New("cannot enable api")

var tomlWebServerTable = regexp.MustCompile(`(?m)^\s*\[\s*webServer\s*\]`)

// RenderEnableAPIScript adds a loopback-only web API to an adopted frps's own config and restarts
// it through its service manager, restoring the original file when anything fails.
func RenderEnableAPIScript(d *Detection, content string, port int, user, pass string) (string, error) {
	format := ConfigFormat(d.ConfigPath)
	var block, strip, insert string
	switch format {
	case "toml":
		if tomlWebServerTable.MatchString(content) {
			return "", fmt.Errorf("%w: 配置中使用了 [webServer] 表，请手动设置 port / user / password", ErrCannotEnableAPI)
		}
		block = fmt.Sprintf("# Added by Dashbord: loopback-only web API\nwebServer.addr = %s\nwebServer.port = %d\nwebServer.user = %s\nwebServer.password = %s\n", q("127.0.0.1"), port, q(user), q(pass))
		strip = `^[[:space:]]*webServer\.(addr|port|user|password)[[:space:]]*=`
		// Dotted keys must come before the first [table] header.
		insert = `!done && /^[[:space:]]*\[/ {printf "%s", blk; done=1} {print} END {if (!done) printf "%s", blk}`
	case "ini":
		block = fmt.Sprintf("# Added by Dashbord: loopback-only web API\ndashboard_addr = 127.0.0.1\ndashboard_port = %d\ndashboard_user = %s\ndashboard_pwd = %s\n", port, user, pass)
		strip = `^[[:space:]]*dashboard_(addr|port|user|pwd)[[:space:]]*=`
		insert = `{print} !done && /^[[:space:]]*\[common\][[:space:]]*$/ {printf "%s", blk; done=1}`
	default:
		return "", fmt.Errorf("%w: 暂不支持自动修改 %s 格式的配置", ErrCannotEnableAPI, format)
	}
	var restart string
	switch {
	case strings.HasPrefix(d.Service, "systemd:"):
		restart = "systemctl restart " + ShellSingleQuote(strings.TrimPrefix(d.Service, "systemd:"))
	case strings.HasPrefix(d.Service, "docker:"):
		name := strings.TrimPrefix(d.Service, "docker:")
		for _, c := range d.Containers {
			if c.Name == name && c.NetworkMode != "host" {
				return "", fmt.Errorf("%w: 容器 %s 未使用 host 网络，宿主机访问不到容器内 127.0.0.1 上的管理 API，请手动映射端口", ErrCannotEnableAPI, name)
			}
		}
		restart = "docker restart " + ShellSingleQuote(name) + " >/dev/null"
	default:
		return "", fmt.Errorf("%w: 该 %s 不是由 systemd 或 Docker 管理的，无法自动重启", ErrCannotEnableAPI, d.Bin)
	}
	if !safePathRe.MatchString(d.ConfigPath) {
		return "", fmt.Errorf("%w: 配置路径不受支持", ErrCannotEnableAPI)
	}
	var s scriptWriter
	s.w(`set -euo pipefail`)
	s.w(`log() { echo "[frp] $*"; }`)
	s.f(`CFG=%s`, ShellSingleQuote(d.ConfigPath))
	s.w(`BAK="$CFG.bak-dashbord-$(date +%Y%m%d%H%M%S)"`)
	s.w(`cp -a "$CFG" "$BAK"`)
	s.w(`BLK="$(mktemp)"; trap 'rm -f "$BLK"' EXIT`)
	s.f(`printf '%%s' %s | base64 -d > "$BLK"`, q(b64(block)))
	s.f(`grep -Ev %s "$BAK" | awk 'NR==FNR {blk = blk $0 "\n"; next} %s' "$BLK" - > "$CFG"`, ShellSingleQuote(strip), insert)
	s.w(`restore() { cp -f "$BAK" "$CFG"; ` + restart + ` || true; }`)
	s.f(`%s || { restore; echo "重启失败，已还原原配置" >&2; exit 1; }`, restart)
	s.f(`OK=0; for i in $(seq 1 20); do if %s --max-time 2 http://127.0.0.1:%d/api/serverinfo >/dev/null 2>&1; then OK=1; break; fi; sleep 1; done`, CurlAuth(user, pass), port)
	s.w(`if [ "$OK" != 1 ]; then restore; echo "管理 API 20 秒内未就绪，已还原原配置并重启" >&2; exit 1; fi`)
	s.w(`log "已开启管理 API（仅监听 127.0.0.1），原配置备份为 $BAK"`)
	return s.b.String(), nil
}

// SudoRunner runs a script with root privileges on a host (sshkit.Client).
type SudoRunner interface {
	RunSudo(script string) (string, error)
}

// DetectResult is a detection plus, for frps, the parsed configuration of the foreign instance.
type DetectResult struct {
	*Detection
	Settings   *ServerSettings `json:"settings,omitempty"`
	ConfigErr  string          `json:"config_error,omitempty"`
	rawContent string
}

// Content is the raw foreign config file (never serialized: it may hold secrets).
func (r *DetectResult) Content() string { return r.rawContent }

// Detect probes a host for an existing frps / frpc and, for frps, reads its config.
func Detect(c SudoRunner, bin string) (*DetectResult, error) {
	out, err := c.RunSudo(DetectScript(bin))
	if err != nil && !strings.Contains(out, "__") {
		return nil, fmt.Errorf("检测失败: %s", strings.TrimSpace(lastNonEmpty(out, err.Error())))
	}
	res := &DetectResult{Detection: ParseDetection(bin, out)}
	if bin != "frps" || !res.Foreign {
		return res, nil
	}
	if res.ConfigPath == "" {
		res.ConfigErr = "找不到该 frps 使用的配置文件（启动参数中没有 -c 绝对路径）"
		return res, nil
	}
	script, err := ReadFileScript(res.ConfigPath)
	if err != nil {
		res.ConfigErr = err.Error()
		return res, nil
	}
	raw, err := c.RunSudo(script)
	data, derr := base64.StdEncoding.DecodeString(lastNonEmpty(raw, ""))
	if err != nil || derr != nil {
		res.ConfigErr = "无法读取配置文件 " + res.ConfigPath
		return res, nil
	}
	res.rawContent = string(data)
	st, perr := ParseServerConfig(ConfigFormat(res.ConfigPath), res.rawContent)
	if perr != nil {
		res.ConfigErr = perr.Error()
		return res, nil
	}
	res.Settings = st
	return res, nil
}

func lastNonEmpty(out, fallback string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return fallback
}
