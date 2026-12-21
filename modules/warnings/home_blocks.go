package warnings

import "github.com/tp-life/dashbord/pkg/workbench/module"

// HomeBlocks implements module.HomeContributor. FeatureID "-" marks an always-on system block.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "warnings", Title: "自我警示", FeatureID: "-", Priority: 30, DefaultSpan: 6},
	}
}
