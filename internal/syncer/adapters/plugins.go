package adapters

import (
	"dashbord/internal/store"

	"github.com/tp-life/workbench/extensions/plugins"
)

// PluginsAdapter syncs frontend plugins (kernel github.com/tp-life/workbench/extensions/plugins).
type PluginsAdapter = plugins.PluginsAdapter

// NewPluginsAdapter returns the kernel "plugins" adapter on the flagship database.
func NewPluginsAdapter(st *store.Store) *PluginsAdapter { return plugins.NewSyncAdapter(st.Plugins(), st) }
