package adapters

import (
	"dashbord/internal/store"

	"github.com/tp-life/workbench/extensions/connectors"
)

// ConnectorsAdapter syncs dynamic external connector registrations and Tier 3 connector data
// (kernel github.com/tp-life/workbench/extensions/connectors).
type ConnectorsAdapter = connectors.ConnectorsAdapter

// NewConnectorsAdapter returns the kernel "connectors" adapter on the flagship database.
func NewConnectorsAdapter(st *store.Store) *ConnectorsAdapter {
	return connectors.NewSyncAdapter(st.Connectors(), st)
}
