package localsvc

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "local", Title: "本机服务", FeatureID: "local", Priority: 220, DefaultSpan: 4},
	}
}
