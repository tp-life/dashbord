package store

import "github.com/tp-life/workbench/extensions/connectors"

// ConnectorDataSyncID returns the canonical UUIDv5 sync EntityID for a Tier 3 external connector
// state item ((connectorID, key) -> deterministic UUIDv5, AGENTS.md §1.2).
func ConnectorDataSyncID(connectorID, key string) string {
	return connectors.DataSyncID(connectorID, key)
}

type (
	// ConnectorSyncItem is one Tier 3 /dashbord-sync/v1 state record (kernel type).
	ConnectorSyncItem = connectors.SyncItem
	// ConnectorSyncBridge proxies Tier 3 connector_data entities (kernel interface).
	ConnectorSyncBridge = connectors.SyncBridge
)
