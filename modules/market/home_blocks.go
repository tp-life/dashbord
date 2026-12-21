package market

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "market-cn", Title: "A 股", FeatureID: "market", Priority: 170, DefaultSpan: 6},
		{ID: "market-crypto", Title: "加密货币", FeatureID: "market", Priority: 172, DefaultSpan: 6},
		{ID: "market-hk", Title: "港股", FeatureID: "market", Priority: 174, DefaultSpan: 6},
		{ID: "market-us", Title: "美股", FeatureID: "market", Priority: 176, DefaultSpan: 6},
	}
}
