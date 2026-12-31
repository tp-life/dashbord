package proxyd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/module"
)

// overviewSummary is the subset of proxyd's /api/overview the workbench card needs.
type overviewSummary struct {
	Mode        string `json:"mode"`
	SystemProxy bool   `json:"system_proxy"`
	TUN         struct {
		Enabled bool `json:"enabled"`
		Active  bool `json:"active"`
	} `json:"tun"`
	Nodes []struct {
		Alive bool `json:"alive"`
	} `json:"nodes"`
	Subscriptions []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
		State   string `json:"state"`
	} `json:"subscriptions"`
	VersionCheck *struct {
		State   string `json:"state"`
		Latest  string `json:"latest"`
		Current string `json:"current"`
	} `json:"version_check"`
}

var modeLabel = map[string]string{"rule": "规则模式", "global": "全局模式", "direct": "直连模式"}

func onOff(b bool) string {
	if b {
		return "开启"
	}
	return "关闭"
}

const (
	summaryFreshTTL = 20 * time.Second
	summaryStaleTTL = 2 * time.Minute
)

// Summary implements connector.Summarizer with a stale-while-revalidate cache so home summaries
// avoid blocking synchronously on proxyd's /api/overview HTTP request.
func (p *Integration) Summary(ctx context.Context) (module.Summary, error) {
	p.sumMu.Lock()
	gen := p.sumGen
	if !p.sumAt.IsZero() {
		age := time.Since(p.sumAt)
		if age < summaryFreshTTL {
			val := p.sumVal
			p.sumMu.Unlock()
			return val, nil
		}
		if age < summaryStaleTTL {
			val := p.sumVal
			shouldRefresh := !p.sumRefreshing
			if shouldRefresh {
				p.sumRefreshing = true
			}
			p.sumMu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					s, err := p.computeSummary(bgCtx)
					p.sumMu.Lock()
					if p.sumGen == gen {
						if err == nil {
							p.sumVal = s
							p.sumAt = time.Now()
						}
						p.sumRefreshing = false
					}
					p.sumMu.Unlock()
				}()
			}
			return val, nil
		}
	}
	p.sumMu.Unlock()

	s, err := p.computeSummary(ctx)
	if err != nil {
		return module.Summary{}, err
	}
	p.sumMu.Lock()
	if p.sumGen == gen {
		p.sumVal = s
		p.sumAt = time.Now()
		p.sumRefreshing = false
	}
	p.sumMu.Unlock()
	return s, nil
}

func (p *Integration) computeSummary(ctx context.Context) (module.Summary, error) {
	c, err := p.Client()
	if err != nil {
		return module.Summary{}, err
	}
	var ov overviewSummary
	if err := c.Get(ctx, "/api/overview", &ov); err != nil {
		return module.Summary{}, err
	}

	alive := 0
	for _, n := range ov.Nodes {
		if n.Alive {
			alive++
		}
	}
	alerts := []module.Alert{}
	for _, s := range ov.Subscriptions {
		if s.Enabled && s.State == "error" {
			alerts = append(alerts, module.Alert{
				ID: "proxyd.sub." + s.Name, Severity: module.ToneWarn, Title: "订阅 " + s.Name + " 更新失败",
				Link: &module.Link{Module: ID, Tab: "subs", Ref: s.Name},
			})
		}
	}
	if ov.TUN.Enabled && !ov.TUN.Active {
		alerts = append(alerts, module.Alert{
			ID: "proxyd.tun", Severity: module.ToneWarn, Title: "TUN 已开启但未生效",
			Link: &module.Link{Module: ID, Tab: "overview"},
		})
	}
	if len(ov.Nodes) > 0 && alive == 0 {
		alerts = append(alerts, module.Alert{
			ID: "proxyd.nodes.dead", Severity: module.ToneError, Title: "没有可用节点",
			Link: &module.Link{Module: ID, Tab: "nodes"},
		})
	}

	mode := modeLabel[ov.Mode]
	if mode == "" {
		mode = ov.Mode
	}
	parts := []string{mode}
	if ov.TUN.Active {
		parts = append(parts, "TUN 运行中")
	}
	if ov.SystemProxy {
		parts = append(parts, "系统代理")
	}
	if v := ov.VersionCheck; v != nil && v.State == "available" && v.Latest != "" {
		parts = append(parts, "可更新到 "+v.Latest)
	}

	tun := "关闭"
	tunTone := module.Tone("")
	switch {
	case ov.TUN.Active:
		tun = "运行中"
	case ov.TUN.Enabled:
		tun, tunTone = "未生效", module.ToneWarn
	}
	nodeTone := module.Tone("")
	if len(ov.Nodes) > 0 && alive == 0 {
		nodeTone = module.ToneError
	}
	return module.Summary{
		State:    module.StateFromAlerts(alerts),
		Headline: strings.Join(parts, " · "),
		Metrics: []module.Metric{
			{Key: "mode", Label: "模式", Value: mode},
			{Key: "nodes", Label: "可用节点", Value: fmt.Sprintf("%d/%d", alive, len(ov.Nodes)), Tone: nodeTone},
			{Key: "tun", Label: "TUN", Value: tun, Tone: tunTone},
			{Key: "system_proxy", Label: "系统代理", Value: onOff(ov.SystemProxy)},
		},
		Alerts:    alerts,
		UpdatedAt: time.Now(),
	}, nil
}

// StopRisk implements connector.StopRisker: stopping proxyd while it owns the system proxy or a TUN
// device can cut this machine's network.
func (p *Integration) StopRisk(ctx context.Context) string {
	c, err := p.Client()
	if err != nil {
		return ""
	}
	var ov overviewSummary
	if err := c.Get(ctx, "/api/overview", &ov); err != nil {
		return ""
	}
	var parts []string
	if ov.TUN.Active || ov.TUN.Enabled {
		parts = append(parts, "TUN")
	}
	if ov.SystemProxy {
		parts = append(parts, "系统代理")
	}
	if len(parts) == 0 {
		return ""
	}
	return "proxyd 开启了 " + strings.Join(parts, " / ") + "，停止后本机网络可能中断"
}
