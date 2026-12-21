package tailscale

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func (t *Integration) Mount(r chi.Router) {
	r.Get("/status", t.handleStatus)
	r.Get("/netcheck", t.handleNetcheck)
	r.Get("/derp-map", t.handleDerpMap)
	r.Get("/accounts", t.handleAccounts)
	r.Get("/profiles", t.handleListProfiles)
	r.Post("/profiles", t.handleSaveProfile)
	r.Delete("/profiles/{id}", t.handleDeleteProfile)
	r.Post("/ping-batch", t.handlePingBatch)
	r.Get("/join-info", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		httpx.WriteJSON(w, http.StatusOK, t.JoinInfo(ctx))
	})
	r.Post("/up", t.action(func(ctx context.Context, c *cli, _ json.RawMessage) (string, error) {
		_, err := c.write(ctx, "up", "--timeout=20s")
		return "已连接", err
	}))
	r.Post("/down", t.action(func(ctx context.Context, c *cli, _ json.RawMessage) (string, error) {
		_, err := c.write(ctx, "down")
		return "已断开", err
	}))
	r.Post("/logout", t.action(func(ctx context.Context, c *cli, _ json.RawMessage) (string, error) {
		_, err := c.write(ctx, "logout")
		return "已登出当前账号", err
	}))
	r.Post("/login", t.action(t.login))
	r.Post("/set", t.action(setPrefs))
	r.Post("/switch", t.action(switchAccount))
	r.Post("/ping", t.action(ping))
	r.Post("/operator", t.handleOperator)
	r.Post("/headscale-user", t.handleHeadscaleUser)
	r.Post("/approve", t.handleApprove)
}

// handleHeadscaleUser saves the Headscale user used in the register command.
func (t *Integration) handleHeadscaleUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		User string `json:"user"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	in.User = strings.TrimSpace(in.User)
	if in.User != "" && !headscaleUserRe.MatchString(in.User) {
		fail(w, http.StatusBadRequest, errors.New("用户名只能包含字母、数字以及 . _ @ + -"))
		return
	}
	if err := t.saveSetting("headscale_user", in.User); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已保存 Headscale 用户"})
}

// SetHeadscaleHost remembers where Headscale runs (after a dashbord install) unless already set.
func (t *Integration) SetHeadscaleHost(target string) (bool, error) {
	cur, err := t.st.GetConnector(ID)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(cur.Settings["headscale_host"]) != "" {
		return false, nil
	}
	return true, t.saveSetting("headscale_host", target)
}

// SetHeadscaleUser remembers the Headscale user unless one is already saved (e.g. after a Headscale
// install created its initial user). It returns whether the setting changed.
func (t *Integration) SetHeadscaleUser(user string) (bool, error) {
	user = strings.TrimSpace(user)
	if user == "" || !headscaleUserRe.MatchString(user) {
		return false, nil
	}
	cur, err := t.st.GetConnector(ID)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(cur.Settings["headscale_user"]) != "" {
		return false, nil
	}
	return true, t.saveSetting("headscale_user", user)
}

// saveSetting writes one setting into the saved connector config and the live copy.
func (t *Integration) saveSetting(key, value string) error {
	cur, err := t.st.GetConnector(ID)
	if err != nil {
		return err
	}
	settings := map[string]string{}
	for k, v := range cur.Settings {
		settings[k] = v
	}
	settings[key] = value
	saved, err := t.st.SaveConnector(ID, store.ConnectorInput{Enabled: cur.Enabled, Settings: settings})
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.cfg.Settings = saved.Settings
	t.cfg.Secrets = saved.Secrets
	t.cfg.Enabled = saved.Enabled
	t.mu.Unlock()
	return nil
}

func fail(w http.ResponseWriter, code int, err error) {
	httpx.WriteJSON(w, code, map[string]string{"error": err.Error()})
}

// badRequest marks validation errors so they map to HTTP 400 instead of 502.
type badRequest struct{ error }

func bad(msg string) error { return badRequest{errors.New(msg)} }

func (t *Integration) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := t.collect(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (t *Integration) handleNetcheck(w http.ResponseWriter, r *http.Request) {
	c, err := t.cliFor(t.config())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, err := c.read(ctx, "netcheck", "--format=json")
	body := jsonPart(out)
	if !json.Valid(body) {
		if err == nil {
			err = errors.New("netcheck 输出无法解析")
		}
		fail(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func (t *Integration) handleAccounts(w http.ResponseWriter, r *http.Request) {
	c, err := t.cliFor(t.config())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// Listing profiles needs operator rights, same as writes.
	out, err := c.write(ctx, "switch", "--list", "--json")
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	var list []map[string]any
	if err := json.Unmarshal(jsonPart(out), &list); err != nil {
		fail(w, http.StatusBadGateway, errors.New("解析账号列表失败"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"accounts": list})
}

type actionFn func(ctx context.Context, c *cli, body json.RawMessage) (string, error)

// action wraps a write command: decode body, run with a timeout, return {"ok","message","output"}.
func (t *Integration) action(fn actionFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := t.cliFor(t.config())
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		var body json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil && err.Error() != "EOF" {
			fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		msg, err := fn(ctx, c, body)
		if err != nil {
			var br badRequest
			if errors.As(err, &br) {
				fail(w, http.StatusBadRequest, err)
			} else {
				fail(w, http.StatusBadGateway, err)
			}
			return
		}
		t.invalidateCache()
		if t.Bus != nil {
			t.Bus.Publish(events.Event{Type: events.TypeTailscaleChanged, Source: ID, Summary: msg})
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
	}
}

// LoginInput is POST /login. Without an auth key the login is interactive: the CLI returns after a
// short wait and the auth URL appears in /status for the user to open.
type LoginInput struct {
	LoginServer  string `json:"login_server"`
	AuthKey      string `json:"auth_key"`
	Hostname     string `json:"hostname"`
	AcceptRoutes bool   `json:"accept_routes"`
}

func (t *Integration) login(ctx context.Context, c *cli, body json.RawMessage) (string, error) {
	var in LoginInput
	if len(body) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			return "", bad("请求格式错误")
		}
	}
	server, err := validLoginServer(strings.TrimSpace(in.LoginServer))
	if err != nil {
		return "", badRequest{err}
	}
	in.Hostname = strings.TrimSpace(in.Hostname)
	if in.Hostname != "" && !hostnameRe.MatchString(in.Hostname) {
		return "", bad("主机名只能包含字母、数字和连字符")
	}
	in.AuthKey = strings.TrimSpace(in.AuthKey)
	if in.AuthKey != "" && !authKeyRe.MatchString(in.AuthKey) {
		return "", bad("预授权密钥格式不正确")
	}

	args := []string{"login"}
	if server != "" {
		args = append(args, "--login-server="+server)
	}
	if in.Hostname != "" {
		args = append(args, "--hostname="+in.Hostname)
	}
	if in.AcceptRoutes {
		args = append(args, "--accept-routes")
	}
	if in.AuthKey != "" {
		// Pass auth key via a 0600 temp file both locally and remotely so it never appears in
		// process tables (`ps`), SSH command strings, or sudo audit logs.
		if !c.remote {
			f, err := os.CreateTemp("", "dashbord-tskey-*")
			if err != nil {
				return "", err
			}
			defer os.Remove(f.Name())
			_, werr := f.WriteString(in.AuthKey)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				return "", errors.New("写入临时密钥文件失败")
			}
			args = append(args, "--auth-key=file:"+f.Name(), "--timeout=45s")
			if _, err := c.write(ctx, args...); err != nil {
				return "", err
			}
			return "已使用预授权密钥登录", nil
		}
		// Remote target over SSH: create a 0600 temp file with EXIT trap inside sh -c.
		args = append(args, "--timeout=45s")
		keyB64 := base64.StdEncoding.EncodeToString([]byte(in.AuthKey))
		quotedArgs := make([]string, 0, len(args)+1)
		quotedArgs = append(quotedArgs, sshkit.ShellQuote(c.bin))
		for _, a := range args {
			quotedArgs = append(quotedArgs, sshkit.ShellQuote(a))
		}
		script := fmt.Sprintf(
			`KF=$(mktemp); chmod 600 "$KF"; trap 'rm -f "$KF"' EXIT INT TERM; (printf '%%s' %s | base64 -d > "$KF" 2>/dev/null || printf '%%s' %s | base64 -D > "$KF"); %s "--auth-key=file:$KF"`,
			sshkit.ShellQuote(keyB64), sshkit.ShellQuote(keyB64), strings.Join(quotedArgs, " "),
		)
		if _, err := c.exec.Run(ctx, cmdkit.Cmd{Name: "sh", Args: []string{"-c", script}, Sudo: c.sudo}); err != nil {
			if isAccessDenied(err.Error()) {
				return "", errors.New("远端 tailscaled 拒绝了该操作：请在远端机器执行 sudo tailscale set --operator=<SSH用户>，或在 Tailscale 设置中改为通过 sudo 执行")
			}
			return "", err
		}
		return "已使用预授权密钥登录", nil
	}
	// Interactive: return quickly; the backend keeps waiting and exposes AuthURL in status.
	args = append(args, "--timeout=5s")
	_, err = c.write(ctx, args...)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "timeout") && !strings.Contains(err.Error(), "context deadline") {
		return "", err
	}
	return "请在浏览器中打开状态里显示的登录链接完成授权", nil
}

// SetInput is POST /set; nil fields are left unchanged.
type SetInput struct {
	ExitNode          *string  `json:"exit_node"`
	ExitNodeAllowLAN  *bool    `json:"exit_node_allow_lan_access"`
	AcceptRoutes      *bool    `json:"accept_routes"`
	AcceptDNS         *bool    `json:"accept_dns"`
	AdvertiseExitNode *bool    `json:"advertise_exit_node"`
	AdvertiseRoutes   []string `json:"advertise_routes"`
	ShieldsUp         *bool    `json:"shields_up"`
	SSH               *bool    `json:"ssh"`
	Hostname          *string  `json:"hostname"`
}

func boolFlag(name string, v bool) string {
	if v {
		return "--" + name + "=true"
	}
	return "--" + name + "=false"
}

func setArgs(in SetInput) ([]string, error) {
	args := []string{"set"}
	if in.ExitNode != nil {
		n := strings.TrimSpace(*in.ExitNode)
		if err := validPeer(n); err != nil {
			return nil, badRequest{err}
		}
		args = append(args, "--exit-node="+n)
	}
	for _, f := range []struct {
		name string
		v    *bool
	}{
		{"exit-node-allow-lan-access", in.ExitNodeAllowLAN},
		{"accept-routes", in.AcceptRoutes},
		{"accept-dns", in.AcceptDNS},
		{"advertise-exit-node", in.AdvertiseExitNode},
		{"shields-up", in.ShieldsUp},
		{"ssh", in.SSH},
	} {
		if f.v != nil {
			args = append(args, boolFlag(f.name, *f.v))
		}
	}
	if in.AdvertiseRoutes != nil {
		routes, err := validRoutes(in.AdvertiseRoutes)
		if err != nil {
			return nil, badRequest{err}
		}
		args = append(args, "--advertise-routes="+strings.Join(routes, ","))
	}
	if in.Hostname != nil {
		h := strings.TrimSpace(*in.Hostname)
		if h != "" && !hostnameRe.MatchString(h) {
			return nil, bad("主机名只能包含字母、数字和连字符")
		}
		args = append(args, "--hostname="+h)
	}
	if len(args) == 1 {
		return nil, bad("没有需要修改的设置")
	}
	return args, nil
}

func setPrefs(ctx context.Context, c *cli, body json.RawMessage) (string, error) {
	var in SetInput
	if err := json.Unmarshal(body, &in); err != nil {
		return "", bad("请求格式错误")
	}
	args, err := setArgs(in)
	if err != nil {
		return "", err
	}
	if _, err := c.write(ctx, args...); err != nil {
		return "", err
	}
	return "设置已更新", nil
}

func switchAccount(ctx context.Context, c *cli, body json.RawMessage) (string, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &in); err != nil || !peerRe.MatchString(strings.TrimSpace(in.ID)) {
		return "", bad("账号 ID 不正确")
	}
	if _, err := c.write(ctx, "switch", strings.TrimSpace(in.ID)); err != nil {
		return "", err
	}
	return "已切换账号", nil
}

func ping(ctx context.Context, c *cli, body json.RawMessage) (string, error) {
	var in struct {
		Peer string `json:"peer"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return "", bad("请求格式错误")
	}
	p := strings.TrimSpace(in.Peer)
	if p == "" {
		return "", bad("请选择节点")
	}
	if err := validPeer(p); err != nil {
		return "", badRequest{err}
	}
	out, err := c.read(ctx, "ping", "--c=3", "--timeout=3s", p)
	if err != nil && len(out) == 0 {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// handleOperator runs `tailscale set --operator=<dashbord user>` once with sudo, after which writes
// no longer need root. Local target only.
func (t *Integration) handleOperator(w http.ResponseWriter, r *http.Request) {
	c, err := t.cliFor(t.config())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if c.remote {
		fail(w, http.StatusBadRequest, errors.New("远程机器上的命令已经通过 SSH 用户执行，请在设置中选择「每次通过 sudo 执行」"))
		return
	}
	u := currentUser()
	if !userRe.MatchString(u) {
		fail(w, http.StatusBadRequest, errors.New("无法确定当前用户名"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := c.exec.Run(ctx, cmdkit.Cmd{Name: c.bin, Args: []string{"set", "--operator=" + u}, Sudo: true}); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	t.invalidateCache()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已将 " + u + " 设为 Tailscale operator，之后的操作无需 sudo"})
}

// ---------- Control Profiles CRUD (URL-keyed portable directory) ----------

func (t *Integration) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	if t.st == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"profiles": []store.TailscaleControlProfile{}})
		return
	}
	list, err := t.st.ListTailscaleControlProfiles()
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"profiles": list})
}

func (t *Integration) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	if t.st == nil {
		fail(w, http.StatusInternalServerError, errors.New("存储不可用"))
		return
	}
	var in struct {
		Name            string `json:"name"`
		ServerURL       string `json:"server_url"`
		HeadscaleHostID string `json:"headscale_host_id"`
		DefaultUser     string `json:"default_user"`
		APIKey          string `json:"api_key"`
		ClearAPIKey     bool   `json:"clear_api_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	srv, err := validLoginServer(strings.TrimSpace(in.ServerURL))
	if err != nil || srv == "" {
		fail(w, http.StatusBadRequest, errors.New("控制服务器地址不正确（需以 http:// 或 https:// 开头）"))
		return
	}
	in.DefaultUser = strings.TrimSpace(in.DefaultUser)
	if in.DefaultUser != "" && !headscaleUserRe.MatchString(in.DefaultUser) {
		fail(w, http.StatusBadRequest, errors.New("默认用户名只能包含字母、数字以及 . _ @ + -"))
		return
	}
	prof := store.TailscaleControlProfile{
		Name:            strings.TrimSpace(in.Name),
		ServerURL:       srv,
		HeadscaleHostID: store.SanitizeSyncHeadscaleHost(in.HeadscaleHostID),
		DefaultUser:     in.DefaultUser,
		APIKey:          strings.TrimSpace(in.APIKey),
	}
	saved, err := t.st.UpsertTailscaleControlProfile(prof, !in.ClearAPIKey)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	t.ReloadFromStore()
	if t.Bus != nil {
		t.Bus.Publish(events.Event{Type: events.TypeTailscaleChanged, Source: ID, Summary: "更新控制服务器目录"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"profile": saved})
}

func (t *Integration) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	if t.st == nil {
		fail(w, http.StatusInternalServerError, errors.New("存储不可用"))
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		fail(w, http.StatusBadRequest, errors.New("缺少控制面 ID"))
		return
	}
	if err := t.st.DeleteTailscaleControlProfile(id); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	t.ReloadFromStore()
	if t.Bus != nil {
		t.Bus.Publish(events.Event{Type: events.TypeTailscaleChanged, Source: ID, Summary: "删除控制服务器"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- DERP region name map & batch ping ----------

func (t *Integration) handleDerpMap(w http.ResponseWriter, r *http.Request) {
	cfg := t.config()
	key := cfg.Settings["target"] + "|" + cfg.Settings["binary"]
	t.derpMu.Lock()
	if t.derpMap != nil && t.derpMapKey == key && time.Since(t.derpMapAt) < 10*time.Minute {
		out := t.derpMap
		t.derpMu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"regions": out})
		return
	}
	t.derpMu.Unlock()

	c, err := t.cliFor(cfg)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := c.read(ctx, "debug", "derp-map")
	if err != nil && len(out) == 0 {
		fail(w, http.StatusBadGateway, err)
		return
	}
	var raw struct {
		Regions map[string]struct {
			RegionID   int    `json:"RegionID"`
			RegionCode string `json:"RegionCode"`
			RegionName string `json:"RegionName"`
		} `json:"Regions"`
	}
	if err := json.Unmarshal(jsonPart(out), &raw); err != nil {
		fail(w, http.StatusBadGateway, errors.New("解析 DERP 地图失败"))
		return
	}
	regions := map[int]string{}
	for k, rg := range raw.Regions {
		id := rg.RegionID
		if id == 0 {
			id, _ = strconv.Atoi(k)
		}
		name := strings.TrimSpace(rg.RegionName)
		if name == "" {
			name = strings.TrimSpace(rg.RegionCode)
		}
		if id > 0 && name != "" {
			regions[id] = name
		}
	}
	t.derpMu.Lock()
	t.derpMap = regions
	t.derpMapAt = time.Now()
	t.derpMapKey = key
	t.derpMu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"regions": regions})
}

var pingLineRe = regexp.MustCompile(`in\s+([0-9]+(?:\.[0-9]+)?)\s*(ms|µs|us|s)`)

type batchPingResult struct {
	Peer   string  `json:"peer"`
	Via    string  `json:"via,omitempty"` // direct | derp
	Relay  string  `json:"relay,omitempty"`
	RTTMs  float64 `json:"rtt_ms,omitempty"`
	Error  string  `json:"error,omitempty"`
	Output string  `json:"output,omitempty"`
}

func (t *Integration) handlePingBatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Peers []string `json:"peers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if len(in.Peers) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": map[string]batchPingResult{}})
		return
	}
	if len(in.Peers) > 32 {
		in.Peers = in.Peers[:32]
	}
	c, err := t.cliFor(t.config())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	results := map[string]batchPingResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, rawPeer := range in.Peers {
		p := strings.TrimSpace(rawPeer)
		if p == "" || validPeer(p) != nil {
			continue
		}
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out, perr := c.read(ctx, "ping", "--c=1", "--timeout=3s", target)
			txt := strings.TrimSpace(string(out))
			res := batchPingResult{Peer: target, Output: txt}
			if perr != nil && txt == "" {
				res.Error = perr.Error()
			} else {
				lower := strings.ToLower(txt)
				if strings.Contains(lower, "via derp") {
					res.Via = "derp"
					if idx := strings.Index(lower, "via derp("); idx >= 0 {
						rest := txt[idx+len("via derp("):]
						if end := strings.IndexByte(rest, ')'); end > 0 {
							res.Relay = rest[:end]
						}
					}
				} else if strings.Contains(lower, "via ") {
					res.Via = "direct"
				}
				if m := pingLineRe.FindStringSubmatch(txt); m != nil {
					if v, err := strconv.ParseFloat(m[1], 64); err == nil {
						switch m[2] {
						case "s":
							v *= 1000
						case "µs", "us":
							v /= 1000
						}
						res.RTTMs = v
					}
				}
				if res.RTTMs == 0 && perr != nil {
					res.Error = txt
				}
			}
			mu.Lock()
			results[target] = res
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": results})
}

// unused guard for connector import when needed by future routes
var _ = connector.TargetLocal

// AddLoginServer remembers a control server (e.g. after a Headscale install) in the saved settings.
// It returns whether the list changed.
func (t *Integration) AddLoginServer(server string) (bool, error) {
	n, err := validLoginServer(server)
	if err != nil || n == "" {
		return false, errors.New("控制服务器地址不正确")
	}
	cur, err := t.st.GetConnector(ID)
	if err != nil {
		return false, err
	}
	list := splitList(cur.Settings["login_servers"])
	for _, s := range list {
		if strings.EqualFold(strings.TrimRight(s, "/"), n) {
			return false, nil
		}
	}
	list = append(list, n)
	if err := t.saveSetting("login_servers", strings.Join(list, ",")); err != nil {
		return false, err
	}
	return true, nil
}

// UpsertControlProfile registers or updates a portable control server profile (e.g. after Headscale install).
func (t *Integration) UpsertControlProfile(name, serverURL, hostID, defaultUser string) (bool, error) {
	if t.st == nil {
		return false, nil
	}
	n, err := validLoginServer(serverURL)
	if err != nil || n == "" {
		return false, errors.New("控制服务器地址不正确")
	}
	_, err = t.st.UpsertTailscaleControlProfile(store.TailscaleControlProfile{
		Name:            strings.TrimSpace(name),
		ServerURL:       n,
		HeadscaleHostID: store.SanitizeSyncHeadscaleHost(hostID),
		DefaultUser:     strings.TrimSpace(defaultUser),
	}, true)
	if err != nil {
		return false, err
	}
	t.ReloadFromStore()
	return true, nil
}
