package workspace

import (
	"dashbord/internal/module"

	wbworkspace "github.com/tp-life/dashbord/pkg/workbench/workspace"
)

// DefaultSystemBlocks declares the host-owned workbench infrastructure blocks (onboarding,
// alerts, weekly review, GitHub trending, external connectors slot, tasks, and activity feed).
// Feature modules contribute their own blocks via module.HomeContributor.
func DefaultSystemBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "getting-started", Title: "开始使用", Priority: 10, DefaultSpan: 12, Lead: true},
		{ID: "alerts", Title: "告警状态", Priority: 20, DefaultSpan: 12},
		{ID: "weekly-review", Title: "每周回顾", Priority: 50, DefaultSpan: 6},
		{ID: "github-trending", Title: "GitHub Trending", Priority: 80, DefaultSpan: 6},
		{ID: ConnectorsSlot, Title: "外部集成", Priority: 240, DefaultSpan: 4},
		{ID: "tasks", Title: "后台任务", Priority: 250, DefaultSpan: 6, DefaultSide: true},
		{ID: "activity", Title: "最近活动", Priority: 260, DefaultSpan: 6, DefaultSide: true},
	}
}

// CatalogBundle and CollectHomeCatalog alias pkg/workbench/workspace directly.
type CatalogBundle = wbworkspace.CatalogBundle

var CollectHomeCatalog = wbworkspace.CollectHomeCatalog

// AssembleHome configures w's home order, right-sidebar defaults, lead blocks, and BlockFeature
// map declaratively from systemBlocks + registered builtins + any extra HomeContributor modules
// (such as system-kind warnings or merged books).
func (w *Module) AssembleHome(systemBlocks []module.HomeBlockSpec, extraContributors ...module.Module) {
	all := make([]any, 0, len(w.builtins)+len(extraContributors))
	for _, m := range w.builtins {
		all = append(all, m)
	}
	for _, m := range extraContributors {
		all = append(all, m)
	}
	cat := CollectHomeCatalog(systemBlocks, all...)
	w.declaredSpecs = cat.Specs
	w.SetHomeOrder(cat.Order...)
	w.SetDefaultSide(cat.DefaultSide...)
	w.SetLeadBlocks(cat.LeadBlocks...)
	if w.BlockFeature == nil {
		w.BlockFeature = map[string]string{}
	}
	for k, v := range cat.BlockFeature {
		if _, exists := w.BlockFeature[k]; !exists {
			w.BlockFeature[k] = v
		}
	}
}

func (w *Module) visibleBlockSpecs() []module.HomeBlockSpec {
	if len(w.declaredSpecs) == 0 {
		return nil
	}
	out := make([]module.HomeBlockSpec, 0, len(w.declaredSpecs))
	for _, sp := range w.declaredSpecs {
		if sp.FeatureID != "" && !w.blockEnabled(sp.ID) {
			continue
		}
		out = append(out, sp)
	}
	return out
}
