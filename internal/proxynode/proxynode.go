// Package proxynode renders a one-click self-hosted VLESS + Reality (XTLS Vision) node on a VPS
// using Xray-core. Credentials (UUID, x25519 key pair, short ID) are generated locally in Go so the
// installer never has to parse `xray x25519` output, whose format differs between Xray versions.
package proxynode

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Paths on the target host.
const (
	ConfigPath = "/usr/local/etc/xray/config.json"
	MarkerKey  = "dashbord-managed"
)

// Options are the user-facing install parameters.
type Options struct {
	Name string `json:"name"` // node name shown in proxyd
	Port int    `json:"port"` // listen port (default 443)
	// SNI is the camouflage server name; Reality forwards unauthenticated traffic to SNI:443.
	SNI          string `json:"sni"`
	Fingerprint  string `json:"fingerprint"` // uTLS fingerprint (default chrome)
	OpenFirewall bool   `json:"open_firewall"`
	Overwrite    bool   `json:"overwrite"`
}

var (
	nameRe = regexp.MustCompile(`^[\p{L}\p{N} _.@()-]{1,48}$`)
	sniRe  = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$`)
	fps    = map[string]bool{"chrome": true, "firefox": true, "safari": true, "edge": true, "ios": true, "random": true}
)

// Normalize fills defaults and validates.
func (o *Options) Normalize() error {
	o.Name = strings.TrimSpace(o.Name)
	if o.Name == "" {
		o.Name = "reality"
	}
	if !nameRe.MatchString(o.Name) {
		return errors.New("节点名称只能包含文字、数字、空格和 _ . @ ( ) -，最长 48 字符")
	}
	if o.Port == 0 {
		o.Port = 443
	}
	if o.Port < 1 || o.Port > 65535 {
		return errors.New("端口范围 1-65535")
	}
	o.SNI = strings.ToLower(strings.TrimSpace(o.SNI))
	if o.SNI == "" {
		o.SNI = "www.microsoft.com"
	}
	if !sniRe.MatchString(o.SNI) {
		return fmt.Errorf("伪装域名不合法: %s", o.SNI)
	}
	o.Fingerprint = strings.TrimSpace(o.Fingerprint)
	if o.Fingerprint == "" {
		o.Fingerprint = "chrome"
	}
	if !fps[o.Fingerprint] {
		return fmt.Errorf("不支持的指纹: %s", o.Fingerprint)
	}
	return nil
}

// Credentials are generated per install.
type Credentials struct {
	UUID       string `json:"uuid"`
	PrivateKey string `json:"-"`
	PublicKey  string `json:"public_key"`
	ShortID    string `json:"short_id"`
}

// NewCredentials generates a fresh UUID, x25519 key pair (base64url, unpadded, as Xray expects)
// and an 8-byte short ID.
func NewCredentials() (Credentials, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Credentials{}, err
	}
	sid := make([]byte, 8)
	if _, err := rand.Read(sid); err != nil {
		return Credentials{}, err
	}
	enc := base64.RawURLEncoding
	return Credentials{
		UUID:       uuid.NewString(),
		PrivateKey: enc.EncodeToString(key.Bytes()),
		PublicKey:  enc.EncodeToString(key.PublicKey().Bytes()),
		ShortID:    hex.EncodeToString(sid),
	}, nil
}

// RenderConfig returns the Xray server config.
func RenderConfig(o Options, c Credentials) (string, error) {
	cfg := map[string]any{
		"_comment": MarkerKey,
		"log":      map[string]any{"loglevel": "warning"},
		"inbounds": []any{map[string]any{
			"tag": "vless-reality", "listen": "0.0.0.0", "port": o.Port, "protocol": "vless",
			"settings": map[string]any{
				"clients":    []any{map[string]any{"id": c.UUID, "flow": "xtls-rprx-vision"}},
				"decryption": "none",
			},
			"streamSettings": map[string]any{
				"network":  "tcp",
				"security": "reality",
				"realitySettings": map[string]any{
					"dest":        net.JoinHostPort(o.SNI, "443"),
					"serverNames": []string{o.SNI},
					"privateKey":  c.PrivateKey,
					"shortIds":    []string{c.ShortID},
				},
			},
			"sniffing": map[string]any{"enabled": true, "destOverride": []string{"http", "tls", "quic"}, "routeOnly": true},
		}},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			map[string]any{"tag": "block", "protocol": "blackhole"},
		},
		"routing": map[string]any{"rules": []any{
			map[string]any{"type": "field", "ip": []string{"geoip:private"}, "outboundTag": "block"},
		}},
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	return string(b), err
}

// ShareLink returns the vless:// link for clients (proxyd manual nodes, v2rayN, ...).
func ShareLink(o Options, c Credentials, serverAddr string) string {
	q := url.Values{}
	q.Set("encryption", "none")
	q.Set("flow", "xtls-rprx-vision")
	q.Set("security", "reality")
	q.Set("sni", o.SNI)
	q.Set("fp", o.Fingerprint)
	q.Set("pbk", c.PublicKey)
	q.Set("sid", c.ShortID)
	q.Set("type", "tcp")
	u := url.URL{
		Scheme:   "vless",
		User:     url.User(c.UUID),
		Host:     net.JoinHostPort(serverAddr, strconv.Itoa(o.Port)),
		RawQuery: q.Encode(),
		Fragment: o.Name,
	}
	return u.String()
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// RenderInstallScript installs Xray (official installer), writes the config after validating it,
// opens the firewall when asked, and (re)starts the service. It refuses to replace a config that
// dashbord did not write unless Overwrite is set, and to bind a port another process already uses.
func RenderInstallScript(o Options, config string) string {
	overwrite := "0"
	if o.Overwrite {
		overwrite = "1"
	}
	firewall := "0"
	if o.OpenFirewall {
		firewall = "1"
	}
	return fmt.Sprintf(`set -euo pipefail
CONFIG=%[1]s
PORT=%[2]d
OVERWRITE=%[3]s
OPEN_FW=%[4]s
MARKER=%[5]s

if [ -f "$CONFIG" ] && ! grep -q "$MARKER" "$CONFIG" && [ "$OVERWRITE" != "1" ]; then
  echo "[错误] $CONFIG 已存在且不是 dashbord 生成的配置；如需覆盖请勾选「覆盖已有配置」"
  exit 1
fi

if command -v ss >/dev/null 2>&1; then
  OWNER=$(ss -Htlnp "sport = :$PORT" 2>/dev/null | grep -o 'users:(("[^"]*"' | head -1 | sed 's/users:(("//;s/"//' || true)
  if [ -n "$OWNER" ] && [ "$OWNER" != "xray" ]; then
    echo "[错误] 端口 $PORT 已被 $OWNER 占用，请换一个端口（例如 8443）"
    exit 1
  fi
fi

if ! command -v curl >/dev/null 2>&1; then
  if command -v apt-get >/dev/null 2>&1; then apt-get update -qq && apt-get install -y -qq curl;
  elif command -v dnf >/dev/null 2>&1; then dnf install -y -q curl;
  elif command -v yum >/dev/null 2>&1; then yum install -y -q curl;
  fi
fi

if ! command -v xray >/dev/null 2>&1 && [ ! -x /usr/local/bin/xray ]; then
  echo "[Xray] 安装 Xray-core（官方脚本 XTLS/Xray-install）..."
  bash -c "$(curl -fsSL https://github.com/XTLS/Xray-install/raw/main/install-release.sh)" @ install
else
  echo "[Xray] 已安装: $(/usr/local/bin/xray version 2>/dev/null | head -1 || xray version | head -1)"
fi
XRAY=$(command -v xray || echo /usr/local/bin/xray)

mkdir -p "$(dirname "$CONFIG")"
TMP=$(mktemp)
cat > "$TMP" <<'DASHBORD_XRAY_EOF'
%[6]s
DASHBORD_XRAY_EOF
echo "[Xray] 校验配置..."
"$XRAY" run -test -config "$TMP"
if [ -f "$CONFIG" ]; then cp -a "$CONFIG" "$CONFIG.bak-$(date +%%Y%%m%%d%%H%%M%%S)"; fi
install -m 0644 "$TMP" "$CONFIG"
rm -f "$TMP"

if [ "$OPEN_FW" = "1" ]; then
  if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
    ufw allow "$PORT/tcp" >/dev/null && echo "[防火墙] ufw 已放行 $PORT/tcp"
  elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    firewall-cmd --permanent --add-port="$PORT/tcp" >/dev/null && firewall-cmd --reload >/dev/null && echo "[防火墙] firewalld 已放行 $PORT/tcp"
  else
    echo "[防火墙] 未检测到启用中的 ufw/firewalld，跳过（云厂商安全组需自行放行 $PORT/tcp）"
  fi
fi

systemctl enable xray >/dev/null 2>&1 || true
systemctl restart xray
sleep 1
if ! systemctl is-active --quiet xray; then
  echo "[错误] xray 启动失败："
  journalctl -u xray -n 30 --no-pager || true
  exit 1
fi
echo "[Xray] VLESS-Reality 已在 $PORT/tcp 运行"
`, shq(ConfigPath), o.Port, overwrite, firewall, MarkerKey, config)
}
