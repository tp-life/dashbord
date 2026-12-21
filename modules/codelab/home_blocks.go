package codelab

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "codelab-reading", Title: "源码阅读", FeatureID: "codelab", Priority: 150, DefaultSpan: 6},
	}
}
