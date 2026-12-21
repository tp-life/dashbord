package adapters

import (
	"encoding/json"

	"dashbord/internal/store"
	moddevtools "github.com/tp-life/dashbord/modules/devtools"
)

// NewDevtoolsAdapter wraps standalone modules/devtools' DevtoolsAdapter and wires flagship's
// legacy `github_settings` backup restore hook for pre-split snapshots.
func NewDevtoolsAdapter(st *store.Store) *moddevtools.DevtoolsAdapter {
	ad := moddevtools.NewDevtoolsAdapter(st.DevtoolsStore())
	ad.LegacyGitHubRestore = func(payload json.RawMessage) error {
		var cfg store.GitHubWatchSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		return st.SyncSaveGitHubWatchSettings(cfg)
	}
	return ad
}
