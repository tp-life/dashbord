package main

import (
	"context"

	"dashbord/internal/connector"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/module"
	wbworkspace "github.com/tp-life/workbench/workspace"
)

// homeSystemBlocks declares the host-owned workbench blocks (onboarding, alerts, external
// integrations slot, tasks, activity feed). Feature modules — and the trending/weekly widgets —
// contribute their own blocks via module.HomeContributor.
func homeSystemBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "getting-started", Title: "开始使用", Priority: 10, DefaultSpan: 12, Lead: true},
		{ID: "alerts", Title: "告警状态", Priority: 20, DefaultSpan: 12},
		{ID: wbworkspace.ConnectorsSlot, Title: "外部集成", Priority: 240, DefaultSpan: 4},
		{ID: "tasks", Title: "后台任务", Priority: 250, DefaultSpan: 6, DefaultSide: true},
		{ID: "activity", Title: "最近活动", Priority: 260, DefaultSpan: 6, DefaultSide: true},
	}
}

// legacyFixedHomeBlocks keep their default slot when a layout saved before the home-only widgets
// existed is upgraded (they used to be pinned widgets rather than movable module cards).
var legacyFixedHomeBlocks = []string{"schedule", "notes", "rss"}

// newHome builds the kernel home engine over the flagship store, with the built-in integrations
// (proxyd, tailscale, …) as its extra modules; conns may be nil.
func newHome(st *store.Store, conns *connector.Manager, builtins ...module.Module) *wbworkspace.Home {
	var extras wbworkspace.ExtraSource
	if conns != nil {
		extras = conns
	}
	h := wbworkspace.NewHome(st, extras, builtins...)
	h.LegacyFixedBlocks = legacyFixedHomeBlocks
	if conns != nil {
		h.ExtraStates = func(ctx context.Context) any {
			if s := conns.States(ctx); s != nil {
				return s
			}
			return []connector.State{}
		}
	}
	return h
}
