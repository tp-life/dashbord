// Package dashbordserver renders what it takes to run Dashbord itself on a remote Linux host in the
// server profile (docs/server-deploy.md): a systemd unit, a Caddy HTTPS site and the install script.
// The deploy module runs them over SSH ("部署 Dashbord 服务器").
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): nothing here is persisted.
// The wizard's options live only in the request; the remote instance gets its own device ID and
// joins sync as a new peer (its sync settings are written through its own API, never by copying
// dashbord.db / master.key).
package dashbordserver

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
)

const (
	BinPath     = "/usr/local/bin/dashbord"
	ServiceName = "dashbord"
	UnitPath    = "/etc/systemd/system/dashbord.service"
	User        = "dashbord"
	HomeDir     = "/var/lib/dashbord"
	DataDir     = "/var/lib/dashbord/.dashbord"
	CaddySlug   = "dashbord-panel"
	// ReleaseAPI lists the published builds (dashbord_<version>_linux_<arch>.tar.gz).
	ReleaseAPI = "https://api.github.com/repos/tp-life/dashbord/releases/latest"
)

// Binary sources.
const (
	SourceAuto    = "auto"    // upload this binary when the platform matches, otherwise download the release
	SourceUpload  = "upload"  // upload the running binary (same OS/arch only)
	SourceRelease = "release" // download the latest GitHub release on the host
	SourceURL     = "url"     // download a .tar.gz or a bare binary from a custom URL
)

// Options configures one installation.
type Options struct {
	Domain    string `json:"domain"`
	Port      int    `json:"port"`       // loopback port behind Caddy (default 9527)
	TZ        string `json:"tz"`         // e.g. Asia/Shanghai
	Source    string `json:"source"`     // auto | upload | release | url
	BinaryURL string `json:"binary_url"` // for SourceURL
	AllowExec bool   `json:"allow_exec"` // DASHBORD_ALLOW_EXEC=1 (off by default)
}

var (
	domainRe = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	tzRe     = regexp.MustCompile(`^[A-Za-z_]+(/[A-Za-z0-9_+-]+){0,2}$|^UTC$`)
)

// Normalize validates and fills defaults.
func (o *Options) Normalize() error {
	o.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(o.Domain), "."))
	if !domainRe.MatchString(o.Domain) || net.ParseIP(o.Domain) != nil {
		return errors.New("请填写有效的域名（例如 dash.example.com），HTTPS 证书需要域名")
	}
	if o.Port == 0 {
		o.Port = 9527
	}
	if o.Port < 1024 || o.Port > 65535 {
		return errors.New("面板端口需在 1024–65535 之间")
	}
	o.TZ = strings.TrimSpace(o.TZ)
	if o.TZ == "" {
		o.TZ = "Asia/Shanghai"
	}
	if !tzRe.MatchString(o.TZ) {
		return fmt.Errorf("无效的时区: %s", o.TZ)
	}
	if _, err := time.LoadLocation(o.TZ); err != nil {
		return fmt.Errorf("无效的时区: %s", o.TZ)
	}
	switch o.Source {
	case "":
		o.Source = SourceAuto
	case SourceAuto, SourceUpload, SourceRelease:
	case SourceURL:
		u := strings.TrimSpace(o.BinaryURL)
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return errors.New("自定义下载地址需以 http:// 或 https:// 开头")
		}
		o.BinaryURL = u
	default:
		return fmt.Errorf("未知的程序来源: %s", o.Source)
	}
	return nil
}

// URL is the public address of the panel.
func (o Options) URL() string { return "https://" + o.Domain }

func (o Options) listen() string { return "127.0.0.1:" + strconv.Itoa(o.Port) }

// RenderUnit renders the systemd unit running Dashbord in the server profile.
func (o Options) RenderUnit() string {
	var b strings.Builder
	b.WriteString("# Managed by Dashbord (部署 Dashbord 服务器)\n")
	b.WriteString("[Unit]\nDescription=Dashbord (server profile)\nAfter=network-online.target\nWants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "User=%s\n", User)
	fmt.Fprintf(&b, "ExecStart=%s\n", BinPath)
	env := []string{
		"DASHBORD_PROFILE=server",
		"DASHBORD_ADDR=" + o.listen(),
		"DASHBORD_DATA_DIR=" + DataDir,
		"DASHBORD_ALLOWED_HOSTS=" + o.Domain,
		"TZ=" + o.TZ,
	}
	if o.AllowExec {
		env = append(env, "DASHBORD_ALLOW_EXEC=1")
	}
	for _, e := range env {
		fmt.Fprintf(&b, "Environment=%s\n", e)
	}
	b.WriteString("Restart=on-failure\nRestartSec=3\n\n[Install]\nWantedBy=multi-user.target\n")
	return b.String()
}

// RenderCaddySite renders the HTTPS reverse proxy. SSE must not be buffered (flush_interval -1);
// WebSockets need nothing extra. Caddy sets X-Forwarded-For/Proto, which Dashbord trusts from loopback.
func (o Options) RenderCaddySite() string {
	return fmt.Sprintf(`# Managed by Dashbord (部署 Dashbord 服务器)
%s {
	encode zstd gzip
	reverse_proxy %s {
		flush_interval -1
	}
}
`, o.Domain, o.listen())
}

// GoArch maps `uname -m` to a Go architecture name.
func GoArch(uname string) (string, error) {
	switch strings.TrimSpace(uname) {
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	}
	return "", fmt.Errorf("暂不支持的 CPU 架构: %s（仅支持 x86_64 与 arm64）", strings.TrimSpace(uname))
}

// RenderFetchScript downloads the binary on the host into stagedPath (for release / url sources).
func (o Options) RenderFetchScript(arch, stagedPath string) string {
	q := sshkit.ShellQuote
	var url string
	if o.Source == SourceURL {
		url = "URL=" + q(o.BinaryURL)
	} else {
		url = fmt.Sprintf(`URL=$(curl -fsSL %s | grep -o '"browser_download_url": *"[^"]*_linux_%s\.tar\.gz"' | head -n1 | sed 's/.*"\(http[^"]*\)"$/\1/')
if [ -z "$URL" ]; then echo "未在最新 Release 中找到 linux_%s 的安装包" >&2; exit 1; fi`, q(ReleaseAPI), arch, arch)
	}
	return fmt.Sprintf(`set -e
command -v curl >/dev/null 2>&1 || { echo "目标机器缺少 curl" >&2; exit 1; }
%s
echo "下载: $URL"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
curl -fL --retry 2 -o "$TMP/pkg" "$URL"
if tar -tzf "$TMP/pkg" >/dev/null 2>&1; then
  tar -xzf "$TMP/pkg" -C "$TMP"
  BIN=$(find "$TMP" -type f -name dashbord | head -n1)
else
  BIN="$TMP/pkg"
fi
[ -n "$BIN" ] && [ -s "$BIN" ] || { echo "安装包中没有找到 dashbord 程序" >&2; exit 1; }
install -m 0755 "$BIN" %s
`, url, q(stagedPath))
}

// RenderInstallScript installs the staged binary, the service user, the unit, and starts the
// service, then waits for /api/health on the loopback port. Runs as root.
func (o Options) RenderInstallScript(stagedPath string) string {
	q := sshkit.ShellQuote
	return fmt.Sprintf(`set -e
if ! command -v systemctl >/dev/null 2>&1; then echo "目标机器不是 systemd 系统" >&2; exit 1; fi
if ! id -u %[1]s >/dev/null 2>&1; then
  useradd --system --create-home --home-dir %[2]s --shell /usr/sbin/nologin %[1]s 2>/dev/null \
    || useradd -r -m -d %[2]s -s /sbin/nologin %[1]s
  echo "已创建服务用户 %[1]s"
fi
mkdir -p %[3]s
chown -R %[1]s: %[2]s
chmod 700 %[3]s
install -m 0755 %[4]s %[5]s
rm -f %[4]s
echo "程序已安装到 %[5]s（$(%[5]s --version 2>/dev/null || echo 未知版本)）"
systemctl daemon-reload
systemctl enable %[6]s >/dev/null 2>&1
systemctl restart %[6]s
for i in $(seq 1 60); do
  if curl -fsS -m 2 http://%[7]s/api/health >/dev/null 2>&1; then echo "Dashbord 已启动（%[7]s）"; exit 0; fi
  sleep 0.5
done
echo "Dashbord 启动超时，最近日志：" >&2
journalctl -u %[6]s -n 30 --no-pager >&2 || true
exit 1
`, User, q(HomeDir), q(DataDir), q(stagedPath), BinPath, ServiceName, o.listen())
}

// SetupTokenScript prints the newest one-time setup token from the service log (empty when a
// password is already set, e.g. on a reinstall).
func SetupTokenScript() string {
	return fmt.Sprintf(`journalctl -u %s -n 400 --no-pager -o cat 2>/dev/null | grep '初始化令牌' | tail -n1 | grep -o '[0-9a-f]\{32\}$' || true`, ServiceName)
}

// APICallScript calls the local panel API with a bearer token. The token is passed as a header on
// stdin and the JSON body comes from bodyPath (0600, removed afterwards), so no secret ever appears
// on a command line (visible in ps / /proc).
func (o Options) APICallScript(method, path, token, bodyPath string, timeout time.Duration) string {
	q := sshkit.ShellQuote
	return fmt.Sprintf(`set -e
OUT=$(mktemp)
trap 'rm -f %[5]s "$OUT"' EXIT
CODE=$(curl -sS -m %[6]d -o "$OUT" -w '%%{http_code}' -X %[1]s -H 'Content-Type: application/json' -H @- --data-binary @%[5]s http://%[2]s%[3]s <<'HDR'
Authorization: Bearer %[4]s
HDR
)
if [ "$CODE" -ge 300 ]; then echo "HTTP $CODE: $(cat "$OUT")" >&2; exit 1; fi
cat "$OUT"
`, method, o.listen(), path, token, q(bodyPath), int(timeout.Seconds()))
}
