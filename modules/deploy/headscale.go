package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/monitor"
	"github.com/tp-life/dashbord/modules/hostkit/cloudflare"
	"github.com/tp-life/dashbord/modules/hostkit/headscale"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/pkg/workbench/events"

	"github.com/go-chi/chi/v5"
)

type headscaleInstallRequest struct {
	headscale.Options
	// CloudflareDNS upserts a DNS-only (non-proxied) A/AAAA record Domain -> host public IP first.
	CloudflareDNS bool `json:"cloudflare_dns"`
	// DNSTarget overrides the IP written to DNS (e.g. NAT / bastion public IP).
	DNSTarget string `json:"dns_target"`
}

// handleInstallHeadscale starts a background init task that installs and configures Headscale.
func (s *Server) handleInstallHeadscale(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body headscaleInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.Options
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if host.IsDarwin() {
		writeErr(w, http.StatusBadRequest, errors.New("Headscale 一键安装仅支持 Linux（systemd）机器，暂不支持 macOS"))
		return
	}

	override := strings.TrimSpace(body.DNSTarget)
	if body.CloudflareDNS {
		if override != "" && !isPublicIP(override) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("解析目标需为公网 IP 地址: %s", override))
			return
		}
		if _, err := s.newCFClient(""); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	job := func(ctx context.Context, h *model.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()

		if body.CloudflareDNS {
			target, how, err := pickDNSTarget(h, override, func() (string, error) { return detectPublicIP(client) })
			if err != nil {
				return err
			}
			emit(fmt.Sprintf("[Cloudflare] 解析目标 IP: %s（%s）", target, how))
			if err := s.upsertHeadscaleDNS(ctx, opts.Domain, target, emit); err != nil {
				return err
			}
		} else {
			emit(fmt.Sprintf("[DNS] 未启用 Cloudflare 自动解析，请确认 %s 已解析到这台机器，否则 HTTPS 证书无法签发", opts.Domain))
		}

		if opts.TLSMode == headscale.TLSCaddy {
			if out, _ := client.Run("command -v caddy >/dev/null 2>&1 && echo yes || echo no"); strings.TrimSpace(out) != "yes" {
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
			}
		}

		emit("========================================")
		emit(fmt.Sprintf("开始安装 Headscale · %s · TLS 模式 %s · 版本 %s", opts.ServerURL(), opts.TLSMode, opts.Version))
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, opts.RenderInstallScript(), emit); err != nil {
			return fmt.Errorf("安装 Headscale 失败: %w", err)
		}
		_, _ = monitor.ProbeHost(ctx, s.Store, h.ID)
		ev := model.HeadscaleInstalled{HostID: h.ID, HostName: h.Name, Domain: opts.Domain, ServerURL: opts.ServerURL(), User: opts.InitialUser}
		if opts.MagicDNS {
			ev.MagicDNSSuffix = opts.BaseDomain
		}
		s.Events.Publish(events.Event{
			Type: model.TypeHeadscaleInstalled, Source: "deploy", Summary: "Headscale 安装完成: " + opts.ServerURL(),
			Severity: events.SeverityOK, Detail: "位于 " + h.Name, Link: &events.Link{Module: "deploy", Tab: "hosts", Ref: h.ID}, Payload: ev,
		})
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "Headscale 安装 ("+opts.Domain+")", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handlePreviewHeadscale returns the rendered config / Caddy site / script without touching the host.
func (s *Server) handlePreviewHeadscale(w http.ResponseWriter, r *http.Request) {
	var body headscaleInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.Options
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out := map[string]string{
		"server_url": opts.ServerURL(),
		"config":     opts.RenderConfig(),
		"script":     opts.RenderInstallScript(),
	}
	if opts.TLSMode == headscale.TLSCaddy {
		out["caddy"] = opts.RenderCaddySite()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) upsertHeadscaleDNS(ctx context.Context, domain, target string, emit func(string)) error {
	emit(fmt.Sprintf("[Cloudflare] 写入 DNS 记录 %s -> %s（仅 DNS，不走 CF 代理，Headscale 不支持 CF 代理）", domain, target))
	return s.upsertDNSOnly(ctx, domain, target, "Managed by Dashbord (headscale)", emit)
}

// upsertDNSOnly creates or updates a DNS-only (not CF-proxied) record domain -> target.
func (s *Server) upsertDNSOnly(ctx context.Context, domain, target, comment string, emit func(string)) error {
	cf, err := s.newCFClient("")
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := cf.UpsertDNSRecord(cctx, cloudflare.UpsertRecordRequest{
		Domain:  domain,
		Content: target,
		Proxied: false,
		Comment: comment,
	})
	if err != nil {
		return fmt.Errorf("写入 Cloudflare DNS 失败: %w", err)
	}
	action := "更新"
	if res.Action == "created" {
		action = "创建"
	}
	emit(fmt.Sprintf("[Cloudflare] DNS 记录已%s（Zone: %s, 类型 %s）", action, res.Zone.Name, res.Record.Type))
	return nil
}

// cgnat is 100.64.0.0/10 (shared address space, also Tailscale's range): never publicly routable.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func isPublicIP(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}

// pickDNSTarget chooses the IP the DNS record points to: the explicit override, else the host
// address when it already is a public IP, else the target machine's public egress IP as detected
// over SSH (covers hosts reached via private IP, bastion or a hostname).
func pickDNSTarget(host *model.Host, override string, detect func() (string, error)) (ip, how string, err error) {
	if o := strings.TrimSpace(override); o != "" {
		return o, "手动指定", nil
	}
	if addr := strings.TrimSpace(host.Host); isPublicIP(addr) {
		return addr, "机器地址", nil
	}
	detected, err := detect()
	if err != nil {
		return "", "", fmt.Errorf("机器地址 %s 不是公网 IP，自动探测目标机器公网 IP 失败: %w；可在「解析目标 IP」中手动填写", host.Host, err)
	}
	return detected, "自动探测的目标机器公网出口 IP", nil
}

// detectPublicIPScript asks a few public echo services for the machine's egress IP, IPv4 first.
const detectPublicIPScript = `get() { if command -v curl >/dev/null 2>&1; then curl -fsS --max-time 8 "$@" 2>/dev/null; elif command -v wget >/dev/null 2>&1; then shift; wget -qO- -T 8 "$@" 2>/dev/null; fi; }
ip="$(get -4 https://1.1.1.1/cdn-cgi/trace | sed -n 's/^ip=//p')"
[ -n "$ip" ] || ip="$(get -4 https://api.ipify.org)"
[ -n "$ip" ] || ip="$(get -4 https://ifconfig.me)"
[ -n "$ip" ] || ip="$(get -6 https://[2606:4700:4700::1111]/cdn-cgi/trace | sed -n 's/^ip=//p')"
printf '%s' "$ip"`

func detectPublicIP(client *sshkit.Client) (string, error) {
	out, err := client.Run(detectPublicIPScript)
	ip := strings.TrimSpace(out)
	if err != nil && ip == "" {
		return "", fmt.Errorf("探测命令执行失败: %w", err)
	}
	if !isPublicIP(ip) {
		if ip == "" {
			return "", errors.New("目标机器无法访问外网 IP 查询服务（1.1.1.1 / ipify / ifconfig.me）")
		}
		return "", fmt.Errorf("探测结果不是有效公网 IP: %q", ip)
	}
	return ip, nil
}
