package schedule

import "dashbord/internal/module"

// HomeBlocks implements module.HomeContributor so workspace discovers this module's home widgets
// declaratively without manual lists in cmd/dashbord/main.go.
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "today-focus", Title: "今日专注", FeatureID: "schedule", Priority: 40, DefaultSpan: 6},
		{ID: "schedule", Title: "日程", FeatureID: "schedule", Priority: 60, DefaultSpan: 6},
	}
}
