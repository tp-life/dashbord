package assets

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "assets-recent", Title: "最近素材", FeatureID: "assets", Priority: 120, DefaultSpan: 4},
		{ID: "assets-overview", Title: "素材存储概览", FeatureID: "assets", Priority: 125, DefaultSpan: 4},
	}
}
