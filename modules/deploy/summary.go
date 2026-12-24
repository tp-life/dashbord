package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/module"

	deploycontract "dashbord/modules/deploy/contract"
	projectscontract "dashbord/modules/projects/contract"
)

const maxListedAlerts = 5

// Summary implements module.Summarizer from stored state only (no SSH): host status and
// deployment runtime status are refreshed by inspections, so this is cheap.
func (s *Server) Summary(ctx context.Context) (module.Summary, error) {
	hosts, err := s.Store.ListHosts()
	if err != nil {
		return module.Summary{}, err
	}
	deps, err := s.Store.ListDeployments("", "")
	if err != nil {
		return module.Summary{}, err
	}

	var alerts []module.Alert
	add := func(a module.Alert) bool {
		if len(alerts) >= maxListedAlerts {
			return false
		}
		alerts = append(alerts, a)
		return true
	}

	online, offline, moreHosts := 0, 0, 0
	for _, h := range hosts {
		switch h.Status {
		case "online":
			online++
			// Check installed networking components (frps / frpc / headscale) on online hosts.
			for _, item := range []struct {
				key   string
				label string
				tab   string
				cs    struct {
					Installed bool
					Running   bool
					Summary   string
				}
			}{
				{"frps", "frps 服务端", "frp-servers", struct {
					Installed bool
					Running   bool
					Summary   string
				}{h.Components.Frps.Installed, h.Components.Frps.Running, h.Components.Frps.Summary}},
				{"frpc", "frpc 客户端", "frp-clients", struct {
					Installed bool
					Running   bool
					Summary   string
				}{h.Components.Frpc.Installed, h.Components.Frpc.Running, h.Components.Frpc.Summary}},
				{"headscale", "Headscale 控制面", "headscale", struct {
					Installed bool
					Running   bool
					Summary   string
				}{h.Components.Headscale.Installed, h.Components.Headscale.Running, h.Components.Headscale.Summary}},
			} {
				if item.cs.Installed && !item.cs.Running {
					if !add(module.Alert{
						ID:       "deploy.comp." + h.ID + "." + item.key,
						Severity: module.ToneWarn,
						Title:    fmt.Sprintf("%s 上的 %s 未运行", h.Name, item.label),
						Detail:   item.cs.Summary,
						Link:     &module.Link{Module: "network", Tab: item.tab},
					}) {
						moreHosts++
					}
				}
			}
		case "offline":
			offline++
			if !add(module.Alert{
				ID: "deploy.host." + h.ID + ".offline", Severity: module.ToneWarn, Title: "机器 " + h.Name + " 离线",
				Detail: h.LastError, Link: &module.Link{Module: "deploy", Tab: "hosts", Ref: h.ID},
			}) {
				moreHosts++
			}
		}
	}

	running, stopped, moreDeps := 0, 0, 0
	for _, d := range deps {
		switch d.RuntimeStatus {
		case "running":
			running++
		case "stopped", "failed":
			stopped++
			name := d.ProjectName
			if d.InstanceName != "" {
				name += " (" + d.InstanceName + ")"
			}
			what := "已停止"
			sev := module.ToneWarn
			if d.RuntimeStatus == "failed" {
				what, sev = "运行失败", module.ToneError
			}
			if !add(module.Alert{
				ID: "deploy.dep." + d.ID + "." + d.RuntimeStatus, Severity: sev, Title: name + " " + what,
				Detail: "位于 " + d.HostName, Link: &module.Link{Module: "deploy", Tab: "deployments", Ref: d.ID},
			}) {
				moreDeps++
			}
		}
	}
	if moreHosts+moreDeps > 0 {
		alerts = append(alerts, module.Alert{
			ID: "deploy.more", Severity: module.ToneWarn, Title: fmt.Sprintf("另有 %d 项异常", moreHosts+moreDeps),
			Link: &module.Link{Module: "deploy", Tab: "overview"},
		})
	}

	tasks := 0
	if s.InitTasks != nil {
		for _, t := range s.InitTasks.List(false) {
			if t.Status == "running" {
				tasks++
			}
		}
	}
	if s.DeployTasks != nil {
		for _, t := range s.DeployTasks.List(false) {
			if t.Status == "running" {
				tasks++
			}
		}
	}

	parts := []string{fmt.Sprintf("%d 台机器", len(hosts)), fmt.Sprintf("%d 个实例", len(deps))}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("%d 个异常", stopped))
	}
	if alerts == nil {
		alerts = []module.Alert{}
	}
	return module.Summary{
		ModuleID: s.ID(),
		State:    module.StateFromAlerts(alerts),
		Headline: strings.Join(parts, " · "),
		Metrics: []module.Metric{
			{Key: "hosts", Label: "机器在线", Value: fmt.Sprintf("%d/%d", online, len(hosts)), Tone: toneIf(offline > 0, module.ToneWarn)},
			{Key: "deployments", Label: "实例运行", Value: fmt.Sprintf("%d/%d", running, len(deps)), Tone: toneIf(stopped > 0, module.ToneWarn)},
			{Key: "tasks", Label: "进行中任务", Value: fmt.Sprintf("%d", tasks), Tone: toneIf(tasks > 0, module.ToneInfo)},
		},
		Alerts:    alerts,
		UpdatedAt: time.Now(),
	}, nil
}

func toneIf(cond bool, t module.Tone) module.Tone {
	if cond {
		return t
	}
	return ""
}

// Manifest implements module.Describer.
func (s *Server) Manifest() module.Manifest {
	return module.Manifest{
		ID: s.ID(), Title: "部署", Description: "部署实例、机器与巡检（在「项目」模块中）", Kind: module.KindBuiltin, Enabled: true, State: "ok",
		Emits: []module.EventSpec{
			{Type: deploycontract.EventHostDeleted, Title: "机器已删除", Description: "本机删除部署机器后发出（payload: host_id），frp 等据此清理该机器的记录"},
		},
		Subscribes: []string{projectscontract.EventDeleted},
	}
}
