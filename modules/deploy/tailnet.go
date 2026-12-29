package deploy

// 加入 tailnet: install Tailscale on a managed host and log it into the tailnet with a pre-auth key
// (typed in, or generated on the Headscale machine through the Tailscale integration), then record
// its Tailscale IPs and optionally switch the host's SSH address to the tailnet IP.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/sshkit"
)

// TailnetKeyFunc creates a single-use pre-auth key for a Headscale user ("" = the saved user).
type TailnetKeyFunc func(ctx context.Context, user string) (string, error)

type tailnetJoinRequest struct {
	LoginServer   string `json:"login_server"` // "" = Tailscale's own control server
	AuthKey       string `json:"auth_key"`
	GenerateKey   bool   `json:"generate_key"` // create the key on the Headscale machine
	User          string `json:"user"`         // Headscale user for GenerateKey
	Hostname      string `json:"hostname"`
	AcceptRoutes  bool   `json:"accept_routes"`
	SwitchAddress bool   `json:"switch_address"` // use the Tailscale IPv4 as the SSH address afterwards
}

var (
	authKeyRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{16,200}$`)
	tsHostnameRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	tsIPsLinePrefx = "DASHBORD_TS_IPS="
)

func (in *tailnetJoinRequest) normalize() error {
	in.LoginServer = strings.TrimRight(strings.TrimSpace(in.LoginServer), "/")
	in.AuthKey = strings.TrimSpace(in.AuthKey)
	in.User = strings.TrimSpace(in.User)
	in.Hostname = strings.TrimSpace(in.Hostname)
	if in.LoginServer != "" {
		u, err := url.Parse(in.LoginServer)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(in.LoginServer, " '\"`$\\") {
			return fmt.Errorf("控制服务器地址需为 http(s):// 开头的 URL: %s", in.LoginServer)
		}
	}
	if !in.GenerateKey && !authKeyRe.MatchString(in.AuthKey) {
		return errors.New("请填写有效的预授权密钥（auth key），或选择在 Headscale 上自动生成")
	}
	if in.GenerateKey && in.LoginServer == "" {
		return errors.New("自动生成密钥需要 Headscale 控制服务器地址")
	}
	if in.Hostname != "" && !tsHostnameRe.MatchString(in.Hostname) {
		return errors.New("节点名只能包含字母、数字和连字符（不超过 63 个字符）")
	}
	return nil
}

// renderTailnetJoinScript is run under sudo. The key reaches tailscale through a 0600 file
// (--auth-key=file:…) so it never shows up in the process list; the staged script itself is 0600
// and deletes itself when it starts.
func renderTailnetJoinScript(in tailnetJoinRequest, key string) string {
	args := []string{"up", "--reset", `--auth-key="file:$KF"`, "--timeout=90s"}
	if in.LoginServer != "" {
		args = append(args, "--login-server="+sshkit.ShellQuote(in.LoginServer))
	}
	if in.Hostname != "" {
		args = append(args, "--hostname="+sshkit.ShellQuote(in.Hostname))
	}
	if in.AcceptRoutes {
		args = append(args, "--accept-routes")
	}
	keyB64 := base64.StdEncoding.EncodeToString([]byte(key))
	return `TS=$(command -v tailscale 2>/dev/null)
if [ -z "$TS" ] && [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then TS=/Applications/Tailscale.app/Contents/MacOS/Tailscale; fi
if [ -z "$TS" ]; then
  if [ "$(uname -s)" = Darwin ]; then
    echo "这台 Mac 未安装 Tailscale：请先安装 Tailscale.app（或 brew install tailscale 并 sudo tailscaled install-system-daemon）" >&2
    exit 1
  fi
  echo "[1/3] 安装 Tailscale（官方脚本 https://tailscale.com/install.sh）"
  if command -v curl >/dev/null 2>&1; then curl -fsSL https://tailscale.com/install.sh | sh
  elif command -v wget >/dev/null 2>&1; then wget -qO- https://tailscale.com/install.sh | sh
  else echo "缺少 curl / wget，无法下载安装脚本" >&2; exit 1; fi
  TS=$(command -v tailscale 2>/dev/null)
  [ -n "$TS" ] || { echo "安装后仍找不到 tailscale 命令" >&2; exit 1; }
else
  echo "[1/3] 已安装 Tailscale：$("$TS" version 2>/dev/null | head -n1)"
fi
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl enable --now tailscaled >/dev/null 2>&1 || systemctl start tailscaled
fi
i=0; while [ $i -lt 15 ] && ! "$TS" status --json >/dev/null 2>&1; do sleep 1; i=$((i+1)); done
echo "[2/3] 加入 tailnet"
STATE=$("$TS" status --json 2>/dev/null | sed -n 's/^ *"BackendState": *"\([A-Za-z]*\)".*/\1/p' | head -n1)
if [ "$STATE" = Running ]; then
  echo "这台机器已在 tailnet 中，跳过登录（如需换到其他 tailnet，请先在该机器上执行 tailscale logout）"
else
  KF=$(mktemp); chmod 600 "$KF"
  trap 'rm -f "$KF"' EXIT INT TERM
  printf '%s' '` + keyB64 + `' | base64 -d > "$KF" 2>/dev/null || printf '%s' '` + keyB64 + `' | base64 -D > "$KF"
  "$TS" ` + strings.Join(args, " ") + `
  rc=$?; rm -f "$KF"; trap - EXIT INT TERM
  [ $rc -eq 0 ] || { echo "tailscale up 失败（退出码 $rc）" >&2; exit $rc; }
  echo "已加入 tailnet"
fi
echo "[3/3] 读取 Tailscale 地址"
echo "` + tsIPsLinePrefx + `$("$TS" ip 2>/dev/null | tr '\n' ' ')"
`
}

// handleTailnetJoin: POST /hosts/{id}/tailnet-join starts the join as a background init task.
func (s *Server) handleTailnetJoin(w http.ResponseWriter, r *http.Request) {
	var in tailnetJoinRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if err := in.normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.GenerateKey && s.TailnetKey == nil {
		writeErr(w, http.StatusBadRequest, errors.New("无法自动生成密钥：Tailscale 集成不可用"))
		return
	}
	host, err := s.Store.GetHost(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}

	job := func(ctx context.Context, h *deploymodel.Host, emit func(string)) error {
		key := in.AuthKey
		if in.GenerateKey {
			emit("在 Headscale 上生成一次性预授权密钥（30 分钟有效）...")
			k, err := s.TailnetKey(ctx, in.User)
			if err != nil {
				return err
			}
			key = k
			emit("已生成预授权密钥")
		}
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h.Connection(), 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()

		where := "Tailscale 官方控制服务器"
		if in.LoginServer != "" {
			where = in.LoginServer
		}
		emit("========================================")
		emit("加入 tailnet · " + where)
		emit("========================================")
		var ips []string
		out, err := client.RunSudoStream(ctx, renderTailnetJoinScript(in, key), func(line string) {
			if rest, ok := strings.CutPrefix(line, tsIPsLinePrefx); ok {
				ips = monitor.ParseIPs(rest)
				return
			}
			emit(strings.ReplaceAll(line, key, "***"))
		})
		if err != nil {
			if strings.Contains(out, "sudo") && strings.Contains(out, "password") {
				return fmt.Errorf("需要 sudo 权限: %w（可在机器设置中保存 sudo 密码）", err)
			}
			return fmt.Errorf("加入 tailnet 失败: %w", err)
		}
		if len(ips) == 0 {
			return errors.New("已执行 tailscale up，但未读取到 Tailscale 地址；请在该机器上检查 tailscale status")
		}
		if err := s.Store.SetHostTailscaleIPs(h.ID, ips); err != nil {
			return err
		}
		emit("Tailscale 地址: " + strings.Join(ips, ", "))
		client.Close()
		_, _ = monitor.ProbeHost(ctx, s.Store, h.ID, s.probeFRP)

		if in.SwitchAddress {
			s.switchToTailnetIP(ctx, h, ips, emit)
		}
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "加入 tailnet", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// switchToTailnetIP points the host's SSH address at its Tailscale IPv4 once dashbord can reach it
// there (same jump/proxy settings). A failed check keeps the old address: never lock the host out.
func (s *Server) switchToTailnetIP(ctx context.Context, h *deploymodel.Host, ips []string, emit func(string)) {
	var v4 string
	for _, ip := range ips {
		if p := net.ParseIP(ip); p != nil && p.To4() != nil {
			v4 = ip
			break
		}
	}
	if v4 == "" || v4 == h.Host {
		return
	}
	cur, err := s.Store.GetHost(h.ID)
	if err != nil {
		emit("切换 SSH 地址失败: " + err.Error())
		return
	}
	emit(fmt.Sprintf("检查能否经 Tailscale 地址 %s 连接...", v4))
	try := *cur
	try.Host = v4
	var c *sshkit.Client
	for attempt := 0; attempt < 6; attempt++ { // the new node may need a few seconds to be reachable
		if c, err = sshkit.DialContext(ctx, try.Connection(), 10*time.Second); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	if err != nil {
		emit(fmt.Sprintf("经 %s 连接失败，保留原地址 %s（本机未加入同一 tailnet，或需要设置跳板机）: %v", v4, cur.Host, err))
		return
	}
	_ = c.Close()
	if err := s.Store.SetHostAddress(h.ID, v4); err != nil {
		emit("切换 SSH 地址失败: " + err.Error())
		return
	}
	emit(fmt.Sprintf("SSH 地址已从 %s 切换为 Tailscale 地址 %s；确认无误后可在云厂商安全组中关闭公网 22 端口", cur.Host, v4))
}
