package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"dashbord/internal/cmdkit"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func (t *Integration) Mount(r chi.Router) {
	r.Get("/status", t.handleStatus)
	r.Get("/netcheck", t.handleNetcheck)
	r.Get("/accounts", t.handleAccounts)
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
		// Locally the key goes through a 0600 temp file so it never shows up in the process list.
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
			args = append(args, "--auth-key=file:"+f.Name())
		} else {
			args = append(args, "--auth-key="+in.AuthKey)
		}
		args = append(args, "--timeout=45s")
		if _, err := c.write(ctx, args...); err != nil {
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
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已将 " + u + " 设为 Tailscale operator，之后的操作无需 sudo"})
}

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
