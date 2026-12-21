package store

// EffectiveSharedPaths merges project-level default SharedPaths, legacy Deployment.SharedDirs, and
// instance-level Deployment.SharedPaths (instance overrides project on matching path).
func EffectiveSharedPaths(proj *Project, dep *Deployment) []SharedPathRule {
	combined := make([]SharedPathRule, 0)
	if proj != nil {
		combined = append(combined, proj.SharedPaths...)
	}
	if dep != nil {
		for _, d := range dep.SharedDirs {
			combined = append(combined, SharedPathRule{Path: d, Mode: SharedModeSeedOnce})
		}
		combined = append(combined, dep.SharedPaths...)
	}
	return NormalizeSharedPaths(combined)
}

type PanelSettings struct {
	PasswordEnabled    bool `json:"password_enabled"`
	EnvTokenEnabled    bool `json:"env_token_enabled"`
	AutoInspectMinutes int  `json:"auto_inspect_minutes"` // 0 = disabled
	// RepoRefreshMinutes is how often the 项目 module re-reads every local repository's git status
	// (0 = disabled). Local-only like the rest of the panel settings: it paces this machine's own
	// background work and is not synced.
	RepoRefreshMinutes int `json:"repo_refresh_minutes"`
}

type PanelSettingsInput struct {
	NewPassword        string `json:"new_password"`
	ClearPassword      bool   `json:"clear_password"`
	AutoInspectMinutes *int   `json:"auto_inspect_minutes"`
	RepoRefreshMinutes *int   `json:"repo_refresh_minutes"` // 0 = disabled
}
