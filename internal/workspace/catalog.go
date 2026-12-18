package workspace

import (
	"reflect"
	"sort"

	"dashbord/internal/module"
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

// CatalogBundle holds the resolved home arrangement rules derived from declarative HomeContributor
// modules and host system blocks.
type CatalogBundle struct {
	Order        []string
	DefaultSide  []string
	LeadBlocks   []string
	BlockFeature map[string]string
	Specs        []module.HomeBlockSpec
}

// CollectHomeCatalog aggregates systemBlocks and every module implementing module.HomeContributor,
// sorts stably by Priority ascending, and derives default order, right-rail blocks, lead blocks,
// and block-to-feature ownership without manual lists in main.go.
func CollectHomeCatalog(systemBlocks []module.HomeBlockSpec, contributors ...any) CatalogBundle {
	raw := make([]module.HomeBlockSpec, 0, len(systemBlocks)+len(contributors)*2)
	raw = append(raw, systemBlocks...)

	for _, c := range contributors {
		if c == nil {
			continue
		}
		hc, ok := c.(module.HomeContributor)
		if !ok {
			continue
		}
		fallbackFeature := ""
		rv := reflect.ValueOf(c)
		if m, ok := c.(module.Module); ok && !(rv.Kind() == reflect.Ptr && rv.IsNil()) {
			fallbackFeature = m.ID()
		}
		for _, sp := range hc.HomeBlocks() {
			if sp.ID == "" {
				continue
			}
			if sp.FeatureID == "-" {
				sp.FeatureID = ""
			} else if sp.FeatureID == "" && fallbackFeature != "" {
				sp.FeatureID = fallbackFeature
			}
			if sp.DefaultSpan == 0 {
				sp.DefaultSpan = 6
			}
			if sp.Priority == 0 {
				sp.Priority = 100
			}
			raw = append(raw, sp)
		}
	}

	sort.SliceStable(raw, func(i, j int) bool {
		return raw[i].Priority < raw[j].Priority
	})

	out := CatalogBundle{
		Order:        make([]string, 0, len(raw)),
		DefaultSide:  []string{},
		LeadBlocks:   []string{},
		BlockFeature: map[string]string{},
		Specs:        make([]module.HomeBlockSpec, 0, len(raw)),
	}
	seen := map[string]bool{}
	for _, sp := range raw {
		if seen[sp.ID] {
			continue
		}
		seen[sp.ID] = true
		out.Order = append(out.Order, sp.ID)
		if sp.DefaultSide {
			out.DefaultSide = append(out.DefaultSide, sp.ID)
		}
		if sp.Lead {
			out.LeadBlocks = append(out.LeadBlocks, sp.ID)
		}
		if sp.FeatureID != "" {
			out.BlockFeature[sp.ID] = sp.FeatureID
		}
		if sp.ID != ConnectorsSlot {
			out.Specs = append(out.Specs, sp)
		}
	}
	return out
}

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
