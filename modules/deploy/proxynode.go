package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/monitor"
	"github.com/tp-life/dashbord/modules/hostkit/proxynode"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/pkg/workbench/events"

	"github.com/go-chi/chi/v5"
)

type proxyNodeRequest struct {
	proxynode.Options
	// Address overrides the server address written into the share link (domain or IP).
	Address string `json:"address"`
	// AddToProxyd publishes the node so the proxyd integration adds it as a manual node.
	AddToProxyd bool `json:"add_to_proxyd"`
}

var addrHostRe = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$`)

func validNodeAddress(a string) error {
	if a == "" || net.ParseIP(a) != nil || addrHostRe.MatchString(a) {
		return nil
	}
	return fmt.Errorf("节点地址需为 IP 或域名: %s", a)
}

// handleInstallProxyNode installs a VLESS-Reality node (Xray) on the host as a background task.
func (s *Server) handleInstallProxyNode(w http.ResponseWriter, r *http.Request) {
	var body proxyNodeRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.Options
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	address := strings.TrimSpace(body.Address)
	if err := validNodeAddress(address); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := s.Store.GetHost(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if host.IsDarwin() {
		writeErr(w, http.StatusBadRequest, errors.New("代理节点 (Xray) 一键安装仅支持 Linux（systemd）机器，暂不支持 macOS"))
		return
	}
	creds, err := proxynode.NewCredentials()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	config, err := proxynode.RenderConfig(opts, creds)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	addToProxyd := body.AddToProxyd

	job := func(ctx context.Context, h *model.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()

		server, how, err := pickDNSTarget(h, address, func() (string, error) { return detectPublicIP(client) })
		if err != nil {
			return fmt.Errorf("无法确定节点地址: %w", err)
		}
		emit(fmt.Sprintf("[节点] 客户端连接地址: %s（%s）", server, how))
		emit("========================================")
		emit(fmt.Sprintf("开始安装 VLESS-Reality · 端口 %d · 伪装域名 %s", opts.Port, opts.SNI))
		emit("========================================")
		if _, err := client.RunSudoStream(ctx, proxynode.RenderInstallScript(opts, config), emit); err != nil {
			return fmt.Errorf("安装节点失败: %w", err)
		}
		_, _ = monitor.ProbeHost(ctx, s.Store, h.ID)
		link := proxynode.ShareLink(opts, creds, server)
		emit("========================================")
		emit("[节点] 分享链接（包含凭据，请妥善保管）:")
		emit(link)
		emit("========================================")
		if addToProxyd {
			s.Events.Publish(events.Event{
				Type: model.TypeNodeDeployed, Source: "deploy", Summary: "节点部署完成: " + opts.Name,
				Severity: events.SeverityOK, Detail: "位于 " + h.Name, Link: &events.Link{Module: "deploy", Tab: "hosts", Ref: h.ID},
				Payload: model.NodeDeployed{HostID: h.ID, HostName: h.Name, Name: opts.Name, Protocol: "vless-reality", ShareLink: link},
			})
			emit("[proxyd] 已提交加入 proxyd 手动节点，结果见「外部工具 · 联动记录」")
		}
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "VLESS-Reality 节点 ("+opts.Name+")", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handlePreviewProxyNode renders the config and script with placeholder credentials.
func (s *Server) handlePreviewProxyNode(w http.ResponseWriter, r *http.Request) {
	var body proxyNodeRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.Options
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	placeholder := proxynode.Credentials{UUID: "<安装时生成的 UUID>", PrivateKey: "<安装时生成的私钥>", PublicKey: "<公钥>", ShortID: "<shortId>"}
	config, err := proxynode.RenderConfig(opts, placeholder)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config": config,
		"script": proxynode.RenderInstallScript(opts, config),
	})
}
