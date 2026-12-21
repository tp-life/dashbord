package syncer

import (
	"encoding/json"
	"time"

	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// MaxEntityPayloadBytes guards single-entity size (2 MiB uncompressed) to protect R2 free-tier quota.
const MaxEntityPayloadBytes = wbsyncer.MaxEntityPayloadBytes

// All core multi-device sync protocol types and adapter contracts are aliased from
// pkg/workbench/syncer so standalone Workbench modules plug directly into Dashbord's sync engine.
type (
	ChangeRecord       = wbsyncer.ChangeRecord
	LogBatch           = wbsyncer.LogBatch
	ModuleSnapshot     = wbsyncer.ModuleSnapshot
	DeviceBackup       = wbsyncer.DeviceBackup
	ExportOpts         = wbsyncer.ExportOpts
	ApplyOpts          = wbsyncer.ApplyOpts
	ApplyResult        = wbsyncer.ApplyResult
	ConflictResolver   = wbsyncer.ConflictResolver
	PartialDeleteGuard = wbsyncer.PartialDeleteGuard
	RestoreResult      = wbsyncer.RestoreResult
	Adapter            = wbsyncer.Adapter
	Provider           = wbsyncer.Provider
	UsageReport        = wbsyncer.UsageReport
	ModuleSyncStatus   = wbsyncer.ModuleSyncStatus
	SyncStatus         = wbsyncer.SyncStatus
	RunReport          = wbsyncer.RunReport
	ModuleRun          = wbsyncer.ModuleRun
	SnapshotInfo       = wbsyncer.SnapshotInfo
	BackupInfo         = wbsyncer.BackupInfo
	GCReport           = wbsyncer.GCReport
	LWWEntitySpec      = wbsyncer.LWWEntitySpec
)

func ApplyStandardLWW(sp LWWEntitySpec) (ApplyResult, error) {
	return wbsyncer.ApplyStandardLWW(sp)
}

func MarshalAndHash(v any) (json.RawMessage, string) {
	return wbsyncer.MarshalAndHash(v)
}

func TruncTimePtr(t *time.Time) *time.Time {
	return wbsyncer.TruncTimePtr(t)
}
