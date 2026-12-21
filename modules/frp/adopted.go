package frp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// Adopted servers are edited in place: the form patches the server's own config file (keys the
// form does not know stay as they are), or the file is edited as text. Either way the change is
// verified, frps is restarted through its own service manager and the old file comes back when
// frps does not.

// Placeholders shown instead of secrets in the text editor.
const (
	hiddenToken   = "__DASHBORD_HIDDEN_TOKEN__"
	hiddenAPIPass = "__DASHBORD_HIDDEN_API_PASSWORD__"
)

var errExternal = errors.New("这是从客户端配置中导入的外部服务端，Dashbord 无法登录它所在的机器，只能修改地址、端口和 Token 记录")

func configPathOf(srv *FrpServer) string {
	if srv.ConfigPath != "" {
		return srv.ConfigPath
	}
	return frpkit.FrpsConfig
}

// readRemoteFile reads a (root-only) file on the host.
func readRemoteFile(client *sshkit.Client, p string) (string, error) {
	script, err := frpkit.ReadFileScript(p)
	if err != nil {
		return "", err
	}
	raw, err := client.RunSudo(script)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败", p)
	}
	return decodeB64Line(raw)
}

// adoptedTarget detects the adopted frps again and makes sure it is still the one on record.
func adoptedTarget(client *sshkit.Client, srv *FrpServer) (*frpkit.DetectResult, error) {
	res, err := frpkit.Detect(client, "frps")
	if err != nil {
		return nil, err
	}
	if !res.Foreign {
		return nil, errors.New("机器上已检测不到这个 frps（可能已被停止或卸载）")
	}
	if srv.ConfigPath != "" && res.ConfigPath != srv.ConfigPath {
		return nil, fmt.Errorf("检测到的 frps 配置文件（%s）与接管时记录的（%s）不一致，请删除记录后重新接管", orDash(res.ConfigPath), srv.ConfigPath)
	}
	if res.Content() == "" && res.ConfigErr != "" {
		return nil, errors.New(res.ConfigErr)
	}
	return res, nil
}

func orDash(s string) string {
	if s == "" {
		return "未知"
	}
	return s
}

// restartable explains why Dashbord cannot restart an adopted frps ("" = it can).
func restartable(service string) string {
	if strings.HasPrefix(service, "systemd:") || strings.HasPrefix(service, "docker:") {
		return ""
	}
	return "该 frps 不是由 systemd 或 Docker 管理的独立进程，Dashbord 无法自动重启它，只能查看配置"
}

// adoptedSettingsResponse is the GET settings reply for an adopted server.
func (m *Module) adoptedSettings(ctx context.Context, srv *FrpServer) (map[string]any, error) {
	out := map[string]any{
		"managed": false, "config_path": configPathOf(srv), "service": srv.Service,
		"format": frpkit.ConfigFormat(configPathOf(srv)), "editable": false, "text_editable": false,
	}
	reason := restartable(srv.Service)
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	content, err := readRemoteFile(client, configPathOf(srv))
	if err != nil {
		return nil, err
	}
	o, err := frpkit.OptionsFromConfig(frpkit.ConfigFormat(configPathOf(srv)), content)
	if err != nil && reason == "" {
		reason = err.Error()
	}
	if o != nil {
		out["has_token"] = o.Token != ""
		out["has_api_password"] = o.DashboardPass != ""
		o.Token, o.DashboardPass = "", ""
		out["options"] = o
	}
	out["editable"] = reason == "" && o != nil
	out["text_editable"] = restartable(srv.Service) == ""
	out["reason"] = reason
	return out, nil
}

// adoptedOptions merges the form into the live config's values (blank secrets keep the current
// ones) and validates it against the tunnels Dashbord manages on this server.
func (m *Module) adoptedOptions(srv *FrpServer, content string, body *settingsRequest) (*frpkit.ServerOptions, error) {
	cur, err := frpkit.OptionsFromConfig(frpkit.ConfigFormat(configPathOf(srv)), content)
	if err != nil {
		return nil, err
	}
	o := body.ServerOptions
	if strings.TrimSpace(o.Token) == "" {
		o.Token = cur.Token
	}
	if o.DashboardPass == "" {
		o.DashboardPass = cur.DashboardPass
	}
	if o.DashboardPort != 0 && o.DashboardPass == "" && srv.DashboardPort == o.DashboardPort {
		o.DashboardPass = srv.DashboardPass
	}
	if err := o.NormalizeAdopted(); err != nil {
		return nil, err
	}
	if err := m.checkTunnelsFit(srv.ID, &o); err != nil {
		return nil, err
	}
	return &o, nil
}

// checkTunnelsFit rejects settings that would break tunnels Dashbord manages on a server.
func (m *Module) checkTunnelsFit(serverID string, o *frpkit.ServerOptions) error {
	proxies, err := m.st.ListFrpProxiesOfServer(serverID)
	if err != nil {
		return err
	}
	allow, _ := frpkit.ParsePortRanges(o.AllowPorts)
	var outside, httpNames []string
	for _, p := range proxies {
		if !p.Enabled {
			continue
		}
		if p.Type == frpkit.TypeHTTP {
			httpNames = append(httpNames, p.Name)
		} else if p.Type == frpkit.TypeTCP || p.Type == frpkit.TypeUDP {
			if !allow.Allows(p.RemotePort) {
				outside = append(outside, fmt.Sprintf("%s(%d)", p.Name, p.RemotePort))
			}
		}
		if p.Type == frpkit.TypeTCP && (p.RemotePort == o.BindPort || (o.DashboardPort != 0 && p.RemotePort == o.DashboardPort)) {
			return fmt.Errorf("端口 %d 已被隧道 %s 占用", p.RemotePort, p.Name)
		}
	}
	if o.SubdomainHost == "" && len(httpNames) > 0 {
		return fmt.Errorf("还有 HTTP 隧道（%s）在使用子域名，不能清空子域名根域", strings.Join(httpNames, "、"))
	}
	if len(outside) > 0 {
		return fmt.Errorf("以下隧道的远程端口不在新的允许范围内：%s", strings.Join(outside, "、"))
	}
	return nil
}

func (m *Module) previewAdopted(w http.ResponseWriter, r *http.Request, srv *FrpServer, body *settingsRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	content, err := readRemoteFile(client, configPathOf(srv))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	o, err := m.adoptedOptions(srv, content, body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	next, err := frpkit.PatchServerConfig(frpkit.ConfigFormat(configPathOf(srv)), content, o)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"config": maskSecrets(next, o.Token, o.DashboardPass), "path": configPathOf(srv)})
}

func (m *Module) saveAdopted(w http.ResponseWriter, r *http.Request, srv *FrpServer, body *settingsRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	logs := &logSink{}
	fail := func(status int, err error) {
		httpx.WriteJSON(w, status, map[string]any{"error": err.Error(), "log": logs.get()})
	}
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	res, err := adoptedTarget(client, srv)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	o, err := m.adoptedOptions(srv, res.Content(), body)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	next, err := frpkit.PatchServerConfig(frpkit.ConfigFormat(res.ConfigPath), res.Content(), o)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	warnings, err := m.applyAdopted(ctx, srv, client, res, next, logs)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs.get(), "warnings": warnings})
}

// applyAdopted pushes new content to an adopted frps and updates the record and the clients
// Dashbord manages.
func (m *Module) applyAdopted(ctx context.Context, srv *FrpServer, client *sshkit.Client, res *frpkit.DetectResult, next string, logs *logSink) ([]string, error) {
	st, err := frpkit.ParseServerConfig(frpkit.ConfigFormat(res.ConfigPath), next)
	if err != nil {
		return nil, err
	}
	check := frpkit.ReadyCheck{BindPort: st.BindPort}
	if st.DashboardPort > 0 {
		check.APIHost, check.APIPort, check.User, check.Pass = apiHost(st.DashboardAddr), st.DashboardPort, st.DashboardUser, st.DashboardPass
	}
	script, err := frpkit.RenderAdoptedApplyScript(res.Detection, next, check)
	if err != nil {
		return nil, err
	}
	if _, err := client.RunSudoStream(ctx, script, logs.emit); err != nil {
		return nil, errors.New("应用失败，frps 仍在使用原配置：" + lastLine(strings.Join(logs.get(), "\n")))
	}

	old := *srv
	srv.BindPort, srv.Token, srv.SubdomainHost, srv.VhostHTTPPort, srv.AllowPorts = st.BindPort, st.Token, st.SubdomainHost, st.VhostHTTPPort, st.AllowPorts
	srv.DashboardPort, srv.DashboardAddr, srv.DashboardUser, srv.DashboardPass = st.DashboardPort, st.DashboardAddr, st.DashboardUser, st.DashboardPass
	if srv.ConfigPath == "" {
		srv.ConfigPath = res.ConfigPath
	}
	if err := m.st.UpsertFrpServer(srv); err != nil {
		return nil, fmt.Errorf("frps 已按新配置运行，但保存记录失败: %w", err)
	}
	var warnings []string
	if st.AuthMethod != "token" {
		warnings = append(warnings, "服务端使用 "+st.AuthMethod+" 认证，Dashbord 管理的客户端只支持 token 认证")
	}
	if old.Token != srv.Token || old.BindPort != srv.BindPort {
		clients, _ := m.st.ListFrpClients()
		for _, c := range clients {
			if c.ServerID != srv.ID {
				continue
			}
			if _, err := m.restartClient(ctx, c); err != nil {
				warnings = append(warnings, clientLabel(c)+" 更新失败: "+err.Error())
			} else {
				logs.emit("[frpc] 已更新客户端 " + clientLabel(c))
			}
		}
		warnings = append(warnings, "Token 或监听端口已修改：不由 Dashbord 管理的客户端需要手动改成新值才能重新连上")
	}
	return warnings, nil
}

// handleEditConfig returns the adopted server's config for the text editor, secrets replaced by
// placeholders that are put back on save.
func (m *Module) handleEditConfig(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	if srv.Managed {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该服务端的配置由 Dashbord 生成，请使用「配置」表单修改"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	content, err := readRemoteFile(client, configPathOf(srv))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"path": configPathOf(srv), "format": frpkit.ConfigFormat(configPathOf(srv)),
		"config": hideSecrets(content, frpkit.ConfigFormat(configPathOf(srv))), "reason": restartable(srv.Service),
	})
}

// liveSecrets reads the token and API password of a config ("" when absent or unparsable).
func liveSecrets(content, format string) (token, pass string) {
	if st, err := frpkit.ParseServerConfig(format, content); err == nil {
		return st.Token, st.DashboardPass
	}
	return "", ""
}

func hideSecrets(content, format string) string {
	token, pass := liveSecrets(content, format)
	if len(token) >= 6 {
		content = strings.ReplaceAll(content, token, hiddenToken)
	}
	if len(pass) >= 6 {
		content = strings.ReplaceAll(content, pass, hiddenAPIPass)
	}
	return content
}

func (m *Module) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if srv.External {
		httpx.WriteErr(w, http.StatusBadRequest, errExternal)
		return
	}
	if srv.Managed {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该服务端的配置由 Dashbord 生成，请使用「配置」表单修改"))
		return
	}
	if reason := restartable(srv.Service); reason != "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New(reason))
		return
	}
	next := strings.ReplaceAll(body.Content, "\r\n", "\n")
	if strings.TrimSpace(next) == "" || len(next) > 256<<10 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("配置内容为空或过长"))
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	logs := &logSink{}
	fail := func(status int, err error) {
		httpx.WriteJSON(w, status, map[string]any{"error": err.Error(), "log": logs.get()})
	}
	client, err := m.dialHost(ctx, srv.HostID)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	defer client.Close()
	res, err := adoptedTarget(client, srv)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	format := frpkit.ConfigFormat(res.ConfigPath)
	token, pass := liveSecrets(res.Content(), format)
	next = strings.ReplaceAll(strings.ReplaceAll(next, hiddenToken, token), hiddenAPIPass, pass)
	st, err := frpkit.ParseServerConfig(format, next)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	o := &frpkit.ServerOptions{BindPort: st.BindPort, SubdomainHost: st.SubdomainHost, AllowPorts: st.AllowPorts, DashboardPort: st.DashboardPort}
	if err := m.checkTunnelsFit(srv.ID, o); err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	if st.DashboardPort > 0 && strings.ContainsAny(st.DashboardUser+st.DashboardPass, "\"\\\n") {
		fail(http.StatusBadRequest, errors.New("管理 API 用户名 / 密码不能包含引号或反斜杠"))
		return
	}
	warnings, err := m.applyAdopted(ctx, srv, client, res, next, logs)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs.get(), "warnings": warnings})
}
