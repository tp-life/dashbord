package deploystore

import "github.com/tp-life/dashbord/modules/hostkit/model"

// EffectiveSharedPaths merges project-level default SharedPaths, legacy Deployment.SharedDirs, and
// instance-level Deployment.SharedPaths (instance overrides project on matching path).
func EffectiveSharedPaths(proj *Project, dep *Deployment) []SharedPathRule {
	combined := make([]SharedPathRule, 0)
	if proj != nil {
		combined = append(combined, proj.SharedPaths...)
	}
	if dep != nil {
		for _, d := range dep.SharedDirs {
			combined = append(combined, SharedPathRule{Path: d, Mode: model.SharedModeSeedOnce})
		}
		combined = append(combined, dep.SharedPaths...)
	}
	return NormalizeSharedPaths(combined)
}
