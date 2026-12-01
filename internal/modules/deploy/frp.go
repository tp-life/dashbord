package deploy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/frp"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

type frpsInstallRequest struct {
	frp.ServerOptions
	// Address is what frpc dials (domain or IP); empty = the host's public IP.
	Address string `json:"address"`
	// CloudflareDNS upserts a DNS-only wildcard record *.SubdomainHost -> host public IP.
	CloudflareDNS bool   `json:"cloudflare_dns"`
	DNSTarget     string `json:"dns_target"`
	// Replace stops an existing (non-Dashbord) frps first; InheritToken reuses its token so
	// clients already connected to it keep working.
	Replace      bool `json:"replace"`
	InheritToken bool `json:"inherit_token"`
}

func (s *Server) decodeFrpsRequest(r *http.Request, hostID string) (*frpsInstallRequest, error) {
	var body frpsInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, err
	}
	// Reinstalling keeps the token and API password so attached clients keep working.
	if hostID != "" {
		if old, err := s.Store.GetFrpServerByHost(hostID); err == nil {
			if strings.TrimSpace(body.Token) == "" {
				body.Token = old.Token
			}
			if strings.TrimSpace(body.DashboardPass) == "" {
				body.DashboardPass = old.DashboardPass
			}
		}
	}
	if err := body.Normalize(); err != nil {
		return nil, err
	}
	if a := strings.TrimSpace(body.Address); a != "" {
		norm, err := frp.NormalizeHost(a)
		if err != nil {
			return nil, fmt.Errorf("服务端地址: %w", err)
		}
		body.Address = norm
	}
	body.DNSTarget = strings.TrimSpace(body.DNSTarget)
	if body.CloudflareDNS {
		if body.SubdomainHost == "" {
			return nil, errors.New("启用 Cloudflare 泛解析需要先填写子域名根域")
		}
		if body.DNSTarget != "" && !isPublicIP(body.DNSTarget) {
			return nil, fmt.Errorf("解析目标需为公网 IP 地址: %s", body.DNSTarget)
		}
		if _, err := s.newCFClient(""); err != nil {
			return nil, err
		}
	}
	return &body, nil
}

// EnsureCaddy installs Caddy with the built-in init script when it is missing.
func (s *Server) EnsureCaddy(ctx context.Context, client *sshkit.Client, emit func(string)) error {
	if out, _ := client.Run("command -v caddy >/dev/null 2>&1 && echo yes || echo no"); strings.TrimSpace(out) == "yes" {
		return nil
	}
	sc, err := s.Store.GetInitScript("builtin-caddy")
	if err != nil {
		return errors.New("目标机器未安装 Caddy，且找不到内置的 Caddy 安装脚本")
	}
	emit("========================================")
	emit("目标机器未安装 Caddy，先执行: " + sc.Name)
	emit("========================================")
	if _, err := client.RunSudoStream(ctx, sc.Script, emit); err != nil {
		return fmt.Errorf("安装 Caddy 失败: %w", err)
	}
	return nil
}

// handleInstallFrps installs frps on a host as a background init task and records it.
func (s *Server) handleInstallFrps(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if host.IsDarwin() {
		writeErr(w, http.StatusBadRequest, errors.New("frps 一键安装仅支持 Linux（systemd）机器"))
		return
	}
	body, err := s.decodeFrpsRequest(r, hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.ServerOptions

	job := func(ctx context.Context, h *store.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()
		detect := func() (string, error) { return detectPublicIP(client) }

		if err := s.handleExistingFrp(client, "frps", body.Replace, emit, func(res *frp.DetectResult) {
			if body.InheritToken && res.Settings != nil && res.Settings.Token != "" {
				opts.Token = res.Settings.Token
				emit("[frps] 沿用原服务端的 Token，已连接的客户端无需修改")
			}
		}); err != nil {
			return err
		}
		if body.Replace {
			opts.Overwrite = true
		}

		addr := body.Address
		if addr == "" {
			ip, how, err := pickDNSTarget(h, "", detect)
			if err != nil {
				return fmt.Errorf("无法确定客户端连接地址: %w", err)
			}
			addr = ip
			emit(fmt.Sprintf("[frps] 客户端连接地址: %s（%s）", addr, how))
		}

		if opts.SubdomainHost != "" {
			wildcard := "*." + opts.SubdomainHost
			if body.CloudflareDNS {
				target, how, err := pickDNSTarget(h, body.DNSTarget, detect)
				if err != nil {
					return err
				}
				emit(fmt.Sprintf("[Cloudflare] 写入泛解析 %s -> %s（%s，仅 DNS）", wildcard, target, how))
				if err := s.upsertDNSOnly(ctx, wildcard, target, "Managed by Dashbord (frp)", emit); err != nil {
					return err
				}
			} else {
				emit(fmt.Sprintf("[DNS] 未启用 Cloudflare 自动解析，请确认 %s 已解析到这台机器", wildcard))
			}
			if err := s.EnsureCaddy(ctx, client, emit); err != nil {
				return err
			}
		}

		emit("========================================")
		emit(fmt.Sprintf("开始安装 frps · 端口 %d · 版本 %s", opts.BindPort, opts.Version))
		emit("========================================")
		out, err := client.RunSudoStream(ctx, opts.RenderServerInstallScript(), emit)
		if err != nil {
			return fmt.Errorf("安装 frps 失败: %w", err)
		}
		rec := &store.FrpServer{
			HostID: h.ID, Addr: addr, BindPort: opts.BindPort, SubdomainHost: opts.SubdomainHost,
			VhostHTTPPort: opts.VhostHTTPPort, AllowPorts: opts.AllowPorts, DashboardPort: opts.DashboardPort,
			DashboardAddr: "127.0.0.1", DashboardUser: opts.DashboardUser, Version: frp.ParseVersionMarker(out),
			Managed: true, ConfigPath: frp.FrpsConfig, Service: "systemd:frps.service", Options: opts.SavedJSON(),
			Token: opts.Token, DashboardPass: opts.DashboardPass,
		}
		if err := s.Store.UpsertFrpServer(rec); err != nil {
			return fmt.Errorf("frps 已安装，但保存记录失败: %w", err)
		}
		emit("========================================")
		emit(fmt.Sprintf("[frps] 安装完成：%s:%d（版本 %s）。Token 已保存在 Dashbord，可在「组网 · frp」中为本机或其他机器添加客户端", addr, opts.BindPort, rec.Version))
		if opts.SubdomainHost != "" {
			emit(fmt.Sprintf("[frps] HTTP 隧道将以 https://<子域名>.%s 对外访问", opts.SubdomainHost))
		}
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "frps 安装", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handlePreviewFrps returns the rendered frps.toml and install script (token masked when generated).
func (s *Server) handlePreviewFrps(w http.ResponseWriter, r *http.Request) {
	body, err := s.decodeFrpsRequest(r, r.URL.Query().Get("host_id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"config": body.RenderConfig(),
		"script": body.RenderServerInstallScript(),
	})
}

type frpcInstallRequest struct {
	ServerID  string `json:"server_id"`
	Name      string `json:"name"`
	AdminPort int    `json:"admin_port"`
	Version   string `json:"version"`
	Overwrite bool   `json:"overwrite"`
	// Replace stops an existing (non-Dashbord) frpc first.
	Replace bool `json:"replace"`
}

var nonNameRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// FrpClientName derives a valid frp user name from a host name.
func FrpClientName(name string) string {
	n := strings.Trim(nonNameRe.ReplaceAllString(strings.TrimSpace(name), "-"), "-_")
	if len(n) > 63 {
		n = n[:63]
	}
	if n == "" {
		return "client"
	}
	return n
}

// handleInstallFrpc installs frpc on a host, connected to a recorded frps; existing tunnels of
// the host's client are kept.
func (s *Server) handleInstallFrpc(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if host.IsDarwin() {
		writeErr(w, http.StatusBadRequest, errors.New("远程 frpc 一键安装仅支持 Linux（systemd）机器"))
		return
	}
	var body frpcInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	srv, err := s.Store.GetFrpServer(body.ServerID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请选择一个已安装的 frps 服务端"))
		return
	}
	version, err := frp.NormalizeVersion(body.Version)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	rec := &store.FrpClient{HostID: hostID, ServerID: srv.ID, AdminPort: body.AdminPort}
	var proxies []*store.FrpProxy
	if old, err := s.Store.GetFrpClientByHost(hostID); err == nil {
		rec.AdminUser, rec.AdminPass = old.AdminUser, old.AdminPass
		if rec.AdminPort == 0 {
			rec.AdminPort = old.AdminPort
		}
		if body.Name == "" {
			body.Name = old.Name
		}
		if proxies, err = s.Store.ListFrpProxies(old.ID); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rec.Name = strings.TrimSpace(body.Name)
	if rec.Name == "" {
		rec.Name = FrpClientName(host.Name)
	}
	opts := frp.ClientFromRecords(srv, rec, proxies)
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec.Name, rec.AdminPort, rec.AdminUser, rec.AdminPass = opts.User, opts.AdminPort, opts.AdminUser, opts.AdminPass
	script := opts.RenderClientInstallScript(version, body.Overwrite || body.Replace)

	job := func(ctx context.Context, h *store.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()
		if err := s.handleExistingFrp(client, "frpc", body.Replace, emit, nil); err != nil {
			return err
		}
		emit("========================================")
		emit(fmt.Sprintf("开始安装 frpc · 连接 %s:%d · 客户端标识 %s", opts.ServerAddr, opts.ServerPort, opts.User))
		emit("========================================")
		out, err := client.RunSudoStream(ctx, script, emit)
		if err != nil {
			return fmt.Errorf("安装 frpc 失败: %w", err)
		}
		rec.Version = frp.ParseVersionMarker(out)
		if err := s.Store.UpsertFrpClient(rec); err != nil {
			return fmt.Errorf("frpc 已安装，但保存记录失败: %w", err)
		}
		emit(fmt.Sprintf("[frpc] 安装完成（版本 %s，%d 条隧道）。可在「组网 · frp · 隧道」中添加或修改隧道", rec.Version, len(opts.Proxies)))
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "frpc 安装", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handleExistingFrp detects an frps / frpc not installed by Dashbord. Without replace the install
// stops with a description of it; with replace, onFound runs (e.g. to inherit its token) and
// the existing instance is stopped (unit files and configs are backed up, containers kept).
func (s *Server) handleExistingFrp(client *sshkit.Client, bin string, replace bool, emit func(string), onFound func(*frp.DetectResult)) error {
	emit(fmt.Sprintf("[%s] 检测机器上已有的 %s...", bin, bin))
	res, err := frp.Detect(client, bin)
	if err != nil {
		return err
	}
	if !res.Foreign {
		if res.Managed {
			emit(fmt.Sprintf("[%s] 已有 Dashbord 安装的 %s，将原地更新", bin, bin))
		} else {
			emit(fmt.Sprintf("[%s] 未发现已有的 %s", bin, bin))
		}
		return nil
	}
	emit("[" + bin + "] " + res.Summary)
	if !replace {
		hint := "可在安装弹窗中选择「替换」"
		if bin == "frps" {
			hint = "可在安装弹窗中选择「接管」（保留原服务，纳入 Dashbord 管理）或「替换」"
		}
		return fmt.Errorf("机器上已有非 Dashbord 安装的 %s，为避免冲突已停止；%s", bin, hint)
	}
	if onFound != nil {
		onFound(res)
	}
	emit(fmt.Sprintf("[%s] 停止原有的 %s（服务文件与配置会先备份）...", bin, bin))
	if _, err := client.RunSudoStream(context.Background(), frp.RenderStopScript(res.Detection), emit); err != nil {
		return fmt.Errorf("停止原有 %s 失败: %w", bin, err)
	}
	return nil
}

// UpsertWildcardDNS points a DNS-only record (e.g. *.frp.example.com) at the host's public IP
// (or override) through the configured Cloudflare account.
func (s *Server) UpsertWildcardDNS(ctx context.Context, h *store.Host, client *sshkit.Client, name, override string, emit func(string)) error {
	if override != "" && !isPublicIP(override) {
		return fmt.Errorf("解析目标需为公网 IP 地址: %s", override)
	}
	target, how, err := pickDNSTarget(h, override, func() (string, error) { return detectPublicIP(client) })
	if err != nil {
		return err
	}
	emit(fmt.Sprintf("[Cloudflare] 写入 %s -> %s（%s，仅 DNS）", name, target, how))
	return s.upsertDNSOnly(ctx, name, target, "Managed by Dashbord (frp)", emit)
}
