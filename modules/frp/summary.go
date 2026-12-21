package frp

import (
	"context"
	"fmt"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// Summary implements module.Summarizer from SQLite + cached live snapshots (never blocks on SSH).
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	servers, err := m.st.ListFrpServers()
	if err != nil {
		return module.Summary{}, err
	}
	clients, err := m.st.ListFrpClients()
	if err != nil {
		return module.Summary{}, err
	}
	proxies, err := m.st.ListFrpProxies("")
	if err != nil {
		return module.Summary{}, err
	}

	enabledProxies := 0
	for _, p := range proxies {
		if p.Enabled {
			enabledProxies++
		}
	}

	alerts := []module.Alert{}
	addAlert := func(a module.Alert) {
		if len(alerts) < 5 {
			alerts = append(alerts, a)
		}
	}

	m.liveCacheMu.RLock()
	for _, s := range servers {
		if s.External || s.DashboardPort == 0 {
			continue
		}
		if c, ok := m.serverLiveCache[s.ID]; ok && time.Since(c.UpdatedAt) <= 15*time.Minute && c.Err != "" {
			name := s.HostName
			if name == "" {
				name = s.Addr
			}
			addAlert(module.Alert{
				ID:       "frp.server." + s.ID,
				Severity: module.ToneWarn,
				Title:    fmt.Sprintf("FRP 服务端 %s 状态异常", name),
				Detail:   c.Err,
				Link:     &module.Link{Module: "network", Tab: "frp-servers"},
			})
		}
	}
	for _, cl := range clients {
		c, ok := m.clientLiveCache[cl.ID]
		if !ok || time.Since(c.UpdatedAt) > 15*time.Minute {
			continue
		}
		if c.State == stateFailed {
			addAlert(module.Alert{
				ID:       "frp.client." + cl.ID,
				Severity: module.ToneError,
				Title:    fmt.Sprintf("FRP 客户端 %s 运行失败", cl.Name),
				Detail:   c.Err,
				Link:     &module.Link{Module: "network", Tab: "frp-clients"},
			})
			continue
		}
		for _, p := range c.Proxies {
			if p.Status == "start error" || p.Status == "check failed" {
				addAlert(module.Alert{
					ID:       "frp.proxy." + cl.ID + "." + p.Name,
					Severity: module.ToneWarn,
					Title:    fmt.Sprintf("FRP 隧道 %s 异常（%s）", p.Name, p.Status),
					Detail:   p.Err,
					Link:     &module.Link{Module: "network", Tab: "frp-tunnels"},
				})
			}
		}
	}
	m.liveCacheMu.RUnlock()

	return module.Summary{
		ModuleID: m.ID(),
		Title:    "FRP 内网穿透",
		State:    module.StateFromAlerts(alerts),
		Headline: fmt.Sprintf("%d 服务端 · %d 隧道启用", len(servers), enabledProxies),
		Metrics: []module.Metric{
			{Key: "servers", Label: "服务端", Value: fmt.Sprintf("%d", len(servers))},
			{Key: "clients", Label: "客户端", Value: fmt.Sprintf("%d", len(clients))},
			{Key: "tunnels", Label: "启用隧道", Value: fmt.Sprintf("%d/%d", enabledProxies, len(proxies))},
		},
		Alerts:    alerts,
		UpdatedAt: time.Now(),
	}, nil
}
