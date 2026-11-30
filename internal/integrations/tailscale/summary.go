package tailscale

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dashbord/internal/module"
)

var backendLabel = map[string]string{
	"Running":          "已连接",
	"Stopped":          "已断开",
	"NeedsLogin":       "需要登录",
	"NeedsMachineAuth": "等待管理员批准",
	"Starting":         "连接中",
	"NoState":          "未初始化",
}

// Summary implements connector.Summarizer using only `tailscale status --json` (no prefs call).
func (t *Integration) Summary(ctx context.Context) (module.Summary, error) {
	c, err := t.cliFor(t.config())
	if err != nil {
		return module.Summary{}, err
	}
	raw, err := c.status(ctx)
	if err != nil {
		return module.Summary{}, err
	}

	online, exit := 0, ""
	for _, p := range raw.Peer {
		if p.Online {
			online++
		}
		if p.ExitNode {
			exit = p.HostName
		}
	}
	state := backendLabel[raw.BackendState]
	if state == "" {
		state = raw.BackendState
	}

	alerts := []module.Alert{}
	switch raw.BackendState {
	case "NeedsLogin":
		alerts = append(alerts, module.Alert{ID: "tailscale.login", Severity: module.ToneWarn, Title: "Tailscale 需要登录", Link: &module.Link{Module: ID, Tab: "login"}})
	case "NeedsMachineAuth":
		alerts = append(alerts, module.Alert{ID: "tailscale.machine-auth", Severity: module.ToneWarn, Title: "Tailscale 等待管理员批准本机", Link: &module.Link{Module: ID, Tab: "overview"}})
	case "Stopped":
		alerts = append(alerts, module.Alert{ID: "tailscale.stopped", Severity: module.ToneWarn, Title: "Tailscale 已断开", Link: &module.Link{Module: ID, Tab: "overview"}})
	}
	for i, h := range raw.Health {
		if i >= 3 {
			break
		}
		alerts = append(alerts, module.Alert{ID: fmt.Sprintf("tailscale.health.%d", i), Severity: module.ToneWarn, Title: "Tailscale 健康检查", Detail: h, Link: &module.Link{Module: ID, Tab: "overview"}})
	}

	parts := []string{state}
	if raw.CurrentTailnet != nil && raw.CurrentTailnet.Name != "" {
		parts = append(parts, raw.CurrentTailnet.Name)
	}
	ip := "—"
	if len(raw.TailscaleIPs) > 0 {
		ip = raw.TailscaleIPs[0]
	}
	if exit == "" {
		exit = "未使用"
	}
	stateTone := module.Tone("")
	if raw.BackendState != "Running" {
		stateTone = module.ToneWarn
	}
	return module.Summary{
		State:    module.StateFromAlerts(alerts),
		Headline: strings.Join(parts, " · "),
		Metrics: []module.Metric{
			{Key: "state", Label: "状态", Value: state, Tone: stateTone},
			{Key: "peers", Label: "在线节点", Value: fmt.Sprintf("%d/%d", online, len(raw.Peer))},
			{Key: "exit", Label: "出口节点", Value: exit},
			{Key: "ip", Label: "本机 IP", Value: ip},
		},
		Alerts:    alerts,
		UpdatedAt: time.Now(),
	}, nil
}

// StopRisk implements connector.StopRisker: stopping tailscaled while connected drops every
// connection that goes through the tailnet (possibly including the one used to reach this panel).
func (t *Integration) StopRisk(ctx context.Context) string {
	c, err := t.cliFor(t.config())
	if err != nil {
		return ""
	}
	raw, err := c.status(ctx)
	if err != nil || raw.BackendState != "Running" {
		return ""
	}
	return "本机将断开 tailnet，经 Tailscale 的连接（包括可能正在访问面板的连接）会中断"
}
