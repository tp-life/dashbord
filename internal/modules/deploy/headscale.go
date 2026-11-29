package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dashbord/internal/cloudflare"
	"dashbord/internal/headscale"
	"dashbord/internal/monitor"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"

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

	dnsTarget := ""
	if body.CloudflareDNS {
		dnsTarget, err = resolveDNSTarget(host, body.DNSTarget)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if _, err := s.newCFClient(""); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	job := func(ctx context.Context, h *store.Host, emit func(string)) error {
		if dnsTarget != "" {
			emit(fmt.Sprintf("[Cloudflare] 写入 DNS 记录 %s -> %s（仅 DNS，不走 CF 代理，Headscale 不支持 CF 代理）", opts.Domain, dnsTarget))
			cf, err := s.newCFClient("")
			if err != nil {
				return err
			}
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			res, err := cf.UpsertDNSRecord(cctx, cloudflare.UpsertRecordRequest{
				Domain:  opts.Domain,
				Content: dnsTarget,
				Proxied: false,
				Comment: "Managed by Dashbord (headscale)",
			})
			cancel()
			if err != nil {
				return fmt.Errorf("写入 Cloudflare DNS 失败: %w", err)
			}
			action := "更新"
			if res.Action == "created" {
				action = "创建"
			}
			emit(fmt.Sprintf("[Cloudflare] DNS 记录已%s（Zone: %s）", action, res.Zone.Name))
		}

		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()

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

// resolveDNSTarget picks the public IP a DNS record should point to for host.
func resolveDNSTarget(host *store.Host, override string) (string, error) {
	if t := strings.TrimSpace(override); t != "" {
		if cloudflare.DetectRecordType(t) == "CNAME" {
			return "", errors.New("DNS 解析目标需为 IP 地址")
		}
		return t, nil
	}
	ip := strings.TrimSpace(host.Host)
	if cloudflare.DetectRecordType(ip) == "CNAME" {
		return "", fmt.Errorf("机器地址 %s 不是 IP，无法自动写入 A 记录，请手动填写解析目标 IP", ip)
	}
	if isPrivateOrLoopbackIP(ip) {
		if len(host.JumpChain) > 0 && !isPrivateOrLoopbackIP(host.JumpChain[0].Host) {
			return "", fmt.Errorf("机器地址 %s 为内网 IP，请手动填写公网入口 IP（例如跳板机 %s）", ip, host.JumpChain[0].Host)
		}
		return "", fmt.Errorf("机器地址 %s 为内网 IP，请手动填写公网入口 IP", ip)
	}
	return ip, nil
}
