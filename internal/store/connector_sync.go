package store

import (
	"context"
	"encoding/json"
)

// ConnectorDataSyncID returns the canonical UUIDv5 sync EntityID for a Tier 3 external connector
// state item (`(connectorID, key)` -> deterministic UUIDv5, AGENTS.md §1.2).
func ConnectorDataSyncID(connectorID, key string) string {
	return SyncDeterministicUUID5("connector-data", connectorID, key)
}

// ConnectorSyncItem represents one canonical state record exported from or applied to a dynamic
// external connector implementing the Tier 3 `/dashbord-sync/v1` protocol (Architecture Plan §7).
type ConnectorSyncItem struct {
	ConnectorID     string            `json:"connector_id"`
	Key             string            `json:"key"`
	Data            json.RawMessage   `json:"data"`
	Secrets         map[string]string `json:"secrets,omitempty"`
	SecretsRedacted bool              `json:"secrets_redacted,omitempty"`
}

// ConnectorSyncBridge allows `ConnectorsAdapter` to proxy encrypted Tier 3 `connector_data`
// entities across devices without exposing R2 credentials to the external connector process.
type ConnectorSyncBridge interface {
	ExportAllConnectorData(ctx context.Context, includeCredentials bool) ([]ConnectorSyncItem, error)
	ExportConnectorDataByEntityID(ctx context.Context, entityID string, includeCredentials bool) (*ConnectorSyncItem, error)
	CheckConnectorDataEntityOnline(ctx context.Context, entityID string, includeCredentials bool) (item *ConnectorSyncItem, online bool, err error)
	ExportConnectorDataItem(ctx context.Context, connectorID, key string, includeCredentials bool) (*ConnectorSyncItem, bool, error)
	AllSyncConnectorsOnline(ctx context.Context) bool
	ApplyConnectorDataItem(ctx context.Context, item ConnectorSyncItem, deleted bool, hlc string) (applied bool, err error)
	DeleteConnectorDataByEntityID(ctx context.Context, entityID string, hlc string) (applied bool, err error)
	RestoreConnectorDataItems(ctx context.Context, connectorID string, items []ConnectorSyncItem) (restored int, err error)
}
