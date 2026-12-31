package tailscale

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/module"

	"dashbord/internal/connector"
)

var backendLabel = map[string]string{
	"Running":          "已连接",
	"Stopped":          "已断开",
	"NeedsLogin":       "需要登录",
	"NeedsMachineAuth": "等待管理员批准",
	"Starting":         "连接中",
	"NoState":          "未初始化",
}

const (
	summaryFreshTTL = 20 * time.Second
	summaryStaleTTL = 2 * time.Minute
)

// Summary implements connector.Summarizer with a stale-while-revalidate cache so home summaries
// avoid blocking synchronously on `tailscale status --json`.
func (t *Integration) Summary(ctx context.Context) (module.Summary, error) {
	cfg := t.config()
	key := cfg.Settings["target"] + "|" + cfg.Settings["binary"] + "|" + cfg.Settings["privilege"]

	t.sumMu.Lock()
	gen := t.sumGen
	if !t.sumAt.IsZero() && t.sumKey == key {
		age := time.Since(t.sumAt)
		if age < summaryFreshTTL {
			val := t.sumVal
			t.sumMu.Unlock()
			return val, nil
		}
		if age < summaryStaleTTL {
			val := t.sumVal
			shouldRefresh := !t.sumRefreshing
			if shouldRefresh {
				t.sumRefreshing = true
			}
			t.sumMu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					s, err := t.computeSummary(bgCtx, cfg)
					t.sumMu.Lock()
					if t.sumGen == gen {
						if err == nil {
							t.sumVal = s
							t.sumAt = time.Now()
							t.sumKey = key
						}
						t.sumRefreshing = false
					}
					t.sumMu.Unlock()
				}()
			}
			return val, nil
		}
	}
	t.sumMu.Unlock()

	s, err := t.computeSummary(ctx, cfg)
	if err != nil {
		return module.Summary{}, err
	}
	t.sumMu.Lock()
	if t.sumGen == gen {
		t.sumVal = s
		t.sumAt = time.Now()
		t.sumKey = key
		t.sumRefreshing = false
	}
	t.sumMu.Unlock()
	return s, nil
}

func (t *Integration) computeSummary(ctx context.Context, cfg connector.Config) (module.Summary, error) {
	c, err := t.cliFor(cfg)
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
		alerts = append(alerts, module.Alert{ID: "tailscale.login", Severity: module.ToneWarn, Title: "Tailscale 需要登录", Link: &module.Link{Module: "network", Tab: "login"}})
	case "NeedsMachineAuth":
		alerts = append(alerts, module.Alert{ID: "tailscale.machine-auth", Severity: module.ToneWarn, Title: "Tailscale 等待管理员批准本机", Link: &module.Link{Module: "network", Tab: "overview"}})
	case "Stopped":
		alerts = append(alerts, module.Alert{ID: "tailscale.stopped", Severity: module.ToneWarn, Title: "Tailscale 已断开", Link: &module.Link{Module: "network", Tab: "overview"}})
	}
	now := time.Now()
	checkExpiry := func(id, name string, exp *time.Time, expired bool) {
		if expired || (exp != nil && !exp.IsZero() && exp.Before(now)) {
			alerts = append(alerts, module.Alert{
				ID:       "tailscale.key.expired." + id,
				Severity: module.ToneError,
				Title:    fmt.Sprintf("Tailscale 节点 %s 密钥已过期", name),
				Detail:   "请重新登录或禁用密钥过期",
				Link:     &module.Link{Module: "network", Tab: "peers"},
			})
			return
		}
		if exp != nil && !exp.IsZero() {
			rem := exp.Sub(now)
			if rem > 0 && rem <= 7*24*time.Hour {
				days := int(rem.Hours()/24) + 1
				alerts = append(alerts, module.Alert{
					ID:       "tailscale.key.expiring." + id,
					Severity: module.ToneWarn,
					Title:    fmt.Sprintf("Tailscale 节点 %s 密钥将于 %d 天内过期", name, days),
					Detail:   "过期时间：" + exp.Local().Format("2006-01-02 15:04"),
					Link:     &module.Link{Module: "network", Tab: "peers"},
				})
			}
		}
	}
	if raw.Self != nil {
		checkExpiry("self", raw.Self.HostName, raw.Self.KeyExpiry, raw.Self.Expired)
	}
	expWarnCount := 0
	for _, p := range raw.Peer {
		if !p.Online || expWarnCount >= 3 {
			continue
		}
		before := len(alerts)
		checkExpiry(p.ID, p.HostName, p.KeyExpiry, p.Expired)
		if len(alerts) > before {
			expWarnCount++
		}
	}
	for i, h := range raw.Health {
		if i >= 3 {
			break
		}
		alerts = append(alerts, module.Alert{ID: fmt.Sprintf("tailscale.health.%d", i), Severity: module.ToneWarn, Title: "Tailscale 健康检查", Detail: h, Link: &module.Link{Module: "network", Tab: "overview"}})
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
