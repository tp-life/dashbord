package deploy

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Server) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "deploy", Title: "部署", FeatureID: "projects", Priority: 210, DefaultSpan: 4},
	}
}
