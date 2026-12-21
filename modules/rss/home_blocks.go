package rss

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "rss", Title: "阅读", FeatureID: "rss", Priority: 90, DefaultSpan: 6},
		{ID: "highlights-review", Title: "划线回顾", FeatureID: "rss", Priority: 98, DefaultSpan: 4},
	}
}
