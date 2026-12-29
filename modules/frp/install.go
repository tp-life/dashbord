// 远端穿透安装与预览由配置所有者提供。任务排队和 SSH 连接由主机能力管理。
package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"

	frpkit "dashbord/modules/frp/kit"
	"dashbord/modules/hostkit/sshkit"
)

// frpsInstallRequest 描述安装意图，地址为空时由目标主机探测。只有替换原服务时才允许继承已有配置。
type frpsInstallRequest struct {
	frpkit.ServerOptions
	Address       string `json:"address"`
	CloudflareDNS bool   `json:"cloudflare_dns"`
	DNSTarget     string `json:"dns_target"`
	Replace       bool   `json:"replace"`
	InheritToken  bool   `json:"inherit_token"`
	PackageSource string `json:"package_source"`
	KeepConfig    bool   `json:"keep_config"`
}

// decodeFrpsRequest 接收 r（安装请求）和 hostID（可空的主机标识），返回规范化配置。解密、参数或 DNS 预检失败时拒绝覆盖。
func (m *Module) decodeFrpsRequest(r *http.Request, hostID string) (*frpsInstallRequest, error) {
	var body frpsInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, err
	}
	body.Inherited = "" // 继承内容只能由原实例提供，禁止表单注入
	if strings.TrimSpace(body.SubdomainHost) == "" {
		body.VhostHTTPPort = 0 // 仅子域名转发需要开放虚拟主机端口
	}
	// 重装保留原令牌和管理密码，避免既有客户端全部断开。
	if hostID != "" {
		if old, err := m.st.GetFrpServerByHost(hostID); err == nil {
			if old.SecretUnreadable {
				return nil, errors.New("服务端凭据无法解密，请先恢复密钥")
			}

			if strings.TrimSpace(body.Token) == "" {
				body.Token = old.Token
			}
			// 仅受管服务复用密码，接管实例的管理凭据随旧配置一起失效。
			if strings.TrimSpace(body.DashboardPass) == "" && old.Managed {
				body.DashboardPass = old.DashboardPass
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if err := body.Normalize(); err != nil {
		return nil, err
	}
	if a := strings.TrimSpace(body.Address); a != "" {
		norm, err := frpkit.NormalizeHost(a)
		if err != nil {
			return nil, fmt.Errorf("服务端地址: %w", err)
		}
		body.Address = norm
	}
	body.DNSTarget = strings.TrimSpace(body.DNSTarget)
	src, err := normalizePkgSource(body.PackageSource)
	if err != nil {
		return nil, err
	}
	body.PackageSource = src
	if body.CloudflareDNS {
		if body.SubdomainHost == "" {
			return nil, errors.New("启用 Cloudflare 泛解析需要先填写子域名根域")
		}
		if body.DNSTarget != "" && !sshkit.IsPublicIP(body.DNSTarget) {
			return nil, fmt.Errorf("解析目标需为公网 IP 地址: %s", body.DNSTarget)
		}
		if _, err := m.hostTarget(r.Context(), "", true); err != nil {
			return nil, err
		}
	}
	return &body, nil
}

// handleInstallFrps 接收 w（响应）、r（安装请求），无返回值。校验目标和配置后返回后台任务，远端操作失败由任务记录。
func (m *Module) handleInstallFrps(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := m.hostTarget(r.Context(), hostID, false)
	if err != nil {
		writeTargetError(w, err)
		return
	}
	if host.Darwin {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("frps 一键安装仅支持 Linux（systemd）机器"))
		return
	}
	body, err := m.decodeFrpsRequest(r, hostID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.ServerOptions

	// 后台任务接收独立上下文、已授权 SSH 连接及进度回调，返回安装或登记错误。连接由任务提供者关闭。
	job := func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		// 替换会停止原服务，先检查子域名依赖。实际调用仍由总线重新鉴权，停用时绝不自行安装。
		if opts.SubdomainHost != "" && (!broker.Available(m.bus, ensureCaddyV1) || body.CloudflareDNS && !broker.Available(m.bus, upsertWildcardDNSV1)) {
			return broker.ErrCapabilityUnavailable
		}
		h := client.Host()
		// 无参数，仅在机器地址不是公网 IP 时探测，返回公网地址或连接错误。
		detect := func() (string, error) { return sshkit.DetectPublicIP(client) }

		// 探测回调接收原实例详情，按用户选择继承配置，无返回值，解析错误写入任务日志。
		if err := m.handleExistingFrp(ctx, client, "frps", body.Replace, emit, func(res *frpkit.DetectResult) {
			if body.InheritToken && res.Settings != nil && res.Settings.Token != "" {
				opts.Token = res.Settings.Token
				emit("[frps] 沿用原服务端的 Token，已连接的客户端无需修改")
			}
			if body.KeepConfig {
				carryOver(&opts, res, emit)
			}
		}); err != nil {
			return err
		}
		if body.Replace {
			opts.Overwrite = true
		}
		if err := opts.Normalize(); err != nil {
			return fmt.Errorf("沿用原配置后校验失败: %w", err)
		}

		addr := body.Address
		if addr == "" {
			ip, how, err := sshkit.PickPublicAddress(h.Host, "", detect)
			if err != nil {
				return fmt.Errorf("无法确定客户端连接地址: %w", err)
			}
			addr = ip
			emit(fmt.Sprintf("[frps] 客户端连接地址: %s（%s）", addr, how))
		}

		if opts.SubdomainHost != "" {
			wildcard := "*." + opts.SubdomainHost
			if body.CloudflareDNS {
				if err := m.UpsertWildcardDNS(ctx, client, wildcard, body.DNSTarget, emit); err != nil {
					return err
				}
			} else {
				emit(fmt.Sprintf("[DNS] 未启用 Cloudflare 自动解析，请确认 %s 已解析到这台机器", wildcard))
			}
			if err := m.EnsureCaddy(ctx, client, emit); err != nil {
				return err
			}
		}

		emit("========================================")
		// 渲染回调接收已解析的版本字符串，返回安装脚本。准备失败时不执行，成功后总是清理上传目录。
		script, cleanup, err := m.prepareFrpPackage(ctx, client, "frps", opts.Version, body.PackageSource, "linux", func(v string) string {
			opts.Version = v
			return opts.RenderServerInstallScript()
		}, emit)
		if err != nil {
			return err
		}
		defer cleanup()
		emit(fmt.Sprintf("开始安装 frps · 端口 %d · 版本 %s", opts.BindPort, opts.Version))
		emit("========================================")
		out, err := client.RunSudoStream(ctx, script, emit)
		if err != nil {
			return fmt.Errorf("安装 frps 失败: %w", err)
		}
		rec := &FrpServer{
			HostID: h.ID, Addr: addr, BindPort: opts.BindPort, SubdomainHost: opts.SubdomainHost,
			VhostHTTPPort: opts.VhostHTTPPort, AllowPorts: opts.AllowPorts, DashboardPort: opts.DashboardPort,
			DashboardAddr: "127.0.0.1", DashboardUser: opts.DashboardUser, Version: frpkit.ParseVersionMarker(out),
			Managed: true, ConfigPath: frpkit.FrpsConfig, Service: "systemd:frps.service", Options: opts.SavedJSON(),
			Token: opts.Token, DashboardPass: opts.DashboardPass,
		}
		if err := m.st.UpsertFrpServer(rec); err != nil {
			return fmt.Errorf("frps 已安装，但保存记录失败: %w", err)
		}
		m.emitChanged("远端穿透安装完成")
		emit("========================================")
		emit(fmt.Sprintf("[frps] 安装完成：%s:%d（版本 %s）。Token 已保存在 Dashbord，可在「组网 · frp」中为本机或其他机器添加客户端", addr, opts.BindPort, rec.Version))
		if opts.SubdomainHost != "" {
			emit(fmt.Sprintf("[frps] HTTP 隧道将以 https://<子域名>.%s 对外访问", opts.SubdomainHost))
		}
		return nil
	}

	snap, err := m.startHostJob(r.Context(), host.ID, "frps 安装", job)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, snap)
}

// handlePreviewFrps 接收 w（响应）、r（预览请求），无返回值。校验失败返回客户端错误，成功时只输出凭据已遮盖的配置和脚本。
func (m *Module) handlePreviewFrps(w http.ResponseWriter, r *http.Request) {
	body, err := m.decodeFrpsRequest(r, r.URL.Query().Get("host_id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	masked := body
	if masked.Token != "" {
		masked.Token = "<已隐藏，应用时使用当前 Token>"
	}
	if masked.DashboardPass != "" {
		masked.DashboardPass = "<已隐藏>"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"config": masked.RenderConfig(),
		"script": masked.RenderServerInstallScript(),
	})
}

// frpcInstallRequest 记录目标服务和安装方式。覆盖本工具的配置与替换外部实例分别确认。
type frpcInstallRequest struct {
	ServerID  string `json:"server_id"`
	Name      string `json:"name"`
	AdminPort int    `json:"admin_port"`
	Version   string `json:"version"`
	Overwrite bool   `json:"overwrite"`
	// 仅在明确替换时停止已有外部客户端。
	Replace bool `json:"replace"`
	// 安装包来源与服务端共用相同校验。
	PackageSource string `json:"package_source"`
}

var nonNameRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// FrpClientName 接收 name（主机名称），返回最长 63 个字符的合法用户前缀，清洗后为空时使用默认值，无错误。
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

// handleInstallFrpc 接收 w（响应）、r（安装请求），无返回值。重装时保留隧道及已有管理凭据，记录读取或校验失败不入队。
func (m *Module) handleInstallFrpc(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := m.hostTarget(r.Context(), hostID, false)
	if err != nil {
		writeTargetError(w, err)
		return
	}
	var body frpcInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	srv, err := m.st.GetFrpServer(body.ServerID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请选择一个已安装的 frps 服务端"))
		return
	}
	if srv.SecretUnreadable {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("服务端凭据无法解密"))
		return
	}
	version, err := frpkit.NormalizeVersion(body.Version)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	rec := &FrpClient{HostID: hostID, ServerID: srv.ID, AdminPort: body.AdminPort}
	var proxies []*FrpProxy
	if old, err := m.st.GetFrpClientByHost(hostID); err == nil {
		if old.SecretUnreadable {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("客户端凭据无法解密"))
			return
		}
		rec.AdminUser, rec.AdminPass, rec.Options = old.AdminUser, old.AdminPass, old.Options
		rec.ProxyURL = old.ProxyURL
		if old.ServerID == srv.ID {
			rec.Extra = old.Extra
		}
		if rec.AdminPort == 0 {
			rec.AdminPort = old.AdminPort
		}
		if body.Name == "" {
			body.Name = old.Name
		}
		if proxies, err = m.st.ListFrpProxies(old.ID); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	rec.Name = strings.TrimSpace(body.Name)
	if rec.Name == "" {
		rec.Name = FrpClientName(host.Name)
	}
	opts := frpkit.ClientFromRecords(srv, rec, proxies, frpkit.StoreLookup(m.st))
	if err := opts.Normalize(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rec.Name, rec.AdminPort, rec.AdminUser, rec.AdminPass = opts.User, opts.AdminPort, opts.AdminUser, opts.AdminPass
	pkgSource, err := normalizePkgSource(body.PackageSource)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}

	// 后台任务接收独立上下文、已授权 SSH 连接及进度回调，返回安装或登记错误。连接由任务提供者关闭。
	job := func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		darwin := sshkit.IsDarwinHost(client)
		if darwin {
			emit("[frpc] 目标机器是 macOS，将以 LaunchDaemon（" + frpkit.LaunchdLabel("frpc") + "）运行")
		}
		if err := m.handleExistingFrp(ctx, client, "frpc", body.Replace, emit, nil); err != nil {
			return err
		}
		emit("========================================")
		goos := "linux"
		if darwin {
			goos = "darwin"
		}
		// 渲染回调接收已解析的版本字符串，返回安装脚本。准备失败时不执行，成功后总是清理上传目录。
		script, cleanup, err := m.prepareFrpPackage(ctx, client, "frpc", version, pkgSource, goos, func(v string) string {
			return opts.RenderClientInstallScript(v, body.Overwrite || body.Replace, darwin)
		}, emit)
		if err != nil {
			return err
		}
		defer cleanup()
		emit(fmt.Sprintf("开始安装 frpc · 连接 %s:%d · 客户端标识 %s", opts.ServerAddr, opts.ServerPort, opts.User))
		emit("========================================")
		out, err := client.RunSudoStream(ctx, script, emit)
		if err != nil {
			return fmt.Errorf("安装 frpc 失败: %w", err)
		}
		rec.Version = frpkit.ParseVersionMarker(out)
		if err := m.st.UpsertFrpClient(rec); err != nil {
			return fmt.Errorf("frpc 已安装，但保存记录失败: %w", err)
		}
		m.emitChanged("远端穿透安装完成")
		emit(fmt.Sprintf("[frpc] 安装完成（版本 %s，%d 条隧道）。可在「组网 · frp · 隧道」中添加或修改隧道", rec.Version, len(opts.Proxies)))
		return nil
	}

	snap, err := m.startHostJob(r.Context(), host.ID, "frpc 安装", job)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, snap)
}

// handleExistingFrp 接收 ctx（任务上下文）、client（目标连接）、bin（组件名）、replace（是否替换）、emit（日志回调）和 onFound（可选配置继承回调）。
// 仅明确同意替换后才备份并停止外部实例，探测或执行失败立即返回错误。
func (m *Module) handleExistingFrp(ctx context.Context, client *sshkit.Client, bin string, replace bool, emit func(string), onFound func(*frpkit.DetectResult)) error {
	emit(fmt.Sprintf("[%s] 检测机器上已有的 %s...", bin, bin))
	res, err := frpkit.Detect(client, bin)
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
	if _, err := client.RunSudoStream(ctx, frpkit.RenderStopScript(res.Detection), emit); err != nil {
		return fmt.Errorf("停止原有 %s 失败: %w", bin, err)
	}
	return nil
}

// carryOver 接收 opts（新配置）、res（探测结果）和 emit（日志回调），无返回值。旧配置无法解析时保留已校验的表单字段并报告原因。
func carryOver(opts *frpkit.ServerOptions, res *frpkit.DetectResult, emit func(string)) {
	if res.Settings == nil || res.Content() == "" {
		emit("[frps] 未能读取原配置文件，无法沿用其中的其他设置")
		return
	}
	co, err := frpkit.CarryOverServerConfig(res.Settings.Format, res.Content(), opts.SubdomainHost != "")
	if err != nil {
		emit("[frps] 原配置无法沿用（" + err.Error() + "），只保留了表单中的端口与 Token")
		return
	}
	opts.Inherited = co.Inherited
	if opts.SubdomainHost == "" {
		opts.VhostHTTPPort = 0 // 旧端口由继承配置保留，避免生成重复键
	}
	if opts.LogLevel == "" || opts.LogLevel == "info" {
		if co.Options.LogLevel != "" {
			opts.LogLevel = co.Options.LogLevel
		}
	}
	if opts.LogMaxDays == 0 {
		opts.LogMaxDays = co.Options.LogMaxDays
	}
	if len(co.Kept) > 0 {
		emit("[frps] 沿用原配置中的其他设置：" + strings.Join(co.Kept, "、"))
	} else {
		emit("[frps] 原配置中没有表单之外的设置")
	}
	for _, n := range co.Notes {
		emit("[frps] 注意：" + n)
	}
}
