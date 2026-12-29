package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	wbstore "github.com/tp-life/workbench/store"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"

	deploystore "dashbord/modules/deploy/store"
	hostmodel "dashbord/modules/hostkit/model"
)

// ErrNotFound is shared with the host-domain module stores (modules/hostkit/model).
var ErrNotFound = hostmodel.ErrNotFound

type Store struct {
	// pubMu guards publisher, the event sink handed to module stores (SetPublisher).
	pubMu     sync.RWMutex
	publisher func(events.Event)

	db          *sql.DB
	tokens      *apitokens.Service
	plugins     *plugins.SQLStore
	connectors  *connectors.SQLStore
	cacheDB     *sql.DB
	dbPath      string
	cacheDBPath string
	cipher      *crypto.Cipher

	// panelMu guards panelCache, the decrypted panel settings row. It is read on every API request
	// for auth, so caching it avoids a SQLite query plus AES decryption each time.
	panelMu    sync.Mutex
	panelCache *panelStoredPayload

	// SyncTables is the kernel sync ledger (state, outbox, cursors, conflicts) over this connection;
	// the DDL stays in migrateSync because the schema fingerprint covers its exact text.
	*wbstore.SyncTables

	// wbMu guards wbCached, the kernel-store wrapper shared by WorkbenchStore callers (module
	// stores and host services), so its kernel migrations run once rather than per call.
	wbMu     sync.Mutex
	wbCached *wbstore.Store
}

func Open(dbPath string, cipher *crypto.Cipher) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=secure_delete(1)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite single-writer stability

	cachePath := cachePathFor(dbPath)
	cacheDB, err := openCacheDB(cachePath)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	s := &Store{db: db, cacheDB: cacheDB, dbPath: dbPath, cacheDBPath: cachePath, cipher: cipher,
		SyncTables: wbstore.NewSyncTables(db, cipher)}
	s.SyncTables.SetDeviceIDFunc(func() string {
		if s.cipher == nil {
			return ""
		}
		cfg, err := s.GetSyncSettings()
		if err != nil {
			return ""
		}
		return cfg.DeviceID
	})
	if err := checkSchemaVersion(db); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		return nil, err
	}
	if err := s.migrate(); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		return nil, err
	}
	if err := deploystore.SeedBuiltinInitScripts(s.db); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		return nil, err
	}
	if err := recordSchemaVersion(db); err != nil {
		_ = cacheDB.Close()
		_ = db.Close()
		return nil, fmt.Errorf("record schema version: %w", err)
	}
	_ = os.Chmod(dbPath, 0o600)
	return s, nil
}

func (s *Store) DBPath() string { return s.dbPath }

func (s *Store) CacheDBPath() string { return s.cacheDBPath }

// DB returns the main SQLite handle for host-owned read-only aggregators (search, backlinks).
func (s *Store) DB() *sql.DB { return s.db }

// CacheDB returns the local-only cache.db handle (never synced).
func (s *Store) CacheDB() *sql.DB { return s.cacheDB }

func (s *Store) Close() error {
	var err1, err2 error
	if s.cacheDB != nil {
		err1 = s.cacheDB.Close()
	}
	if s.db != nil {
		err2 = s.db.Close()
	}
	if err2 != nil {
		return err2
	}
	return err1
}

// migrate creates and upgrades the schema. Any schema change here must bump SchemaVersion
// (schema_version.go); TestSchemaFingerprint enforces it.
func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS hosts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '默认分组',
	host TEXT NOT NULL,
	port INTEGER NOT NULL DEFAULT 22,
	username TEXT NOT NULL,
	auth_type TEXT NOT NULL DEFAULT 'password',
	password_enc TEXT NOT NULL DEFAULT '',
	key_path TEXT NOT NULL DEFAULT '',
	key_content_enc TEXT NOT NULL DEFAULT '',
	sudo_password_enc TEXT NOT NULL DEFAULT '',
	use_ssh_pass_for_sudo INTEGER NOT NULL DEFAULT 1,
	jump_host_id TEXT NOT NULL DEFAULT '',
	host_key_fp TEXT NOT NULL DEFAULT '',
	os_info TEXT NOT NULL DEFAULT '',
	os_family TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT 'amd64',
	last_boot_time TEXT NOT NULL DEFAULT '',
	previous_boot_time TEXT NOT NULL DEFAULT '',
	rebooted_recently INTEGER NOT NULL DEFAULT 0,
	uptime_text TEXT NOT NULL DEFAULT '',
	cpu_usage REAL NOT NULL DEFAULT 0,
	mem_usage REAL NOT NULL DEFAULT 0,
	disk_usage REAL NOT NULL DEFAULT 0,
	installed_tools_json TEXT NOT NULL DEFAULT '{}',
	components_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'unknown',
	last_error TEXT NOT NULL DEFAULT '',
	last_checked_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	version TEXT NOT NULL,
	arch TEXT NOT NULL DEFAULT 'any',
	source_type TEXT NOT NULL DEFAULT 'build',
	file_path TEXT NOT NULL,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	git_commit TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS deployments (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	instance_name TEXT NOT NULL DEFAULT '',
	remote_dir TEXT NOT NULL,
	process_mode TEXT NOT NULL DEFAULT 'systemd',
	service_name TEXT NOT NULL DEFAULT '',
	exec_start TEXT NOT NULL DEFAULT '',
	run_user TEXT NOT NULL DEFAULT '',
	auto_start INTEGER NOT NULL DEFAULT 1,
	env_vars_json TEXT NOT NULL DEFAULT '[]',
	config_files_json TEXT NOT NULL DEFAULT '[]',
	shared_dirs_json TEXT NOT NULL DEFAULT '[]',
	shared_paths_json TEXT NOT NULL DEFAULT '[]',
	docker_config_json TEXT NOT NULL DEFAULT '{}',
	legacy_check_cmd TEXT NOT NULL DEFAULT '',
	legacy_start_cmd TEXT NOT NULL DEFAULT '',
	legacy_stop_cmd TEXT NOT NULL DEFAULT '',
	legacy_log_path TEXT NOT NULL DEFAULT '',
	health_check_type TEXT NOT NULL DEFAULT 'none',
	health_check_target TEXT NOT NULL DEFAULT '',
	health_check_timeout INTEGER NOT NULL DEFAULT 15,
	caddy_enabled INTEGER NOT NULL DEFAULT 0,
	caddy_config_json TEXT NOT NULL DEFAULT '{}',
	local_service_id TEXT NOT NULL DEFAULT '',
	current_release TEXT NOT NULL DEFAULT '',
	runtime_status TEXT NOT NULL DEFAULT 'unknown',
	last_status_msg TEXT NOT NULL DEFAULT '',
	last_deployed_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS releases (
	id TEXT PRIMARY KEY,
	deployment_id TEXT NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
	artifact_id TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL,
	action TEXT NOT NULL DEFAULT 'deploy',
	status TEXT NOT NULL DEFAULT 'running',
	log_output TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	finished_at DATETIME
);

CREATE TABLE IF NOT EXISTS init_scripts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'custom',
	script TEXT NOT NULL,
	platforms TEXT NOT NULL DEFAULT '',
	pinned_to_host_menu INTEGER NOT NULL DEFAULT 0,
	exec_mode TEXT NOT NULL DEFAULT 'task',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value_enc TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// Incremental column migrations for existing databases
	alterStmts := []struct {
		table  string
		column string
		def    string
	}{
		{"hosts", "jump_host_id", "TEXT NOT NULL DEFAULT ''"},
		{"hosts", "host_key_fp", "TEXT NOT NULL DEFAULT ''"},
		{"hosts", "via_proxy", "INTEGER NOT NULL DEFAULT 0"},
		{"hosts", "os_family", "TEXT NOT NULL DEFAULT ''"},
		{"hosts", "tailscale_ips", "TEXT NOT NULL DEFAULT ''"},
		{"hosts", "components_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"init_scripts", "platforms", "TEXT NOT NULL DEFAULT ''"},
		{"init_scripts", "pinned_to_host_menu", "INTEGER NOT NULL DEFAULT 0"},
		{"init_scripts", "exec_mode", "TEXT NOT NULL DEFAULT 'task'"},
		{"init_scripts", "sort_order", "INTEGER NOT NULL DEFAULT 0"},
		{"deployments", "instance_name", "TEXT NOT NULL DEFAULT ''"},
		{"deployments", "shared_dirs_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"deployments", "shared_paths_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"deployments", "docker_config_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"deployments", "local_service_id", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, a := range alterStmts {
		if err := s.ensureColumn(a.table, a.column, a.def); err != nil {
			return err
		}
	}

	if err := s.migrateProjectsToV27(); err != nil {
		return err
	}

	// Migrate legacy UNIQUE(project_id, host_id) and hard hosts(id) FK off deployments so one service
	// can run multiple instances on the same host and deploy directly to __local__ without a hosts row.
	if err := s.migrateDropDeploymentUnique(); err != nil {
		return err
	}
	// Transparently encrypt any legacy plaintext env_vars / config_files / caddy_config rows at rest
	if err := s.migrateEncryptSensitiveColumns(); err != nil {
		return err
	}
	if err := s.migrateConnectors(); err != nil {
		return err
	}
	if err := s.migrateLocalServices(); err != nil {
		return err
	}
	if err := s.ensureColumn("local_services", "project_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.migrateActivity(); err != nil {
		return err
	}
	if err := s.migrateNotesToV26(); err != nil {
		return err
	}
	if err := s.migrateScheduleTablesToV25(); err != nil {
		return err
	}
	if err := s.migrateSchedule(); err != nil {
		return err
	}
	if err := s.migratePlanner(); err != nil {
		return err
	}
	if err := s.migrateRSS(); err != nil {
		return err
	}
	if err := s.migrateRSSPush(); err != nil {
		return err
	}
	if err := s.migrateReading(); err != nil {
		return err
	}
	if err := s.migrateAPITokens(); err != nil {
		return err
	}
	if err := s.migrateFrp(); err != nil {
		return err
	}
	if err := s.migrateMarket(); err != nil {
		return err
	}
	if err := s.migratePlugins(); err != nil {
		return err
	}
	if err := s.migrateDynamicConnectors(); err != nil {
		return err
	}
	if err := s.migrateSync(); err != nil {
		return err
	}
	if err := s.migrateSSHKeys(); err != nil {
		return err
	}
	if err := s.migrateGitAccounts(); err != nil {
		return err
	}
	if err := s.migrateWarnings(); err != nil {
		return err
	}
	if err := s.migrateCollect(); err != nil {
		return err
	}
	if err := s.migrateAssets(); err != nil {
		return err
	}
	if err := s.migrateHot(); err != nil {
		return err
	}
	if err := s.migratePractice(); err != nil {
		return err
	}
	if err := s.migrateCodelab(); err != nil {
		return err
	}
	if err := s.migrateIdempotency(); err != nil {
		return err
	}
	if err := s.migratePush(); err != nil {
		return err
	}
	if err := s.migrateDevtools(); err != nil {
		return err
	}
	if err := s.migrateBooks(); err != nil {
		return err
	}
	if err := s.migrateGitHub(); err != nil {
		return err
	}
	return s.migrateLegacyHostActionsPrefs()
}

const encPrefix = "enc:v1:"

// migrateLegacyHostActionsPrefs rewrites the machine quick-action preferences a pre-module build
// stored as "enc:v1:" + ciphertext into the kernel sealed-setting format (the bare ciphertext in
// value_enc), so deploy reads them through the kernel alone. Same cipher, same plaintext: nothing
// to sync, and older builds still read the value.
func (s *Store) migrateLegacyHostActionsPrefs() error {
	_, err := s.db.Exec(`UPDATE app_settings SET value_enc = substr(value_enc, ?) WHERE key = ? AND value_enc LIKE ?`,
		len(encPrefix)+1, deploystore.HostActionsPrefsKey, encPrefix+"%")
	return err
}

func (s *Store) marshalEncryptedJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return "", err
	}
	return encPrefix + enc, nil
}

func (s *Store) unmarshalProtectedJSON(stored string, dest any) {
	_ = s.unmarshalProtectedJSONChecked(stored, dest)
}

func (s *Store) unmarshalProtectedJSONChecked(stored string, dest any) bool {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return true
	}
	if strings.HasPrefix(stored, encPrefix) {
		plain, err := s.cipher.Decrypt(strings.TrimPrefix(stored, encPrefix))
		if err != nil || plain == "" {
			return false
		}
		return json.Unmarshal([]byte(plain), dest) == nil
	}
	return json.Unmarshal([]byte(stored), dest) == nil
}

// normalizeEncryptedJSON repairs or upgrades a JSON column value to canonical single-layer
// "enc:v1:<ciphertext>". It handles:
//   - legacy plaintext JSON -> encrypts once with "enc:v1:"
//   - legacy "enc:<ct>" written by modules/projects before it aligned on "enc:v1:" -> upgrades to "enc:v1:<ct>"
//   - double-encrypted "enc:v1:<ct2>" wrapping "enc:<ct1>" (caused when a previous startup ran
//     migrateEncryptSensitiveColumns over a legacy "enc:<ct1>" row) -> unwraps and re-encrypts once with "enc:v1:"
func (s *Store) normalizeEncryptedJSON(stored string) (string, bool) {
	cur := strings.TrimSpace(stored)
	if cur == "" || s.cipher == nil {
		return stored, false
	}
	const legacyPrefix = "enc:"

	if strings.HasPrefix(cur, encPrefix) {
		plain, err := s.cipher.Decrypt(strings.TrimPrefix(cur, encPrefix))
		if err != nil {
			return stored, false
		}
		trimmed := strings.TrimSpace(plain)
		if !strings.HasPrefix(trimmed, legacyPrefix) {
			return stored, false
		}
		cur = trimmed
		for i := 0; i < 4; i++ {
			var ct string
			switch {
			case strings.HasPrefix(cur, encPrefix):
				ct = strings.TrimPrefix(cur, encPrefix)
			case strings.HasPrefix(cur, legacyPrefix):
				ct = strings.TrimPrefix(cur, legacyPrefix)
			default:
				if enc, err := s.cipher.Encrypt(cur); err == nil {
					return encPrefix + enc, true
				}
				return stored, false
			}
			dec, err := s.cipher.Decrypt(ct)
			if err != nil {
				return stored, false
			}
			cur = strings.TrimSpace(dec)
		}
		if enc, err := s.cipher.Encrypt(cur); err == nil {
			return encPrefix + enc, true
		}
		return stored, false
	}

	if strings.HasPrefix(cur, legacyPrefix) {
		inner := strings.TrimPrefix(cur, legacyPrefix)
		plain, err := s.cipher.Decrypt(inner)
		if err != nil {
			return stored, false
		}
		trimmed := strings.TrimSpace(plain)
		if strings.HasPrefix(trimmed, legacyPrefix) {
			if fixed, ok := s.normalizeEncryptedJSON(encPrefix + inner); ok {
				return fixed, true
			}
		}
		return encPrefix + inner, true
	}

	if enc, err := s.cipher.Encrypt(cur); err == nil {
		return encPrefix + enc, true
	}
	return stored, false
}

func (s *Store) migrateEncryptSensitiveColumns() error {
	if s.cipher == nil {
		return nil
	}
	// Upgrade & repair projects_items.default_env_vars_json and scripts_json
	pRows, err := s.db.Query(`SELECT id, default_env_vars_json, scripts_json FROM projects_items`)
	if err != nil {
		return err
	}
	type pItem struct{ id, env, scripts string }
	var pUpdates []pItem
	for pRows.Next() {
		var id, env, scripts string
		if pRows.Scan(&id, &env, &scripts) != nil {
			continue
		}
		nextEnv, envChanged := s.normalizeEncryptedJSON(env)
		nextScripts, scriptsChanged := s.normalizeEncryptedJSON(scripts)
		if envChanged || scriptsChanged {
			pUpdates = append(pUpdates, pItem{id: id, env: nextEnv, scripts: nextScripts})
		}
	}
	_ = pRows.Close()
	for _, u := range pUpdates {
		_, _ = s.db.Exec(`UPDATE projects_items SET default_env_vars_json=?, scripts_json=? WHERE id=?`, u.env, u.scripts, u.id)
	}

	// Upgrade deployments.env_vars_json, config_files_json, caddy_config_json
	dRows, err := s.db.Query(`SELECT id, env_vars_json, config_files_json, caddy_config_json FROM deployments`)
	if err != nil {
		return err
	}
	type dItem struct{ id, env, cfg, caddy string }
	var dUpdates []dItem
	for dRows.Next() {
		var id, env, cfg, cad string
		if dRows.Scan(&id, &env, &cfg, &cad) != nil {
			continue
		}
		nextEnv, c1 := s.normalizeEncryptedJSON(env)
		nextCfg, c2 := s.normalizeEncryptedJSON(cfg)
		nextCad, c3 := s.normalizeEncryptedJSON(cad)
		if c1 || c2 || c3 {
			dUpdates = append(dUpdates, dItem{id: id, env: nextEnv, cfg: nextCfg, caddy: nextCad})
		}
	}
	_ = dRows.Close()
	for _, u := range dUpdates {
		_, _ = s.db.Exec(`UPDATE deployments SET env_vars_json=?, config_files_json=?, caddy_config_json=? WHERE id=?`, u.env, u.cfg, u.caddy, u.id)
	}
	return nil
}

func (s *Store) ensureColumn(table, column, def string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def))
	return err
}

func (s *Store) migrateDropDeploymentUnique() error {
	var tableSQL string
	err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='deployments'`).Scan(&tableSQL)
	if err != nil || (!strings.Contains(tableSQL, "UNIQUE(project_id, host_id)") && !strings.Contains(tableSQL, "REFERENCES hosts(id)")) {
		return nil
	}

	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = s.db.Exec(`PRAGMA foreign_keys = ON`) }()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(`
CREATE TABLE deployments_new (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	instance_name TEXT NOT NULL DEFAULT '',
	remote_dir TEXT NOT NULL,
	process_mode TEXT NOT NULL DEFAULT 'systemd',
	service_name TEXT NOT NULL DEFAULT '',
	exec_start TEXT NOT NULL DEFAULT '',
	run_user TEXT NOT NULL DEFAULT '',
	auto_start INTEGER NOT NULL DEFAULT 1,
	env_vars_json TEXT NOT NULL DEFAULT '[]',
	config_files_json TEXT NOT NULL DEFAULT '[]',
	shared_dirs_json TEXT NOT NULL DEFAULT '[]',
	shared_paths_json TEXT NOT NULL DEFAULT '[]',
	docker_config_json TEXT NOT NULL DEFAULT '{}',
	legacy_check_cmd TEXT NOT NULL DEFAULT '',
	legacy_start_cmd TEXT NOT NULL DEFAULT '',
	legacy_stop_cmd TEXT NOT NULL DEFAULT '',
	legacy_log_path TEXT NOT NULL DEFAULT '',
	health_check_type TEXT NOT NULL DEFAULT 'none',
	health_check_target TEXT NOT NULL DEFAULT '',
	health_check_timeout INTEGER NOT NULL DEFAULT 15,
	caddy_enabled INTEGER NOT NULL DEFAULT 0,
	caddy_config_json TEXT NOT NULL DEFAULT '{}',
	local_service_id TEXT NOT NULL DEFAULT '',
	current_release TEXT NOT NULL DEFAULT '',
	runtime_status TEXT NOT NULL DEFAULT 'unknown',
	last_status_msg TEXT NOT NULL DEFAULT '',
	last_deployed_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
INSERT INTO deployments_new (
	id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
	run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, local_service_id, current_release, runtime_status, last_status_msg,
	last_deployed_at, created_at, updated_at
)
SELECT
	id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
	run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, local_service_id, current_release, runtime_status, last_status_msg,
	last_deployed_at, created_at, updated_at
FROM deployments;
DROP TABLE deployments;
ALTER TABLE deployments_new RENAME TO deployments;
`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type scanner interface {
	Scan(dest ...any) error
}

type cloudflareStoredPayload struct {
	APIToken        string `json:"api_token"`
	DefaultZoneID   string `json:"default_zone_id"`
	DefaultZoneName string `json:"default_zone_name"`
	DefaultProxied  bool   `json:"default_proxied"`
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "••••••" + s[len(s)-4:]
}

func (s *Store) GetCloudflareConfig() (*hostmodel.CloudflareConfig, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key='cloudflare'`).Scan(&enc)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &hostmodel.CloudflareConfig{}, nil
		}
		return nil, err
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		return nil, err
	}
	var payload cloudflareStoredPayload
	if plain != "" {
		_ = json.Unmarshal([]byte(plain), &payload)
	}
	return &hostmodel.CloudflareConfig{
		Configured:      strings.TrimSpace(payload.APIToken) != "",
		TokenMasked:     maskSecret(payload.APIToken),
		DefaultZoneID:   payload.DefaultZoneID,
		DefaultZoneName: payload.DefaultZoneName,
		DefaultProxied:  payload.DefaultProxied,
		APIToken:        payload.APIToken,
	}, nil
}

// HasAppSetting reports whether a row for key has been persisted in app_settings.
func (s *Store) HasAppSetting(key string) bool {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE key=?`, key).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func (s *Store) SaveCloudflareConfig(in hostmodel.CloudflareConfigInput) (*hostmodel.CloudflareConfig, error) {
	existing, err := s.GetCloudflareConfig()
	if err != nil {
		return nil, err
	}
	token := existing.APIToken
	if in.ClearToken {
		token = ""
	} else if strings.TrimSpace(in.APIToken) != "" {
		token = strings.TrimSpace(in.APIToken)
	}

	payload := cloudflareStoredPayload{
		APIToken:        token,
		DefaultZoneID:   strings.TrimSpace(in.DefaultZoneID),
		DefaultZoneName: strings.TrimSpace(in.DefaultZoneName),
		DefaultProxied:  in.DefaultProxied,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at)
		VALUES ('cloudflare', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, enc, now)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "cloudflare", false)
	return s.GetCloudflareConfig()
}

// SyncSaveCloudflareConfig writes Cloudflare DNS config from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local API token is preserved untouched.
func (s *Store) SyncSaveCloudflareConfig(in hostmodel.CloudflareConfig, includeSecrets bool) error {
	existing, _ := s.GetCloudflareConfig()
	token := ""
	if includeSecrets {
		token = strings.TrimSpace(in.APIToken)
	} else if existing != nil {
		token = existing.APIToken
	}
	payload := cloudflareStoredPayload{
		APIToken:        token,
		DefaultZoneID:   strings.TrimSpace(in.DefaultZoneID),
		DefaultZoneName: strings.TrimSpace(in.DefaultZoneName),
		DefaultProxied:  in.DefaultProxied,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at)
		VALUES ('cloudflare', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, enc, time.Now().UTC())
	return err
}

// ---------- Panel Security & Background Auto-Inspect Settings ----------

type panelStoredPayload struct {
	PasswordHash       string `json:"password_hash"`
	SessionSecret      string `json:"session_secret"`
	AutoInspectMinutes int    `json:"auto_inspect_minutes"`
	// RepoRefreshMinutes: 0 = unset (DefaultRepoRefreshMinutes), negative = disabled.
	RepoRefreshMinutes int `json:"repo_refresh_minutes,omitempty"`
}

// DefaultRepoRefreshMinutes is the 项目 module's repository status check interval when unset.
const DefaultRepoRefreshMinutes = 5

func (s *Store) getPanelPayload() (panelStoredPayload, error) {
	s.panelMu.Lock()
	defer s.panelMu.Unlock()
	if s.panelCache != nil {
		return *s.panelCache, nil
	}
	p, err := s.loadPanelPayload()
	if err != nil {
		return panelStoredPayload{}, err
	}
	s.panelCache = &p
	return p, nil
}

func (s *Store) loadPanelPayload() (panelStoredPayload, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key='panel'`).Scan(&enc)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return panelStoredPayload{}, nil
		}
		return panelStoredPayload{}, err
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		return panelStoredPayload{}, err
	}
	var p panelStoredPayload
	if plain != "" {
		if err := json.Unmarshal([]byte(plain), &p); err != nil {
			return panelStoredPayload{}, fmt.Errorf("解析面板设置失败: %w", err)
		}
	}
	return p, nil
}

func (s *Store) savePanelPayload(p panelStoredPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		INSERT INTO app_settings (key, value_enc, updated_at)
		VALUES ('panel', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at
	`, enc, now)
	if err != nil {
		return err
	}
	s.panelMu.Lock()
	s.panelCache = &p
	s.panelMu.Unlock()
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RotatePanelSession replaces the session secret, invalidating every issued session cookie.
func (s *Store) RotatePanelSession() error {
	p, err := s.getPanelPayload()
	if err != nil {
		return err
	}
	secret, err := randomHex(24)
	if err != nil {
		return err
	}
	p.SessionSecret = secret
	return s.savePanelPayload(p)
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

func (s *Store) GetPanelSettings(envTokenEnabled bool) (*PanelSettings, error) {
	p, err := s.getPanelPayload()
	if err != nil {
		return nil, err
	}
	return &PanelSettings{
		PasswordEnabled:    p.PasswordHash != "",
		EnvTokenEnabled:    envTokenEnabled,
		AutoInspectMinutes: p.AutoInspectMinutes,
		RepoRefreshMinutes: effectiveRepoRefresh(p.RepoRefreshMinutes),
	}, nil
}

func effectiveRepoRefresh(stored int) int {
	switch {
	case stored < 0:
		return 0
	case stored == 0:
		return DefaultRepoRefreshMinutes
	default:
		return stored
	}
}

func (s *Store) SavePanelSettings(in PanelSettingsInput, envTokenEnabled bool) (*PanelSettings, error) {
	p, err := s.getPanelPayload()
	if err != nil {
		return nil, err
	}
	if in.ClearPassword {
		p.PasswordHash = ""
		p.SessionSecret = ""
	} else if strings.TrimSpace(in.NewPassword) != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(strings.TrimSpace(in.NewPassword)), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		secret, err := randomHex(24)
		if err != nil {
			return nil, err
		}
		p.PasswordHash = string(hash)
		p.SessionSecret = secret
	}
	if in.AutoInspectMinutes != nil {
		mins := *in.AutoInspectMinutes
		if mins < 0 {
			mins = 0
		}
		if mins > 1440 {
			mins = 1440
		}
		p.AutoInspectMinutes = mins
	}
	if in.RepoRefreshMinutes != nil {
		mins := *in.RepoRefreshMinutes
		switch {
		case mins <= 0:
			p.RepoRefreshMinutes = -1
		case mins > 1440:
			p.RepoRefreshMinutes = 1440
		default:
			p.RepoRefreshMinutes = mins
		}
	}

	if err := s.savePanelPayload(p); err != nil {
		return nil, err
	}
	return s.GetPanelSettings(envTokenEnabled)
}

func (s *Store) VerifyPanelPassword(password string) bool {
	p, err := s.getPanelPayload()
	if err != nil || p.PasswordHash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(p.PasswordHash), []byte(password)) == nil
}

func (s *Store) PanelSessionToken(envToken string) string {
	p, _ := s.getPanelPayload()
	if envToken == "" && p.PasswordHash == "" {
		return ""
	}
	h := sha256.Sum256([]byte("dashbord-session:" + envToken + ":" + p.PasswordHash + ":" + p.SessionSecret))
	return hex.EncodeToString(h[:])
}

func (s *Store) VerifySessionOrBearer(candidate, envToken string) bool {
	if candidate == "" {
		return false
	}
	if envToken != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(envToken)) == 1 {
		return true
	}
	expectedSession := s.PanelSessionToken(envToken)
	if expectedSession != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(expectedSession)) == 1 {
		return true
	}
	return false
}

// ---------- Helpers ----------

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func normalizeSlug(slug, fallback string) string {
	raw := strings.TrimSpace(slug)
	if raw == "" {
		raw = strings.TrimSpace(fallback)
	}
	raw = strings.ToLower(raw)
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "app-" + uuid.NewString()[:8]
	}
	return res
}
