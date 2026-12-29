package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/cloudflare"
	"dashbord/modules/hostkit/headscale"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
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

	job := func(ctx context.Context, h *deploymodel.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h.Connection(), 15*time.Second)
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
		_, _ = monitor.ProbeHost(ctx, s.Store, h.ID, s.probeFRP)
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

// isPublicIP 接收 s（地址字符串），返回是否可作为公网地址，解析失败返回否。
func isPublicIP(s string) bool { return sshkit.IsPublicIP(s) }

// pickDNSTarget 按 host（主机）、override（指定地址）和 detect（出口探测函数）返回 DNS 目标、来源与探测错误。
func pickDNSTarget(host *deploymodel.Host, override string, detect func() (string, error)) (string, string, error) {
	return sshkit.PickPublicAddress(host.Host, override, detect)
}

// detectPublicIP 通过 client（已授权的 SSH 连接）查询出口地址，返回公网地址或探测错误。
func detectPublicIP(client *sshkit.Client) (string, error) { return sshkit.DetectPublicIP(client) }
