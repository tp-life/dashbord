package collect

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "collect", Title: "最近收藏", FeatureID: "collect", Priority: 110, DefaultSpan: 4},
		{ID: "collect-review", Title: "随机回顾", FeatureID: "collect", Priority: 115, DefaultSpan: 4},
	}
}
