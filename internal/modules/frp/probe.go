package frp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	frpkit "dashbord/internal/frp"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// A tunnel can be "online" on frps while nothing listens behind it on the client machine;
// visitors then just see the connection close. The probe checks the local side from the
// client's own machine (TCP connect), so the UI can say so.

const probeTimeout = 3 * time.Second

type probeTarget struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
}

type probeResult struct {
	OK bool `json:"ok"`
	// Unknown is set when the check could not run (SSH failed, no bash on the host...).
	Unknown bool   `json:"unknown,omitempty"`
	Error   string `json:"error,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

// probeable reports whether a tunnel has a local TCP service worth checking.
func probeable(p *store.FrpProxy) bool {
	if !p.Enabled || p.LocalPort <= 0 {
		return false
	}
	switch p.Type {
	case frpkit.TypeTCP, frpkit.TypeHTTP, "https", frpkit.TypeSTCP, frpkit.TypeXTCP:
		return true
	}
	return false // udp cannot be checked by connecting; visitors listen themselves
}

func dialAddr(ip string) string {
	switch strings.TrimSpace(ip) {
	case "", "0.0.0.0", "::", "[::]":
		return "127.0.0.1"
	}
	return strings.Trim(strings.TrimSpace(ip), "[]")
}

// probeHint guesses what is missing behind a well-known port.
func probeHint(port int, darwin bool) string {
	switch port {
	case 22:
		if darwin {
			return "SSH 服务未开启？在「系统设置 → 通用 → 共享」中打开「远程登录」"
		}
		return "sshd 未运行？执行 sudo systemctl enable --now sshd（部分系统服务名为 ssh）"
	case 3389:
		return "远程桌面服务未开启？"
	case 5900:
		return "屏幕共享 / VNC 服务未开启？"
	}
	return "对应程序未启动，或只监听在其他地址上"
}

// probe checks targets from the machine hostID ("" = this machine).
func (m *Module) probe(ctx context.Context, hostID string, targets []probeTarget) []probeResult {
	out := make([]probeResult, len(targets))
	if len(targets) == 0 {
		return out
	}
	if hostID == "" {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, t := range targets {
			wg.Add(1)
			go func(idx int, tgt probeTarget) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				d := net.Dialer{Timeout: probeTimeout}
				conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(dialAddr(tgt.IP), strconv.Itoa(tgt.Port)))
				if err != nil {
					msg := "无法连接"
					if strings.Contains(err.Error(), "refused") {
						msg = "连接被拒绝，没有程序在监听"
					} else if strings.Contains(err.Error(), "timeout") {
						msg = "连接超时"
					}
					out[idx] = probeResult{Error: msg, Hint: probeHint(tgt.Port, m.goos == "darwin")}
					return
				}
				conn.Close()
				out[idx] = probeResult{OK: true}
			}(i, t)
		}
		wg.Wait()
		return out
	}

	unknown := func(msg string) []probeResult {
		for i := range out {
			out[i] = probeResult{Unknown: true, Error: msg}
		}
		return out
	}
	client, err := m.dialHost(ctx, hostID)
	if err != nil {
		return unknown("无法通过 SSH 检查: " + err.Error())
	}
	defer client.Close()
	var b strings.Builder
	// Support Linux (bash/timeout/nc), macOS (nc -G), and minimal Alpine hosts without bash.
	fmt.Fprintf(&b, `chk() {
  if command -v bash >/dev/null 2>&1 && command -v timeout >/dev/null 2>&1; then
    timeout %[1]d bash -c 'exec 3<>"/dev/tcp/$0/$1"' "$1" "$2" 2>/dev/null
  elif command -v nc >/dev/null 2>&1; then
    if [ "$(uname -s)" = "Darwin" ]; then nc -z -G %[1]d -w %[1]d "$1" "$2" >/dev/null 2>&1
    else nc -z -w %[1]d "$1" "$2" >/dev/null 2>&1; fi
  elif command -v bash >/dev/null 2>&1; then
    bash -c 'exec 3<>"/dev/tcp/$0/$1"' "$1" "$2" 2>/dev/null
  else
    return 2
  fi
}
`, int(probeTimeout/time.Second))
	for i, t := range targets {
		fmt.Fprintf(&b, "chk %s %d; rc=$?; if [ $rc -eq 0 ]; then echo \"P%d OK\"; elif [ $rc -eq 2 ]; then echo \"P%d NOTOOL\"; else echo \"P%d FAIL\"; fi\n", shellQuote(dialAddr(t.IP)), t.Port, i, i, i)
	}
	res, err := client.Run(b.String())
	if err != nil && res == "" {
		return unknown("检查失败: " + err.Error())
	}
	for i := range out {
		out[i] = probeResult{Unknown: true, Error: "检查无结果"}
	}
	for _, line := range strings.Split(res, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || !strings.HasPrefix(f[0], "P") {
			continue
		}
		i, err := strconv.Atoi(f[0][1:])
		if err != nil || i < 0 || i >= len(out) {
			continue
		}
		switch f[1] {
		case "OK":
			out[i] = probeResult{OK: true}
		case "NOTOOL":
			out[i] = probeResult{Unknown: true, Error: "目标机器缺少 bash/nc，无法检查"}
		default:
			out[i] = probeResult{Error: "无法连接，没有程序在监听", Hint: probeHint(targets[i].Port, client.Host().IsDarwin())}
		}
	}
	return out
}

func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

// probeClient checks every probeable tunnel of a client, keyed by tunnel id.
func (m *Module) probeClient(ctx context.Context, c *store.FrpClient) map[string]probeResult {
	proxies, err := m.st.ListFrpProxies(c.ID)
	if err != nil {
		return nil
	}
	var ids []string
	var targets []probeTarget
	for _, p := range proxies {
		if probeable(p) {
			ids = append(ids, p.ID)
			targets = append(targets, probeTarget{IP: p.LocalIP, Port: p.LocalPort})
		}
	}
	res := m.probe(ctx, c.HostID, targets)
	out := make(map[string]probeResult, len(ids))
	for i, id := range ids {
		out[id] = res[i]
	}
	return out
}

// probeWarning describes a just-saved tunnel whose local service does not answer ("" = fine).
func (m *Module) probeWarning(ctx context.Context, c *store.FrpClient, p *store.FrpProxy) string {
	if !probeable(p) {
		return ""
	}
	r := m.probe(ctx, c.HostID, []probeTarget{{IP: p.LocalIP, Port: p.LocalPort}})[0]
	if r.OK || r.Unknown {
		return ""
	}
	where := "本机"
	if !c.IsLocal() {
		where = c.HostName
		if where == "" {
			where = "客户端机器"
		}
	}
	return fmt.Sprintf("隧道已生效，但%s上 %s:%d 没有服务在响应（%s），外部访问会连不上", where, dialAddr(p.LocalIP), p.LocalPort, r.Hint)
}

// handleProbe checks one address from a client's machine, or from a machine that has no
// client yet (host_id, or local for this machine).
func (m *Module) handleProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientID string `json:"client_id"`
		HostID   string `json:"host_id"`
		Local    bool   `json:"local"`
		IP       string `json:"ip"`
		Port     int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Port <= 0 || body.Port > 65535 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("端口不正确"))
		return
	}
	hostID := body.HostID
	if body.ClientID != "" {
		c, err := m.st.GetFrpClient(body.ClientID)
		if err != nil {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该客户端"))
			return
		}
		hostID = c.HostID
	} else if !body.Local && hostID == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少要检查的机器"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	httpx.WriteJSON(w, http.StatusOK, m.probe(ctx, hostID, []probeTarget{{IP: body.IP, Port: body.Port}})[0])
}
