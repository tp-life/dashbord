package github

import "dashbord/internal/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "github-inbox", Title: "GitHub 动态", FeatureID: "github", Priority: 160, DefaultSpan: 4},
	}
}
