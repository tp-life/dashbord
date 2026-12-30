// 宿主负责本机同步设置、设备身份与账本接线。连接凭据及本机密钥代次不登记为跨端业务变更。
package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
)

const syncSettingsKey = "sync"

// SyncDeterministicUUID5 returns a stable UUIDv5 derived from parts.
func SyncDeterministicUUID5(parts ...string) string {
	return wbstore.SyncDeterministicUUID5(parts...)
}

// Sync module IDs.
const (
	SyncModNotes       = "notes"
	SyncModSchedule    = "schedule"
	SyncModProjects    = "projects"
	SyncModRSS         = "rss"
	SyncModHosts       = "hosts"
	SyncModProxyd      = "proxyd"
	SyncModTailscale    = "tailscale"
	SyncModRemoteAccess = "remote_access"
	SyncModFrp          = "frp"
	SyncModPreferences = "preferences"
	SyncModPlugins     = "plugins"
	SyncModWarnings    = "warnings"
	SyncModHot         = "hot"
	SyncModPractice    = "practice"
	SyncModCodelab     = "codelab"
	SyncModDevtools    = "devtools"
	SyncModConnectors  = "connectors"
	SyncModCollect     = "collect"
	SyncModAssets      = "assets"
	SyncModBooks       = "books"
	SyncModGitHub      = "github"
	SyncModPortfolio   = "portfolio"
	SyncModModuleData  = "module_data"
)

// AllSyncModules lists the selectable sync modules in UI display order.
var AllSyncModules = []string{
	SyncModNotes,
	SyncModSchedule,
	SyncModProjects,
	SyncModRSS,
	SyncModHosts,
	SyncModProxyd,
	SyncModTailscale,
	SyncModRemoteAccess,
	SyncModFrp,
	SyncModPreferences,
	SyncModPlugins,
	SyncModModuleData,
	SyncModWarnings,
	SyncModHot,
	SyncModPractice,
	SyncModCodelab,
	SyncModDevtools,
	SyncModConnectors,
	SyncModCollect,
	SyncModAssets,
	SyncModBooks,
	SyncModGitHub,
	SyncModPortfolio,
}

// SyncSettings is the kernel sync configuration: Modules is keyed by sync module ID and the proxyd
// apply mode lives in ApplyModes[SyncModProxyd]. It is device-local (sealed in app_settings under
// "sync", never synced).
type SyncSettings = wbstore.SyncSettings

// DefaultSyncSettings returns the flagship defaults: Cloudflare R2 preset, "dashbord-sync" prefix,
// 512 MB quota cap and the default-selected modules.
func DefaultSyncSettings() SyncSettings {
	host, _ := os.Hostname()
	if strings.TrimSpace(host) == "" {
		host = "Dashbord"
	}
	d := wbstore.DefaultSyncSettings()
	d.DeviceName = host
	d.Prefix = "dashbord-sync"
	d.Modules = map[string]bool{
		SyncModNotes: true, SyncModSchedule: true, SyncModProjects: true, SyncModRSS: true,
		SyncModPreferences: true, SyncModPlugins: true, SyncModModuleData: true, SyncModCollect: true, SyncModBooks: true,
	}
	return d
}

// legacySyncSettings carries the fields that only the pre-kernel flagship JSON had.
type legacySyncSettings struct {
	ProxydApplyMode string `json:"proxyd_apply_mode"`
}

// DecodeSyncSettings parses saved or posted settings JSON. The pre-kernel flagship shape stored the
// proxyd apply mode as "proxyd_apply_mode"; it is folded into ApplyModes unless that already names
// proxyd. The module set in raw replaces the defaults instead of merging with them.
func DecodeSyncSettings(raw []byte, base SyncSettings) (SyncSettings, error) {
	out := base.Clone()
	out.Modules = nil
	if err := json.Unmarshal(raw, &out); err != nil {
		return base, err
	}
	var legacy legacySyncSettings
	_ = json.Unmarshal(raw, &legacy)
	if legacy.ProxydApplyMode != "" {
		if _, ok := out.ApplyModes[SyncModProxyd]; !ok {
			if out.ApplyModes == nil {
				out.ApplyModes = map[string]string{}
			}
			out.ApplyModes[SyncModProxyd] = legacy.ProxydApplyMode
		}
	}
	if out.Modules == nil {
		out.Modules = base.Clone().Modules
	}
	// 加载历史设置时同样移除内置开关，保留外部连接器和其他模块的原有选择。
	delete(out.Modules, "market")
	return out, nil
}

// SyncState, SyncCursor, SyncOutboxItem, and SyncConflict are aliased from pkg/workbench/store
// so standalone Workbench modules and flagship Dashbord adapters share identical Go types.
type (
	SyncState      = wbstore.SyncState
	SyncCursor     = wbstore.SyncCursor
	SyncOutboxItem = wbstore.SyncOutboxItem
	SyncConflict   = wbstore.SyncConflict
)

func (s *Store) migrateSync() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS sync_state (
	module      TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	base_hash   TEXT NOT NULL DEFAULT '',
	base_hlc    TEXT NOT NULL DEFAULT '',
	field_hlcs  TEXT NOT NULL DEFAULT '{}',
	local_dirty INTEGER NOT NULL DEFAULT 0,
	local_hlc   TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (module, entity_type, entity_id)
);
CREATE TABLE IF NOT EXISTS sync_cursors (
	module           TEXT NOT NULL,
	remote_device_id TEXT NOT NULL,
	last_seq         INTEGER NOT NULL DEFAULT 0,
	last_snapshot    TEXT NOT NULL DEFAULT '',
	updated_at       DATETIME NOT NULL,
	PRIMARY KEY (module, remote_device_id)
);
CREATE TABLE IF NOT EXISTS sync_outbox (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	module      TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	hlc         TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sync_outbox_mod ON sync_outbox(module, id);
CREATE TABLE IF NOT EXISTS sync_conflicts (
	id                 TEXT PRIMARY KEY,
	module             TEXT NOT NULL,
	entity_type        TEXT NOT NULL,
	entity_id          TEXT NOT NULL,
	copy_id            TEXT NOT NULL DEFAULT '',
	kind               TEXT NOT NULL DEFAULT 'edit_conflict',
	winner             TEXT NOT NULL DEFAULT '',
	summary            TEXT NOT NULL DEFAULT '',
	payload_json       TEXT NOT NULL DEFAULT '',
	local_payload      TEXT NOT NULL DEFAULT '',
	remote_payload     TEXT NOT NULL DEFAULT '',
	local_hlc          TEXT NOT NULL DEFAULT '',
	remote_hlc         TEXT NOT NULL DEFAULT '',
	remote_device_name TEXT NOT NULL DEFAULT '',
	resolved           INTEGER NOT NULL DEFAULT 0,
	resolution         TEXT NOT NULL DEFAULT '',
	resolved_at        DATETIME,
	created_at         DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sync_conflicts_open ON sync_conflicts(resolved, created_at DESC);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn("sync_state", "local_hlc", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for _, col := range [][2]string{
		{"kind", "TEXT NOT NULL DEFAULT 'edit_conflict'"},
		{"winner", "TEXT NOT NULL DEFAULT ''"},
		{"local_payload", "TEXT NOT NULL DEFAULT ''"},
		{"remote_payload", "TEXT NOT NULL DEFAULT ''"},
		{"local_hlc", "TEXT NOT NULL DEFAULT ''"},
		{"remote_hlc", "TEXT NOT NULL DEFAULT ''"},
		{"remote_device_name", "TEXT NOT NULL DEFAULT ''"},
		{"resolution", "TEXT NOT NULL DEFAULT ''"},
		{"resolved_at", "DATETIME"},
	} {
		if err := s.ensureColumn("sync_conflicts", col[0], col[1]); err != nil {
			return err
		}
	}
	// Clean up legacy sync tracking rows for ssh_key (moved from hosts -> preferences)
	// and git_account (moved from projects -> preferences) so syncer never mistakes the
	// module relocation for local deletions and broadcasts tombstones to older devices.
	_, _ = s.db.Exec(`DELETE FROM sync_state WHERE (module=? AND entity_type='ssh_key') OR (module=? AND entity_type='git_account')`, SyncModHosts, SyncModProjects)
	_, _ = s.db.Exec(`DELETE FROM sync_outbox WHERE (module=? AND entity_type='ssh_key') OR (module=? AND entity_type='git_account')`, SyncModHosts, SyncModProjects)
	return nil
}

// GetSyncSettings 无参数，返回本机同步设置或解密、读取、初始化错误。
// 常规读取只依赖 SQLite 的单行快照。首次初始化需要与设置保存串行，防止两个请求生成不同设备身份。
func (s *Store) GetSyncSettings() (SyncSettings, error) {
	current, err := s.readSyncSettings()
	if err != nil || strings.TrimSpace(current.DeviceID) != "" {
		return current, err
	}
	s.syncSettingsMu.Lock()
	defer s.syncSettingsMu.Unlock()
	return s.ensureSyncSettingsLocked()
}

// readSyncSettings 无参数，只读并归一化设置，返回现有值或存储、解码错误。
// 读取本身不创建身份，避免在取得写锁前生成后续请求无法复用的设备标识。
func (s *Store) readSyncSettings() (SyncSettings, error) {
	return s.readSyncSettingsAt(context.Background(), s.db)
}

// readSyncSettingsAt 接收 ctx（context.Context，查询时限）及 db（连接池或恢复事务），返回归一化设置或查询、解密错误。
// 不创建新身份或另取连接。恢复账本必须对提交时的设置进行同一套兼容解码，避免旧配置被当成新设备。
func (s *Store) readSyncSettingsAt(ctx context.Context, db syncRowReader) (SyncSettings, error) {
	def := DefaultSyncSettings()
	var raw json.RawMessage
	row := db.QueryRowContext(ctx, "SELECT value_enc FROM app_settings WHERE key=?", syncSettingsKey)
	found, err := s.scanAppSetting(row, syncSettingsKey, &raw)
	if err != nil {
		return def, err
	}
	out := def
	if found && len(raw) > 0 {
		if out, err = DecodeSyncSettings(raw, def); err != nil {
			return def, err
		}
	}
	return out.Normalized(def), nil
}

// ensureSyncSettingsLocked 无参数，返回已持久化身份的本机设置或存储错误。调用方必须持有 syncSettingsMu。
// 等锁期间可能已经保存过设备和授权，必须重新读取；单行加密写入由 SQLite 原子提交，无需跨表事务。
func (s *Store) ensureSyncSettingsLocked() (SyncSettings, error) {
	current, err := s.readSyncSettings()
	if err != nil || strings.TrimSpace(current.DeviceID) != "" {
		return current, err
	}
	current.DeviceID = uuid.NewString()
	current = current.Normalized(DefaultSyncSettings())
	if err := s.saveEncryptedSetting(syncSettingsKey, current); err != nil {
		return SyncSettings{}, err
	}
	return current, nil
}

// BackupLedger 无参数，返回独立的内核账本句柄，无错误。共用原库连接和密钥，不建新表。
// 临时备份引擎初始化时会安装时钟和出站回调，单独的句柄可避免覆盖常驻同步引擎的回调。
func (s *Store) BackupLedger() *wbstore.SyncTables {
	return wbstore.NewSyncTables(s.db, s.cipher)
}

// ConfirmBackupEpoch 接收 base（SyncSettings，导出时设置）和 epoch（int，内核确认的远端密钥代次）。
// 返回确认后的设置或冲突、存储错误。与同一宿主的配置保存共用锁，只改本机代次，不登记出站。
// 复核时禁止拿过期配置覆盖新桶、设备和凭据授权。单行密文替换由 SQLite 原子提交。
func (s *Store) ConfirmBackupEpoch(base SyncSettings, epoch int) (SyncSettings, error) {
	s.syncSettingsMu.Lock()
	defer s.syncSettingsMu.Unlock()
	current, err := s.ensureSyncSettingsLocked()
	if err != nil {
		return SyncSettings{}, err
	}
	if !reflect.DeepEqual(current, base) || epoch <= 0 {
		return SyncSettings{}, errors.New("备份期间同步设置已变化，请重新备份")
	}
	current.KeyEpoch = epoch
	if err := s.saveEncryptedSetting(syncSettingsKey, current); err != nil {
		return SyncSettings{}, err
	}
	return current, nil
}

// SaveSyncSettings 接收 in（SyncSettings，用户设置），返回实际保存值或读取、加密错误。
// 本机同一仓储串行执行读取与保存，保留省略的凭据，避免备份确认代次时覆盖并行编辑。
func (s *Store) SaveSyncSettings(in SyncSettings) (SyncSettings, error) {
	s.syncSettingsMu.Lock()
	defer s.syncSettingsMu.Unlock()
	cur, err := s.ensureSyncSettingsLocked()
	if err != nil {
		return SyncSettings{}, err
	}
	if in.DeviceID == "" {
		in.DeviceID = cur.DeviceID
	}
	if in.SecretKey == "" {
		in.SecretKey = cur.SecretKey
	}
	if in.Passphrase == "" {
		in.Passphrase = cur.Passphrase
	}
	if in.KeyEpoch == 0 {
		in.KeyEpoch = cur.KeyEpoch
	}
	in = in.Normalized(DefaultSyncSettings())
	// 兼容旧客户端提交的配置，过滤已移除的内置开关，不删除存档或远端备份。
	in = in.Clone()
	delete(in.Modules, "market")
	if err := s.saveEncryptedSetting(syncSettingsKey, in); err != nil {
		return SyncSettings{}, err
	}
	return in, nil
}

// RecordSyncChange records a local user-originated change into sync_outbox and upserts sync_state
// with local_dirty=1 and an exact local_hlc (kernel SyncTables).
// Sync engine merge writes MUST NOT call this method (preventing ping-pong loops).
func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	_ = s.SyncTables.RecordSyncChange(module, entityType, entityID, deleted)
}

// AddSyncConflict records a new conflict (idempotent by ID); proxyd preview items get their own kind.
func (s *Store) AddSyncConflict(c SyncConflict) error {
	if c.Kind == "" && c.EntityType == "proxyd_pending" {
		c.Kind = "proxyd_pending"
	}
	return s.SyncTables.AddSyncConflict(c)
}

// ServerSyncSettings derives the new instance's sync settings from this device's: same storage and
// passphrase, but its own device ID and name, and never the modules that act on the machine itself.
func ServerSyncSettings(cur SyncSettings, deviceName string) (SyncSettings, error) {
	if strings.TrimSpace(cur.Bucket) == "" || strings.TrimSpace(cur.AccessKey) == "" || cur.SecretKey == "" {
		return SyncSettings{}, errors.New("本机尚未配置同步存储")
	}
	if cur.Passphrase == "" {
		return SyncSettings{}, errors.New("本机尚未设置同步口令")
	}
	out := cur.Clone()
	out.DeviceID = "" // the server keeps the ID it generated itself
	out.DeviceName = deviceName
	out.Enabled = true
	out.Modules[SyncModProxyd] = false    // desktop proxy config must not land in the server's proxyd
	out.Modules[SyncModTailscale] = false // node settings are per machine
	out.HasSecret, out.HasPassphrase = false, false
	return out, nil
}
