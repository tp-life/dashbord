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

	"dashbord/internal/crypto"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db          *sql.DB
	cacheDB     *sql.DB
	dbPath      string
	cacheDBPath string
	cipher      *crypto.Cipher

	// panelMu guards panelCache, the decrypted panel settings row. It is read on every API request
	// for auth, so caching it avoids a SQLite query plus AES decryption each time.
	panelMu    sync.Mutex
	panelCache *panelStoredPayload

	syncHookMu sync.Mutex
	syncHook   func(module string)
	syncHLCFn  func() string
}

func Open(dbPath string, cipher *crypto.Cipher) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=secure_delete(1)", dbPath)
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

	s := &Store{db: db, cacheDB: cacheDB, dbPath: dbPath, cacheDBPath: cachePath, cipher: cipher}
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
	if err := s.seedBuiltinInitScripts(); err != nil {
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

func (s *Store) DBPath() string      { return s.dbPath }
func (s *Store) CacheDBPath() string { return s.cacheDBPath }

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

CREATE TABLE IF NOT EXISTS projects (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	service_type TEXT NOT NULL DEFAULT 'binary',
	description TEXT NOT NULL DEFAULT '',
	local_dir TEXT NOT NULL DEFAULT '',
	build_command TEXT NOT NULL DEFAULT '',
	artifact_mappings_json TEXT NOT NULL DEFAULT '[]',
	ignore_patterns_json TEXT NOT NULL DEFAULT '[]',
	shared_paths_json TEXT NOT NULL DEFAULT '[]',
	default_remote_dir TEXT NOT NULL DEFAULT '',
	default_exec_start TEXT NOT NULL DEFAULT '',
	post_extract_cmd TEXT NOT NULL DEFAULT '',
	keep_releases INTEGER NOT NULL DEFAULT 5,
	default_env_vars_json TEXT NOT NULL DEFAULT '[]',
	default_docker_config_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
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
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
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
		{"projects", "shared_paths_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"projects", "default_env_vars_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"projects", "default_docker_config_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"deployments", "instance_name", "TEXT NOT NULL DEFAULT ''"},
		{"deployments", "shared_dirs_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"deployments", "shared_paths_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"deployments", "docker_config_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"deployments", "local_service_id", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "kind", "TEXT NOT NULL DEFAULT 'deploy'"},
		{"projects", "repo_remote", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "github_repo", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "default_branch", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "tags_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"projects", "note_id", "TEXT NOT NULL DEFAULT ''"},
		{"projects", "archived", "INTEGER NOT NULL DEFAULT 0"},
		{"projects", "git_cache_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"projects", "scripts_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"projects", "pinned", "INTEGER NOT NULL DEFAULT 0"},
		{"projects", "links_json", "TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, a := range alterStmts {
		if err := s.ensureColumn(a.table, a.column, a.def); err != nil {
			return err
		}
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
	if err := s.migrateNotes(); err != nil {
		return err
	}
	if err := s.migrateProjectPlan(); err != nil {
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
	return nil
}

const encPrefix = "enc:v1:"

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

func (s *Store) migrateEncryptSensitiveColumns() error {
	// Upgrade projects.default_env_vars_json
	pRows, err := s.db.Query(`SELECT id, default_env_vars_json FROM projects`)
	if err != nil {
		return err
	}
	type pItem struct{ id, env string }
	var pUpdates []pItem
	for pRows.Next() {
		var id, env string
		if pRows.Scan(&id, &env) == nil && env != "" && !strings.HasPrefix(env, encPrefix) {
			if enc, err := s.cipher.Encrypt(env); err == nil {
				pUpdates = append(pUpdates, pItem{id: id, env: encPrefix + enc})
			}
		}
	}
	_ = pRows.Close()
	for _, u := range pUpdates {
		_, _ = s.db.Exec(`UPDATE projects SET default_env_vars_json=? WHERE id=?`, u.env, u.id)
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
		changed := false
		if env != "" && !strings.HasPrefix(env, encPrefix) {
			if e, err := s.cipher.Encrypt(env); err == nil {
				env = encPrefix + e
				changed = true
			}
		}
		if cfg != "" && !strings.HasPrefix(cfg, encPrefix) {
			if e, err := s.cipher.Encrypt(cfg); err == nil {
				cfg = encPrefix + e
				changed = true
			}
		}
		if cad != "" && !strings.HasPrefix(cad, encPrefix) {
			if e, err := s.cipher.Encrypt(cad); err == nil {
				cad = encPrefix + e
				changed = true
			}
		}
		if changed {
			dUpdates = append(dUpdates, dItem{id: id, env: env, cfg: cfg, caddy: cad})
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
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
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

func (s *Store) seedBuiltinInitScripts() error {
	now := time.Now().UTC()
	builtins := []InitScript{
		{
			ID:          "builtin-base-tools",
			Platforms:   OSDebian,
			Name:        "基础运维工具与时区初始化",
			Description: "Ubuntu / Debian：安装 curl、git、tar、zstd、rsync、jq、ca-certificates，并将系统时区设为 Asia/Shanghai",
			Category:    "builtin",
			Script: `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y curl wget git tar unzip zstd rsync jq ca-certificates gnupg lsb-release
timedatectl set-timezone Asia/Shanghai || true
echo ">>> 基础工具与时区初始化完成"
`,
		},
		{
			ID:          "builtin-caddy",
			Platforms:   OSDebian,
			Name:        "安装 Caddy 并启用 conf.d 模块化目录",
			Description: "在 Ubuntu/Debian 安装官方 Caddy，设为开机自启，并配置 /etc/caddy/conf.d/*.caddy 模块化引入",
			Category:    "builtin",
			Script: `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl gnupg
if [ ! -f /usr/share/keyrings/caddy-stable-archive-keyring.gpg ]; then
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
fi
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list
apt-get update -y
apt-get install -y caddy
mkdir -p /etc/caddy/conf.d
if ! grep -q "import /etc/caddy/conf.d/\*.caddy" /etc/caddy/Caddyfile 2>/dev/null; then
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile
fi
systemctl daemon-reload
systemctl enable --now caddy
caddy version
echo ">>> Caddy 安装并启用模块化 conf.d 完成"
`,
		},
		{
			ID:          "builtin-nodejs",
			Platforms:   OSDebian,
			Name:        "安装 Node.js 22 LTS + pnpm",
			Description: "Ubuntu / Debian：通过 NodeSource 安装 Node.js 22.x LTS，并全局启用 pnpm",
			Category:    "builtin",
			Script: `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y curl ca-certificates gnupg
curl -fsSL https://deb.nodesource.com/setup_22.x | bash -
apt-get install -y nodejs
npm install -g pnpm
node -v
pnpm -v
echo ">>> Node.js 22 LTS + pnpm 安装完成"
`,
		},
		{
			ID:          "builtin-python-uv",
			Platforms:   OSDebian,
			Name:        "安装 Python3 + venv + uv",
			Description: "Ubuntu / Debian：安装 python3、python3-venv、python3-pip 以及极速包管理器 uv（/usr/local/bin/uv）",
			Category:    "builtin",
			Script: `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y python3 python3-venv python3-pip curl
if ! command -v uv >/dev/null 2>&1; then
  curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR="/usr/local/bin" sh
fi
python3 --version
uv --version
echo ">>> Python3 + uv 安装完成"
`,
		},
		{
			ID:          "builtin-docker",
			Platforms:   OSDebian,
			Name:        "安装 Docker Engine + Compose（含国内镜像源）",
			Description: "Ubuntu / Debian：安装 Docker 与 docker compose 插件，设为开机自启，并配置日志轮转",
			Category:    "builtin",
			Script: `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -y
apt-get install -y ca-certificates curl gnupg
if ! command -v docker >/dev/null 2>&1; then
  curl -fsSL https://get.docker.com | sh
fi
mkdir -p /etc/docker
if [ ! -f /etc/docker/daemon.json ]; then
  cat <<'EOF' > /etc/docker/daemon.json
{
  "log-driver": "json-file",
  "log-opts": {
    "max-size": "50m",
    "max-file": "3"
  }
}
EOF
fi
systemctl daemon-reload
systemctl enable --now docker
docker --version
docker compose version
echo ">>> Docker 安装并启用完成"
`,
		},
	}

	builtins = append(builtins, darwinBuiltinInitScripts()...)

	for _, sc := range builtins {
		_, err := s.db.Exec(`
			INSERT OR IGNORE INTO init_scripts (id, name, description, category, script, platforms, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, sc.ID, sc.Name, sc.Description, sc.Category, sc.Script, sc.Platforms, now, now)
		if err != nil {
			return err
		}
		// Builtins seeded before multi-OS support have no platform tag; tag them without touching user edits.
		if _, err := s.db.Exec(`UPDATE init_scripts SET platforms=? WHERE id=? AND category='builtin' AND platforms=''`,
			sc.Platforms, sc.ID); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Hosts ----------

func (s *Store) validateJumpHost(hostID, jumpHostID string) error {
	jumpHostID = strings.TrimSpace(jumpHostID)
	if jumpHostID == "" {
		return nil
	}
	if hostID != "" && jumpHostID == hostID {
		return errors.New("跳板机不能选择机器自身")
	}
	visited := map[string]bool{}
	if hostID != "" {
		visited[hostID] = true
	}
	curr := jumpHostID
	for depth := 0; curr != ""; depth++ {
		if depth >= 5 {
			return errors.New("跳板机链路不能超过 5 级")
		}
		if visited[curr] {
			return errors.New("跳板机配置存在循环依赖，请检查链路")
		}
		visited[curr] = true
		var nextJump string
		err := s.db.QueryRow(`SELECT jump_host_id FROM hosts WHERE id=?`, curr).Scan(&nextJump)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("所选跳板机不存在")
			}
			return err
		}
		curr = strings.TrimSpace(nextJump)
	}
	return nil
}

func (s *Store) CreateHost(in HostInput) (*Host, error) {
	now := time.Now().UTC()
	id := uuid.NewString()
	if in.Port <= 0 {
		in.Port = 22
	}
	if strings.TrimSpace(in.GroupName) == "" {
		in.GroupName = "默认分组"
	}
	if in.AuthType == "" {
		in.AuthType = "password"
	}
	jumpHostID := strings.TrimSpace(in.JumpHostID)
	if err := s.validateJumpHost(id, jumpHostID); err != nil {
		return nil, err
	}

	passEnc, err := s.cipher.Encrypt(in.Password)
	if err != nil {
		return nil, err
	}
	keyEnc, err := s.cipher.Encrypt(in.KeyContent)
	if err != nil {
		return nil, err
	}
	sudoEnc, err := s.cipher.Encrypt(in.SudoPassword)
	if err != nil {
		return nil, err
	}

	_, err = s.db.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), now, now)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.LocalKeyPath) != "" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.RecordSyncChange(SyncModHosts, "host", id, false)
	return s.GetHost(id)
}

func (s *Store) UpdateHost(id string, in HostInput) (*Host, error) {
	if IsLocalHostID(id) {
		return nil, errors.New("本机为内置部署目标，不可修改")
	}
	existing, err := s.GetHost(id)
	if err != nil {
		return nil, err
	}
	if in.Port <= 0 {
		in.Port = 22
	}
	if strings.TrimSpace(in.GroupName) == "" {
		in.GroupName = "默认分组"
	}
	jumpHostID := strings.TrimSpace(in.JumpHostID)
	if err := s.validateJumpHost(id, jumpHostID); err != nil {
		return nil, err
	}

	// Keep existing secrets if incoming fields are blank
	password := existing.Password
	if in.Password != "" {
		password = in.Password
	} else if in.ClearPassword {
		password = ""
	}
	keyContent := existing.KeyContent
	if in.KeyContent != "" {
		keyContent = in.KeyContent
	}
	sudoPassword := existing.SudoPassword
	if in.SudoPassword != "" {
		sudoPassword = in.SudoPassword
	} else if in.ClearSudoPassword {
		sudoPassword = ""
	}

	passEnc, err := s.cipher.Encrypt(password)
	if err != nil {
		return nil, err
	}
	keyEnc, err := s.cipher.Encrypt(keyContent)
	if err != nil {
		return nil, err
	}
	sudoEnc, err := s.cipher.Encrypt(sudoPassword)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	hostKeyFP := existing.HostKeyFP
	if strings.TrimSpace(in.Host) != existing.Host || in.Port != existing.Port {
		hostKeyFP = ""
	}
	_, err = s.db.Exec(`
		UPDATE hosts SET
			name=?, group_name=?, host=?, port=?, username=?, auth_type=?,
			password_enc=?, key_path=?, ssh_key_id=?, key_content_enc=?, sudo_password_enc=?, use_ssh_pass_for_sudo=?,
			jump_host_id=?, via_proxy=?, host_key_fp=?, updated_at=?
		WHERE id=?
	`, strings.TrimSpace(in.Name), strings.TrimSpace(in.GroupName), strings.TrimSpace(in.Host),
		in.Port, strings.TrimSpace(in.Username), in.AuthType,
		passEnc, strings.TrimSpace(in.KeyPath), strings.TrimSpace(in.SSHKeyID), keyEnc, sudoEnc, boolToInt(in.UseSSHPassForSudo),
		jumpHostID, boolToInt(in.ViaProxy), hostKeyFP, now, id)
	if err != nil {
		return nil, err
	}
	if in.AuthType == "key_file" {
		_ = s.SetHostLocalKeyPath(id, in.LocalKeyPath)
	}
	s.RecordSyncChange(SyncModHosts, "host", id, false)
	return s.GetHost(id)
}

func (s *Store) UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools InstalledTools, status, lastErr string) (*Host, error) {
	existing, err := s.GetHost(id)
	if err != nil {
		return nil, err
	}
	prevBoot := existing.PreviousBootTime
	rebooted := existing.RebootedRecently
	if bootTime != "" {
		if existing.LastBootTime != "" && existing.LastBootTime != bootTime {
			prevBoot = existing.LastBootTime
			rebooted = true
		} else if existing.LastBootTime == "" {
			prevBoot = bootTime
		}
	}

	toolsJSON, _ := json.Marshal(tools)
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		UPDATE hosts SET
			os_info=?, arch=?, last_boot_time=?, previous_boot_time=?, rebooted_recently=?, uptime_text=?,
			cpu_usage=?, mem_usage=?, disk_usage=?, installed_tools_json=?, status=?, last_error=?,
			last_checked_at=?, updated_at=?
		WHERE id=?
	`, osInfo, arch, bootTime, prevBoot, boolToInt(rebooted), uptimeText,
		cpu, mem, disk, string(toolsJSON), status, lastErr, now, now, id)
	if err != nil {
		return nil, err
	}
	return s.GetHost(id)
}

// SetHostOSFamily records the OS family detected by the last successful probe (see Host.OSFamily).
func (s *Store) SetHostOSFamily(id, family string) error {
	_, err := s.db.Exec(`UPDATE hosts SET os_family=? WHERE id=?`, strings.TrimSpace(family), id)
	return err
}

// SetHostTailscaleIPs records the host's own Tailscale addresses (from a probe or a tailnet join);
// they link the host to its Tailscale node even when it is managed through another address.
func (s *Store) SetHostTailscaleIPs(id string, ips []string) error {
	_, err := s.db.Exec(`UPDATE hosts SET tailscale_ips=? WHERE id=?`, strings.Join(ips, " "), id)
	return err
}

// SetHostComponents persists the probed state of optional components (headscale, frps, frpc, proxynode, tailscale).
func (s *Store) SetHostComponents(id string, c HostComponents) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE hosts SET components_json=? WHERE id=?`, string(raw), id)
	return err
}

// SetHostAddress changes only the SSH address of a host (e.g. switching it to its Tailscale IP).
func (s *Store) SetHostAddress(id, addr string) error {
	if IsLocalHostID(id) {
		return errors.New("本机为内置部署目标，不可修改")
	}
	_, err := s.db.Exec(`UPDATE hosts SET host=?, updated_at=? WHERE id=?`, strings.TrimSpace(addr), time.Now().UTC(), id)
	if err == nil {
		s.RecordSyncChange(SyncModHosts, "host", id, false)
	}
	return err
}

func (s *Store) AckHostReboot(id string) error {
	if IsLocalHostID(id) {
		return nil
	}
	_, err := s.db.Exec(`UPDATE hosts SET rebooted_recently=0, previous_boot_time=last_boot_time, updated_at=? WHERE id=?`, time.Now().UTC(), id)
	return err
}

func (s *Store) SetHostKeyFP(id, fp string) error {
	if IsLocalHostID(id) {
		return nil
	}
	_, err := s.db.Exec(`UPDATE hosts SET host_key_fp=?, updated_at=? WHERE id=?`, strings.TrimSpace(fp), time.Now().UTC(), id)
	if err == nil {
		s.RecordSyncChange(SyncModHosts, "host", id, false)
	}
	return err
}

func (s *Store) ResetHostKeyFP(id string) (*Host, error) {
	if _, err := s.GetHost(id); err != nil {
		return nil, err
	}
	if err := s.SetHostKeyFP(id, ""); err != nil {
		return nil, err
	}
	return s.GetHost(id)
}

func (s *Store) DeleteHost(id string) error {
	if IsLocalHostID(id) {
		return errors.New("本机为内置部署目标，不可删除")
	}
	// Prevent silently breaking hosts that use this host as a jump bastion
	rows, err := s.db.Query(`SELECT name FROM hosts WHERE jump_host_id=?`, id)
	if err == nil {
		var dependents []string
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				dependents = append(dependents, n)
			}
		}
		_ = rows.Close()
		if len(dependents) > 0 {
			return fmt.Errorf("无法删除：以下机器正通过该机作为跳板机连接（%s），请先修改它们的跳板机设置", strings.Join(dependents, "、"))
		}
	}

	var depIDs []string
	if dRows, dErr := s.db.Query(`SELECT id FROM deployments WHERE host_id=?`, id); dErr == nil {
		for dRows.Next() {
			var did string
			if dRows.Scan(&did) == nil {
				depIDs = append(depIDs, did)
			}
		}
		_ = dRows.Close()
	}

	res, err := s.db.Exec(`DELETE FROM hosts WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`DELETE FROM deployments WHERE host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, id)
	s.DeleteFrpByHost(id)
	s.RecordSyncChange(SyncModHosts, "host", id, true)
	for _, did := range depIDs {
		s.RecordSyncChange(SyncModProjects, "deployment", did, true)
	}
	return nil
}

// HostSyncRow holds only static, portable host configuration (runtime probes are strictly excluded).
type HostSyncRow struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	GroupName         string    `json:"group_name"`
	Host              string    `json:"host"`
	Port              int       `json:"port"`
	Username          string    `json:"username"`
	AuthType          string    `json:"auth_type"`
	KeyPath           string    `json:"key_path"`
	SSHKeyID          string    `json:"ssh_key_id"`
	UseSSHPassForSudo bool      `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string    `json:"jump_host_id"`
	ViaProxy          bool      `json:"via_proxy"`
	HostKeyFP         string    `json:"host_key_fp"`
	Password          string    `json:"password,omitempty"`
	KeyContent        string    `json:"key_content,omitempty"`
	SudoPassword      string    `json:"sudo_password,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// SyncUpsertHost inserts or updates static host config from sync without overwriting local runtime probe
// metrics or local key_file path overrides, and without emitting to sync_outbox.
func (s *Store) SyncUpsertHost(r HostSyncRow, includeSecrets bool) error {
	existing, _ := s.getHostShallow(r.ID)
	password := ""
	keyContent := ""
	sudoPassword := ""
	if includeSecrets {
		password, keyContent, sudoPassword = r.Password, r.KeyContent, r.SudoPassword
	} else if existing != nil {
		password, keyContent, sudoPassword = existing.Password, existing.KeyContent, existing.SudoPassword
	}
	passEnc, err := s.cipher.Encrypt(password)
	if err != nil {
		return err
	}
	keyEnc, err := s.cipher.Encrypt(keyContent)
	if err != nil {
		return err
	}
	sudoEnc, err := s.cipher.Encrypt(sudoPassword)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	if r.Port <= 0 {
		r.Port = 22
	}
	if r.GroupName == "" {
		r.GroupName = "默认分组"
	}
	if r.AuthType == "" {
		r.AuthType = "password"
	}
	_, err = s.db.Exec(`
		INSERT INTO hosts (
			id, name, group_name, host, port, username, auth_type,
			password_enc, key_path, ssh_key_id, key_content_enc, sudo_password_enc, use_ssh_pass_for_sudo,
			jump_host_id, via_proxy, host_key_fp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, group_name=excluded.group_name, host=excluded.host, port=excluded.port,
			username=excluded.username, auth_type=excluded.auth_type,
			password_enc=excluded.password_enc, key_path=excluded.key_path, ssh_key_id=excluded.ssh_key_id,
			key_content_enc=excluded.key_content_enc, sudo_password_enc=excluded.sudo_password_enc,
			use_ssh_pass_for_sudo=excluded.use_ssh_pass_for_sudo, jump_host_id=excluded.jump_host_id,
			via_proxy=excluded.via_proxy, host_key_fp=excluded.host_key_fp, updated_at=excluded.updated_at
	`, r.ID, r.Name, r.GroupName, r.Host, r.Port, r.Username, r.AuthType,
		passEnc, r.KeyPath, r.SSHKeyID, keyEnc, sudoEnc, boolToInt(r.UseSSHPassForSudo),
		r.JumpHostID, boolToInt(r.ViaProxy), r.HostKeyFP, r.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteHost deletes a host from sync without emitting to outbox.
func (s *Store) SyncDeleteHost(id string) error {
	_, _ = s.db.Exec(`UPDATE hosts SET jump_host_id='' WHERE jump_host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM deployments WHERE host_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM host_local_overrides WHERE host_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM hosts WHERE id=?`, id)
	return err
}

const hostSelectSQL = `
	SELECT h.id, h.name, h.group_name, h.host, h.port, h.username, h.auth_type,
		h.password_enc, h.key_path, h.ssh_key_id, COALESCE(sk.name, ''), COALESCE(sk.private_key_enc, ''), COALESCE(sk.passphrase_enc, ''), COALESCE(ho.local_key_path, ''),
		h.key_content_enc, h.sudo_password_enc, h.use_ssh_pass_for_sudo,
		h.jump_host_id, COALESCE(j.name, ''), h.host_key_fp, h.via_proxy,
		h.os_info, h.os_family, h.arch, h.last_boot_time, h.previous_boot_time, h.rebooted_recently, h.uptime_text,
		h.cpu_usage, h.mem_usage, h.disk_usage, h.installed_tools_json, h.components_json, h.tailscale_ips, h.status, h.last_error,
		h.last_checked_at, h.created_at, h.updated_at
	FROM hosts h
	LEFT JOIN hosts j ON j.id = h.jump_host_id
	LEFT JOIN ssh_keys sk ON sk.id = h.ssh_key_id
	LEFT JOIN host_local_overrides ho ON ho.host_id = h.id
`

func (s *Store) getHostShallow(id string) (*Host, error) {
	row := s.db.QueryRow(hostSelectSQL+` WHERE h.id=?`, id)
	return s.scanHost(row)
}

func (s *Store) GetHost(id string) (*Host, error) {
	if IsLocalHostID(id) {
		return s.LocalHost(), nil
	}
	h, err := s.getHostShallow(id)
	if err != nil {
		return nil, err
	}
	if h.JumpHostID != "" {
		// Resolve full jump chain outermost-first: [bastion1, bastion2, ...]
		visited := map[string]bool{h.ID: true}
		var rev []*Host
		currID := h.JumpHostID
		for depth := 0; currID != "" && depth < 5; depth++ {
			if visited[currID] {
				break
			}
			visited[currID] = true
			hop, hopErr := s.getHostShallow(currID)
			if hopErr != nil {
				break
			}
			rev = append(rev, hop)
			currID = hop.JumpHostID
		}
		for i := len(rev) - 1; i >= 0; i-- {
			h.JumpChain = append(h.JumpChain, rev[i])
		}
	}
	return h, nil
}

func (s *Store) ListHosts() ([]Host, error) {
	rows, err := s.db.Query(hostSelectSQL + ` ORDER BY h.group_name ASC, h.name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hosts := make([]Host, 0)
	byID := make(map[string]*Host)
	for rows.Next() {
		h, err := s.scanHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, *h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range hosts {
		byID[hosts[i].ID] = &hosts[i]
	}
	for i := range hosts {
		if hosts[i].JumpHostID == "" {
			continue
		}
		visited := map[string]bool{hosts[i].ID: true}
		var rev []*Host
		currID := hosts[i].JumpHostID
		for depth := 0; currID != "" && depth < 5; depth++ {
			if visited[currID] {
				break
			}
			visited[currID] = true
			hop, ok := byID[currID]
			if !ok {
				break
			}
			hopCopy := *hop
			hopCopy.JumpChain = nil
			rev = append(rev, &hopCopy)
			currID = hop.JumpHostID
		}
		for j := len(rev) - 1; j >= 0; j-- {
			hosts[i].JumpChain = append(hosts[i].JumpChain, rev[j])
		}
	}
	return hosts, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanHost(sc scanner) (*Host, error) {
	var h Host
	var passEnc, keyEnc, sudoEnc, skPrivEnc, skPassEnc, toolsJSON, componentsJSON string
	var useSSHPass, rebooted, viaProxy int
	var lastChecked sql.NullTime
	var tsIPs string

	err := sc.Scan(
		&h.ID, &h.Name, &h.GroupName, &h.Host, &h.Port, &h.Username, &h.AuthType,
		&passEnc, &h.KeyPath, &h.SSHKeyID, &h.SSHKeyName, &skPrivEnc, &skPassEnc, &h.LocalKeyPath,
		&keyEnc, &sudoEnc, &useSSHPass,
		&h.JumpHostID, &h.JumpHostName, &h.HostKeyFP, &viaProxy,
		&h.OSInfo, &h.OSFamily, &h.Arch, &h.LastBootTime, &h.PreviousBootTime, &rebooted, &h.UptimeText,
		&h.CPUUsage, &h.MemUsage, &h.DiskUsage, &toolsJSON, &componentsJSON, &tsIPs, &h.Status, &h.LastError,
		&lastChecked, &h.CreatedAt, &h.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	hostID := h.ID
	h.SaveHostKeyFP = func(fp string) error {
		return s.SetHostKeyFP(hostID, fp)
	}

	h.UseSSHPassForSudo = useSSHPass == 1
	h.ViaProxy = viaProxy == 1
	h.RebootedRecently = rebooted == 1
	if lastChecked.Valid {
		t := lastChecked.Time
		h.LastCheckedAt = &t
	}
	_ = json.Unmarshal([]byte(toolsJSON), &h.InstalledTools)
	h.TailscaleIPs = strings.Fields(tsIPs)
	trimmedComp := strings.TrimSpace(componentsJSON)
	if trimmedComp != "" && trimmedComp != "{}" {
		_ = json.Unmarshal([]byte(trimmedComp), &h.Components)
	} else if h.InstalledTools.Tailscale || len(h.TailscaleIPs) > 0 {
		// Backward compatibility for rows probed before components_json existed.
		h.Components.Tailscale.Installed = true
		h.Components.Tailscale.Running = len(h.TailscaleIPs) > 0
		if len(h.TailscaleIPs) > 0 {
			h.Components.Tailscale.Summary = h.TailscaleIPs[0]
		}
	}

	if passEnc != "" {
		h.HasPassword = true
		h.Password, _ = s.cipher.Decrypt(passEnc)
	}
	if keyEnc != "" {
		h.HasKeyContent = true
		h.KeyContent, _ = s.cipher.Decrypt(keyEnc)
	}
	if sudoEnc != "" {
		h.HasSudoPassword = true
		h.SudoPassword, _ = s.cipher.Decrypt(sudoEnc)
	}
	if h.AuthType == "managed_key" && h.SSHKeyID != "" && skPrivEnc != "" {
		if plain, err := s.cipher.Decrypt(skPrivEnc); err == nil && plain != "" {
			h.KeyContent = plain
			h.HasKeyContent = true
		}
		if skPassEnc != "" {
			h.ManagedKeyPassphrase, _ = s.cipher.Decrypt(skPassEnc)
		}
	}
	if h.AuthType == "key_file" {
		eff := h.LocalKeyPath
		if eff == "" {
			eff = h.KeyPath
		}
		if eff != "" && !checkLocalKeyFileExists(eff) {
			h.KeyFileMissing = true
		}
	}
	return &h, nil
}

// ---------- Projects ----------

func (s *Store) CreateProject(p Project) (*Project, error) {
	now := time.Now().UTC()
	p.ID = uuid.NewString()
	p.Slug = normalizeSlug(p.Slug, p.Name)
	if p.ServiceType == "" {
		p.ServiceType = "binary"
	}
	if p.DefaultRemoteDir == "" {
		p.DefaultRemoteDir = "/opt/dashbord/apps/" + p.Slug
	}
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{".git", "node_modules", ".venv", "__pycache__", ".DS_Store"}
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)
	if p.Kind != ProjectKindCode {
		p.Kind = ProjectKindDeploy
	}

	mappingsJSON, _ := json.Marshal(p.ArtifactMappings)
	ignoresJSON, _ := json.Marshal(p.IgnorePatterns)
	sharedPathsJSON, _ := json.Marshal(p.SharedPaths)
	envEnc, err := s.marshalEncryptedJSON(p.DefaultEnvVars)
	if err != nil {
		return nil, err
	}
	dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)

	_, err = s.db.Exec(`
		INSERT INTO projects (
			id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at, kind, git_account_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.ID, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
		strings.TrimSpace(p.LocalDir), p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
		strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
		envEnc, string(dockerJSON), now, now, p.Kind, strings.TrimSpace(p.GitAccountID))
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "project", p.ID, false)
	return s.GetProject(p.ID)
}

func (s *Store) UpdateProject(id string, p Project) (*Project, error) {
	if _, err := s.GetProject(id); err != nil {
		return nil, err
	}
	p.Slug = normalizeSlug(p.Slug, p.Name)
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)

	mappingsJSON, _ := json.Marshal(p.ArtifactMappings)
	ignoresJSON, _ := json.Marshal(p.IgnorePatterns)
	sharedPathsJSON, _ := json.Marshal(p.SharedPaths)
	envEnc, err := s.marshalEncryptedJSON(p.DefaultEnvVars)
	if err != nil {
		return nil, err
	}
	dockerJSON, _ := json.Marshal(p.DefaultDockerConfig)
	now := time.Now().UTC()

	_, err = s.db.Exec(`
		UPDATE projects SET
			name=?, slug=?, service_type=?, description=?, local_dir=?, build_command=?,
			artifact_mappings_json=?, ignore_patterns_json=?, shared_paths_json=?, default_remote_dir=?, default_exec_start=?,
			post_extract_cmd=?, keep_releases=?, default_env_vars_json=?, default_docker_config_json=?, updated_at=?
		WHERE id=?
	`, strings.TrimSpace(p.Name), p.Slug, p.ServiceType, p.Description,
		strings.TrimSpace(p.LocalDir), p.BuildCommand, string(mappingsJSON), string(ignoresJSON), string(sharedPathsJSON),
		strings.TrimSpace(p.DefaultRemoteDir), p.DefaultExecStart, p.PostExtractCmd, p.KeepReleases,
		envEnc, string(dockerJSON), now, id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModProjects, "project", id, false)
	return s.GetProject(id)
}

func (s *Store) DeleteProject(id string) error {
	var milestoneIDs, taskIDs, depIDs, eventIDs, todoIDs []string
	if rows, err := s.db.Query(`SELECT id FROM deployments WHERE project_id=? AND host_id<>'__local__'`, id); err == nil {
		for rows.Next() {
			var did string
			if rows.Scan(&did) == nil {
				depIDs = append(depIDs, did)
			}
		}
		_ = rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id FROM project_milestones WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var mid string
			if rows.Scan(&mid) == nil {
				milestoneIDs = append(milestoneIDs, mid)
			}
		}
		_ = rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id FROM project_tasks WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var tid string
			if rows.Scan(&tid) == nil {
				taskIDs = append(taskIDs, tid)
			}
		}
		_ = rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id FROM schedule_events WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var eid string
			if rows.Scan(&eid) == nil {
				eventIDs = append(eventIDs, eid)
			}
		}
		_ = rows.Close()
	}
	if rows, err := s.db.Query(`SELECT id FROM schedule_todos WHERE project_id=?`, id); err == nil {
		for rows.Next() {
			var tid string
			if rows.Scan(&tid) == nil {
				todoIDs = append(todoIDs, tid)
			}
		}
		_ = rows.Close()
	}

	res, err := s.db.Exec(`DELETE FROM projects WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	// Local services started from the project keep running and stay managed, just unlinked.
	_, _ = s.db.Exec(`UPDATE local_services SET project_id='' WHERE project_id=?`, id)
	_, _ = s.db.Exec(`UPDATE schedule_events SET project_id=NULL WHERE project_id=?`, id)
	_, _ = s.db.Exec(`UPDATE schedule_todos SET project_id=NULL WHERE project_id=?`, id)

	s.RecordSyncChange(SyncModProjects, "project", id, true)
	for _, did := range depIDs {
		s.RecordSyncChange(SyncModProjects, "deployment", did, true)
	}
	for _, mid := range milestoneIDs {
		s.RecordSyncChange(SyncModProjects, "milestone", mid, true)
	}
	for _, tid := range taskIDs {
		s.RecordSyncChange(SyncModProjects, "task", tid, true)
	}
	for _, eid := range eventIDs {
		s.RecordSyncChange(SyncModSchedule, "event", eid, false)
	}
	for _, tid := range todoIDs {
		s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
	}
	return nil
}

func (s *Store) GetProject(id string) (*Project, error) {
	row := s.db.QueryRow(`
		SELECT `+projectCols+`
		FROM projects WHERE id=?
	`, id)
	return s.scanProject(row)
}

func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`
		SELECT ` + projectCols + `
		FROM projects ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Project, 0)
	for rows.Next() {
		p, err := s.scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

const projectCols = `id, name, slug, service_type, description, local_dir, build_command,
			artifact_mappings_json, ignore_patterns_json, shared_paths_json, default_remote_dir, default_exec_start,
			post_extract_cmd, keep_releases, default_env_vars_json, default_docker_config_json, created_at, updated_at,
			kind, repo_remote, github_repo, default_branch, git_account_id, tags_json, note_id, archived, pinned, links_json, git_cache_json`

func (s *Store) scanProject(sc scanner) (*Project, error) {
	var p Project
	var mappingsJSON, ignoresJSON, sharedPathsJSON, envJSON, dockerJSON, tagsJSON, linksJSON, gitJSON string
	err := sc.Scan(
		&p.ID, &p.Name, &p.Slug, &p.ServiceType, &p.Description, &p.LocalDir, &p.BuildCommand,
		&mappingsJSON, &ignoresJSON, &sharedPathsJSON, &p.DefaultRemoteDir, &p.DefaultExecStart,
		&p.PostExtractCmd, &p.KeepReleases, &envJSON, &dockerJSON, &p.CreatedAt, &p.UpdatedAt,
		&p.Kind, &p.RepoRemote, &p.GithubRepo, &p.DefaultBranch, &p.GitAccountID, &tagsJSON, &p.NoteID, &p.Archived, &p.Pinned, &linksJSON, &gitJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(mappingsJSON), &p.ArtifactMappings)
	_ = json.Unmarshal([]byte(ignoresJSON), &p.IgnorePatterns)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &p.SharedPaths)
	s.unmarshalProtectedJSON(envJSON, &p.DefaultEnvVars)
	_ = json.Unmarshal([]byte(dockerJSON), &p.DefaultDockerConfig)
	_ = json.Unmarshal([]byte(tagsJSON), &p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	_ = json.Unmarshal([]byte(linksJSON), &p.Links)
	if p.Links == nil {
		p.Links = []ProjectLink{}
	}
	if gitJSON != "" && gitJSON != "{}" {
		var g GitSnapshot
		if json.Unmarshal([]byte(gitJSON), &g) == nil {
			p.Git = &g
		}
	}
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []ArtifactMapping{}
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{}
	}
	p.SharedPaths = NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []EnvVar{}
	}
	normalizeDockerConfig(&p.DefaultDockerConfig)
	return &p, nil
}

// ---------- Artifacts ----------

func (s *Store) CreateArtifact(a Artifact) (*Artifact, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	a.CreatedAt = time.Now().UTC()
	if a.Manifest == nil {
		a.Manifest = map[string]string{}
	}
	manifestJSON, _ := json.Marshal(a.Manifest)
	_, err := s.db.Exec(`
		INSERT INTO artifacts (
			id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.ProjectID, a.Version, a.Arch, a.SourceType, a.FilePath, a.SizeBytes,
		a.SHA256, string(manifestJSON), a.GitCommit, a.Notes, boolToInt(a.Pinned), a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(a.ID)
}

func (s *Store) GetArtifact(id string) (*Artifact, error) {
	row := s.db.QueryRow(`
		SELECT id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		FROM artifacts WHERE id=?
	`, id)
	return scanArtifact(row)
}

func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	rows, err := s.db.Query(`
		SELECT id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		FROM artifacts WHERE project_id=? ORDER BY pinned DESC, created_at DESC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Artifact, 0)
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) UpdateArtifactMeta(id string, pinned bool, notes string) (*Artifact, error) {
	_, err := s.db.Exec(`UPDATE artifacts SET pinned=?, notes=? WHERE id=?`, boolToInt(pinned), notes, id)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(id)
}

func (s *Store) DeleteArtifact(id string) (*Artifact, error) {
	a, err := s.GetArtifact(id)
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`DELETE FROM artifacts WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func scanArtifact(sc scanner) (*Artifact, error) {
	var a Artifact
	var manifestJSON string
	var pinned int
	err := sc.Scan(
		&a.ID, &a.ProjectID, &a.Version, &a.Arch, &a.SourceType, &a.FilePath, &a.SizeBytes,
		&a.SHA256, &manifestJSON, &a.GitCommit, &a.Notes, &pinned, &a.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Pinned = pinned == 1
	_ = json.Unmarshal([]byte(manifestJSON), &a.Manifest)
	if a.Manifest == nil {
		a.Manifest = map[string]string{}
	}
	return &a, nil
}

// ---------- Deployments ----------

func (s *Store) CreateDeployment(d Deployment) (*Deployment, error) {
	proj, err := s.GetProject(d.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("project lookup: %w", err)
	}
	host, err := s.GetHost(d.HostID)
	if err != nil {
		return nil, fmt.Errorf("host lookup: %w", err)
	}

	now := time.Now().UTC()
	d.ID = uuid.NewString()
	d.InstanceName = strings.TrimSpace(d.InstanceName)
	instSlug := sanitizeIdentifier(d.InstanceName)
	isLocal := IsLocalHostID(d.HostID)

	remoteDefault := "/opt/dashbord/apps/" + proj.Slug
	remoteDefaultInst := remoteDefault
	if instSlug != "" {
		remoteDefaultInst = remoteDefault + "-" + instSlug
	}
	trimmedDir := strings.TrimSpace(d.RemoteDir)
	if trimmedDir == "" {
		if isLocal && (strings.TrimSpace(proj.DefaultRemoteDir) == "" || strings.TrimSpace(proj.DefaultRemoteDir) == remoteDefault) {
			d.RemoteDir = DefaultLocalAppDir(proj.Slug, instSlug)
		} else if instSlug != "" {
			d.RemoteDir = strings.TrimRight(proj.DefaultRemoteDir, "/") + "-" + instSlug
		} else {
			d.RemoteDir = proj.DefaultRemoteDir
		}
	} else if isLocal && proj.DefaultRemoteDir == remoteDefault && (trimmedDir == remoteDefault || trimmedDir == remoteDefaultInst) {
		// Automatically map untouched remote-server default (/opt/dashbord/apps/<slug>) to rootless ~/.dashbord/apps/<slug> on local target.
		d.RemoteDir = DefaultLocalAppDir(proj.Slug, instSlug)
	}
	if d.ProcessMode == "" {
		switch proj.ServiceType {
		case "frontend":
			d.ProcessMode = "static"
		case "docker":
			d.ProcessMode = "docker"
		case "legacy":
			d.ProcessMode = "legacy"
		default:
			if isLocal {
				d.ProcessMode = "process"
			} else {
				d.ProcessMode = "systemd"
			}
		}
	}
	if d.ServiceName == "" {
		if instSlug != "" {
			d.ServiceName = "dashbord-" + proj.Slug + "-" + instSlug
		} else {
			d.ServiceName = "dashbord-" + proj.Slug
		}
	}
	if d.ExecStart == "" {
		d.ExecStart = proj.DefaultExecStart
	}
	if d.RunUser == "" {
		d.RunUser = host.Username
	}
	if d.HealthCheckType == "" {
		d.HealthCheckType = "none"
	}
	if d.HealthCheckTimeout <= 0 {
		d.HealthCheckTimeout = 15
	}
	if d.EnvVars == nil {
		d.EnvVars = []EnvVar{}
	}
	if d.ConfigFiles == nil {
		d.ConfigFiles = []ConfigFile{}
	}
	d.SharedDirs = NormalizeSharedDirs(d.SharedDirs)
	d.SharedPaths = NormalizeSharedPaths(d.SharedPaths)
	if d.ProcessMode == "docker" && d.DockerConfig.DeployMode == "" && d.DockerConfig.Image == "" && proj.DefaultDockerConfig.DeployMode != "" {
		d.DockerConfig = proj.DefaultDockerConfig
		if d.DockerConfig.ContainerName == "" {
			d.DockerConfig.ContainerName = d.ServiceName
		}
	}
	normalizeDockerConfig(&d.DockerConfig)
	normalizeCaddyConfig(d.ProcessMode, d.CaddyEnabled, &d.CaddyConfig)

	envEnc, err := s.marshalEncryptedJSON(d.EnvVars)
	if err != nil {
		return nil, err
	}
	cfgEnc, err := s.marshalEncryptedJSON(d.ConfigFiles)
	if err != nil {
		return nil, err
	}
	sharedDirsJSON, _ := json.Marshal(d.SharedDirs)
	sharedPathsJSON, _ := json.Marshal(d.SharedPaths)
	dockerJSON, _ := json.Marshal(d.DockerConfig)
	if err := HashBasicAuthPass(&d.CaddyConfig); err != nil {
		return nil, err
	}
	caddyEnc, err := s.marshalEncryptedJSON(d.CaddyConfig)
	if err != nil {
		return nil, err
	}

	_, err = s.db.Exec(`
		INSERT INTO deployments (
			id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
			run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
			legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
			health_check_type, health_check_target, health_check_timeout,
			caddy_enabled, caddy_config_json, local_service_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, d.ID, d.ProjectID, d.HostID, d.InstanceName, strings.TrimSpace(d.RemoteDir), d.ProcessMode,
		strings.TrimSpace(d.ServiceName), d.ExecStart, strings.TrimSpace(d.RunUser), boolToInt(d.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		d.LegacyCheckCmd, d.LegacyStartCmd, d.LegacyStopCmd, d.LegacyLogPath,
		d.HealthCheckType, d.HealthCheckTarget, d.HealthCheckTimeout,
		boolToInt(d.CaddyEnabled), caddyEnc, strings.TrimSpace(d.LocalServiceID), now, now)
	if err != nil {
		return nil, err
	}
	if !IsLocalHostID(d.HostID) {
		s.RecordSyncChange(SyncModProjects, "deployment", d.ID, false)
	}
	return s.GetDeployment(d.ID)
}

func normalizeCaddyConfig(processMode string, caddyEnabled bool, cfg *CaddyConfig) {
	if cfg == nil || cfg.UseRaw {
		return
	}
	cfg.StaticRoot = strings.TrimSpace(cfg.StaticRoot)
	cfg.StaticSub = strings.TrimSpace(cfg.StaticSub)
	cfg.StaticPrefix = strings.TrimSpace(cfg.StaticPrefix)
	if processMode == "static" && caddyEnabled {
		if cfg.Mode == "" {
			cfg.Mode = "port"
		}
		if strings.TrimSpace(cfg.ListenAddr) == "" && cfg.Mode == "port" {
			cfg.ListenAddr = ":8080"
		}
		if !cfg.ServeStatic && len(cfg.Upstreams) == 0 && strings.TrimSpace(cfg.ExtraDirectives) == "" {
			cfg.ServeStatic = true
			cfg.SPAFallback = true
		}
	}
}

func (s *Store) UpdateDeployment(id string, d Deployment) (*Deployment, error) {
	existing, err := s.GetDeployment(id)
	if err != nil {
		return nil, err
	}
	if d.HealthCheckTimeout <= 0 {
		d.HealthCheckTimeout = 15
	}
	if d.EnvVars == nil {
		d.EnvVars = []EnvVar{}
	}
	if d.ConfigFiles == nil {
		d.ConfigFiles = []ConfigFile{}
	}
	d.SharedDirs = NormalizeSharedDirs(d.SharedDirs)
	d.SharedPaths = NormalizeSharedPaths(d.SharedPaths)
	normalizeDockerConfig(&d.DockerConfig)
	normalizeCaddyConfig(d.ProcessMode, d.CaddyEnabled, &d.CaddyConfig)
	envEnc, err := s.marshalEncryptedJSON(d.EnvVars)
	if err != nil {
		return nil, err
	}
	cfgEnc, err := s.marshalEncryptedJSON(d.ConfigFiles)
	if err != nil {
		return nil, err
	}
	sharedDirsJSON, _ := json.Marshal(d.SharedDirs)
	sharedPathsJSON, _ := json.Marshal(d.SharedPaths)
	dockerJSON, _ := json.Marshal(d.DockerConfig)
	if err := HashBasicAuthPass(&d.CaddyConfig); err != nil {
		return nil, err
	}
	caddyEnc, err := s.marshalEncryptedJSON(d.CaddyConfig)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()

	_, err = s.db.Exec(`
		UPDATE deployments SET
			instance_name=?, remote_dir=?, process_mode=?, service_name=?, exec_start=?, run_user=?, auto_start=?,
			env_vars_json=?, config_files_json=?, shared_dirs_json=?, shared_paths_json=?, docker_config_json=?,
			legacy_check_cmd=?, legacy_start_cmd=?, legacy_stop_cmd=?, legacy_log_path=?,
			health_check_type=?, health_check_target=?, health_check_timeout=?,
			caddy_enabled=?, caddy_config_json=?, updated_at=?
		WHERE id=?
	`, strings.TrimSpace(d.InstanceName), strings.TrimSpace(d.RemoteDir), d.ProcessMode, strings.TrimSpace(d.ServiceName),
		d.ExecStart, strings.TrimSpace(d.RunUser), boolToInt(d.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		d.LegacyCheckCmd, d.LegacyStartCmd, d.LegacyStopCmd, d.LegacyLogPath,
		d.HealthCheckType, d.HealthCheckTarget, d.HealthCheckTimeout,
		boolToInt(d.CaddyEnabled), caddyEnc, now, id)
	if err != nil {
		return nil, err
	}
	if !IsLocalHostID(existing.HostID) {
		s.RecordSyncChange(SyncModProjects, "deployment", id, false)
	}
	return s.GetDeployment(id)
}

// SetDeploymentLocalServiceID links a local process-mode deployment with its supervised LocalService row.
func (s *Store) SetDeploymentLocalServiceID(id, localServiceID string) error {
	_, err := s.db.Exec(`UPDATE deployments SET local_service_id=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(localServiceID), time.Now().UTC(), id)
	return err
}

// SetDeploymentAutoStart updates the auto_start flag on a deployment record.
func (s *Store) SetDeploymentAutoStart(id string, autoStart bool) error {
	var hostID string
	_ = s.db.QueryRow(`SELECT host_id FROM deployments WHERE id=?`, id).Scan(&hostID)
	_, err := s.db.Exec(`UPDATE deployments SET auto_start=?, updated_at=? WHERE id=?`,
		boolToInt(autoStart), time.Now().UTC(), id)
	if err == nil && hostID != "" && !IsLocalHostID(hostID) {
		s.RecordSyncChange(SyncModProjects, "deployment", id, false)
	}
	return err
}

func (s *Store) UpdateDeploymentRuntime(id, currentRelease, status, statusMsg string, deployedNow bool) error {
	now := time.Now().UTC()
	if deployedNow {
		var hostID string
		_ = s.db.QueryRow(`SELECT host_id FROM deployments WHERE id=?`, id).Scan(&hostID)
		_, err := s.db.Exec(`
			UPDATE deployments SET current_release=?, runtime_status=?, last_status_msg=?, last_deployed_at=?, updated_at=?
			WHERE id=?
		`, currentRelease, status, statusMsg, now, now, id)
		if err == nil && hostID != "" && !IsLocalHostID(hostID) {
			s.RecordSyncChange(SyncModProjects, "deployment", id, false)
		}
		return err
	}
	if currentRelease != "" {
		_, err := s.db.Exec(`
			UPDATE deployments SET current_release=?, runtime_status=?, last_status_msg=?, updated_at=?
			WHERE id=?
		`, currentRelease, status, statusMsg, now, id)
		return err
	}
	_, err := s.db.Exec(`
		UPDATE deployments SET runtime_status=?, last_status_msg=?, updated_at=?
		WHERE id=?
	`, status, statusMsg, now, id)
	return err
}

func (s *Store) DeleteDeployment(id string) error {
	var hostID string
	_ = s.db.QueryRow(`SELECT host_id FROM deployments WHERE id=?`, id).Scan(&hostID)
	res, err := s.db.Exec(`DELETE FROM deployments WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if hostID != "" && !IsLocalHostID(hostID) {
		s.RecordSyncChange(SyncModProjects, "deployment", id, true)
	}
	return nil
}

const deploymentSelectSQL = `
	SELECT d.id, d.project_id, d.host_id, d.instance_name,
		p.name, p.slug, p.service_type,
		COALESCE(h.name, ''), COALESCE(h.host, ''), COALESCE(h.status, ''), COALESCE(h.rebooted_recently, 0),
		d.remote_dir, d.process_mode, d.service_name, d.exec_start, d.run_user, d.auto_start,
		d.env_vars_json, d.config_files_json, d.shared_dirs_json, d.shared_paths_json, d.docker_config_json,
		d.legacy_check_cmd, d.legacy_start_cmd, d.legacy_stop_cmd, d.legacy_log_path,
		d.health_check_type, d.health_check_target, d.health_check_timeout,
		d.caddy_enabled, d.caddy_config_json, d.local_service_id,
		d.current_release, d.runtime_status, d.last_status_msg, d.last_deployed_at,
		d.created_at, d.updated_at
	FROM deployments d
	JOIN projects p ON p.id = d.project_id
	LEFT JOIN hosts h ON h.id = d.host_id
`

func (s *Store) GetDeployment(id string) (*Deployment, error) {
	row := s.db.QueryRow(deploymentSelectSQL+` WHERE d.id=?`, id)
	return s.scanDeployment(row)
}

func (s *Store) ListDeployments(projectID, hostID string) ([]Deployment, error) {
	query := deploymentSelectSQL
	var args []any
	var conds []string
	if projectID != "" {
		conds = append(conds, "d.project_id=?")
		args = append(args, projectID)
	}
	if hostID != "" {
		conds = append(conds, "d.host_id=?")
		args = append(args, hostID)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY p.name ASC, CASE WHEN d.host_id = '__local__' THEN 0 ELSE 1 END ASC, COALESCE(h.name, '') ASC, d.instance_name ASC, d.created_at ASC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Deployment, 0)
	for rows.Next() {
		d, err := s.scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) scanDeployment(sc scanner) (*Deployment, error) {
	var d Deployment
	var envJSON, cfgJSON, sharedDirsJSON, sharedPathsJSON, dockerJSON, caddyJSON string
	var autoStart, caddyEnabled, hostRebooted int
	var lastDeployed sql.NullTime

	err := sc.Scan(
		&d.ID, &d.ProjectID, &d.HostID, &d.InstanceName,
		&d.ProjectName, &d.ProjectSlug, &d.ProjectServiceType,
		&d.HostName, &d.HostAddress, &d.HostStatus, &hostRebooted,
		&d.RemoteDir, &d.ProcessMode, &d.ServiceName, &d.ExecStart, &d.RunUser, &autoStart,
		&envJSON, &cfgJSON, &sharedDirsJSON, &sharedPathsJSON, &dockerJSON,
		&d.LegacyCheckCmd, &d.LegacyStartCmd, &d.LegacyStopCmd, &d.LegacyLogPath,
		&d.HealthCheckType, &d.HealthCheckTarget, &d.HealthCheckTimeout,
		&caddyEnabled, &caddyJSON, &d.LocalServiceID,
		&d.CurrentRelease, &d.RuntimeStatus, &d.LastStatusMsg, &lastDeployed,
		&d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	d.AutoStart = autoStart == 1
	d.CaddyEnabled = caddyEnabled == 1
	d.HostRebooted = hostRebooted == 1
	if IsLocalHostID(d.HostID) {
		d.HostName = "本机"
		d.HostAddress = "127.0.0.1"
		d.HostStatus = "online"
		d.HostRebooted = false
	}
	if lastDeployed.Valid {
		t := lastDeployed.Time
		d.LastDeployedAt = &t
	}
	s.unmarshalProtectedJSON(envJSON, &d.EnvVars)
	s.unmarshalProtectedJSON(cfgJSON, &d.ConfigFiles)
	_ = json.Unmarshal([]byte(sharedDirsJSON), &d.SharedDirs)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &d.SharedPaths)
	_ = json.Unmarshal([]byte(dockerJSON), &d.DockerConfig)
	s.unmarshalProtectedJSON(caddyJSON, &d.CaddyConfig)
	if d.EnvVars == nil {
		d.EnvVars = []EnvVar{}
	}
	if d.ConfigFiles == nil {
		d.ConfigFiles = []ConfigFile{}
	}
	d.SharedDirs = NormalizeSharedDirs(d.SharedDirs)
	d.SharedPaths = NormalizeSharedPaths(d.SharedPaths)
	normalizeDockerConfig(&d.DockerConfig)
	if d.CaddyConfig.Upstreams == nil {
		d.CaddyConfig.Upstreams = []CaddyUpstream{}
	}
	return &d, nil
}

func normalizeDockerConfig(dc *DockerConfig) {
	if dc.Ports == nil {
		dc.Ports = []string{}
	}
	if dc.Volumes == nil {
		dc.Volumes = []string{}
	}
	if dc.BuildArgs == nil {
		dc.BuildArgs = []EnvVar{}
	}
	if dc.RestartPolicy == "" {
		dc.RestartPolicy = "unless-stopped"
	}
}

// ---------- Releases ----------

func (s *Store) CreateRelease(r Release) (*Release, error) {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.StartedAt.IsZero() {
		r.StartedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO releases (id, deployment_id, artifact_id, version, action, status, log_output, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, r.ID, r.DeploymentID, r.ArtifactID, r.Version, r.Action, r.Status, r.LogOutput, r.StartedAt, r.FinishedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) FinishRelease(id, status, logOutput string) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(`UPDATE releases SET status=?, log_output=?, finished_at=? WHERE id=?`, status, logOutput, now, id)
	return err
}

func (s *Store) ListReleases(deploymentID string, limit int) ([]Release, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, deployment_id, artifact_id, version, action, status, log_output, started_at, finished_at
		FROM releases WHERE deployment_id=? ORDER BY started_at DESC LIMIT ?
	`, deploymentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Release, 0)
	for rows.Next() {
		var r Release
		var finished sql.NullTime
		if err := rows.Scan(&r.ID, &r.DeploymentID, &r.ArtifactID, &r.Version, &r.Action, &r.Status, &r.LogOutput, &r.StartedAt, &finished); err != nil {
			return nil, err
		}
		if finished.Valid {
			t := finished.Time
			r.FinishedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- Init Scripts ----------

func normalizeScriptExecMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "terminal") {
		return "terminal"
	}
	return "task"
}

func (s *Store) ListInitScripts() ([]InitScript, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, category, script, platforms, pinned_to_host_menu, exec_mode, sort_order, created_at, updated_at
		FROM init_scripts ORDER BY sort_order ASC, category ASC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]InitScript, 0)
	for rows.Next() {
		var sc InitScript
		var pinned int
		if err := rows.Scan(&sc.ID, &sc.Name, &sc.Description, &sc.Category, &sc.Script, &sc.Platforms, &pinned, &sc.ExecMode, &sc.SortOrder, &sc.CreatedAt, &sc.UpdatedAt); err != nil {
			return nil, err
		}
		sc.PinnedToHostMenu = pinned == 1
		sc.ExecMode = normalizeScriptExecMode(sc.ExecMode)
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *Store) GetInitScript(id string) (*InitScript, error) {
	var sc InitScript
	var pinned int
	err := s.db.QueryRow(`
		SELECT id, name, description, category, script, platforms, pinned_to_host_menu, exec_mode, sort_order, created_at, updated_at
		FROM init_scripts WHERE id=?
	`, id).Scan(&sc.ID, &sc.Name, &sc.Description, &sc.Category, &sc.Script, &sc.Platforms, &pinned, &sc.ExecMode, &sc.SortOrder, &sc.CreatedAt, &sc.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sc.PinnedToHostMenu = pinned == 1
	sc.ExecMode = normalizeScriptExecMode(sc.ExecMode)
	return &sc, nil
}

func (s *Store) SaveInitScript(sc InitScript) (*InitScript, error) {
	now := time.Now().UTC()
	execMode := normalizeScriptExecMode(sc.ExecMode)
	if sc.ID == "" {
		sc.ID = uuid.NewString()
		sc.Category = "custom"
		_, err := s.db.Exec(`
			INSERT INTO init_scripts (id, name, description, category, script, platforms, pinned_to_host_menu, exec_mode, sort_order, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, sc.ID, strings.TrimSpace(sc.Name), sc.Description, sc.Category, sc.Script, NormalizePlatforms(sc.Platforms), boolToInt(sc.PinnedToHostMenu), execMode, sc.SortOrder, now, now)
		if err != nil {
			return nil, err
		}
		s.RecordSyncChange(SyncModHosts, "init_script", sc.ID, false)
		return s.GetInitScript(sc.ID)
	}
	_, err := s.db.Exec(`
		UPDATE init_scripts SET name=?, description=?, script=?, platforms=?, pinned_to_host_menu=?, exec_mode=?, sort_order=?, updated_at=? WHERE id=?
	`, strings.TrimSpace(sc.Name), sc.Description, sc.Script, NormalizePlatforms(sc.Platforms), boolToInt(sc.PinnedToHostMenu), execMode, sc.SortOrder, now, sc.ID)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModHosts, "init_script", sc.ID, false)
	return s.GetInitScript(sc.ID)
}

// UpdateInitScriptQuickMeta updates only the quick-action pinning/exec_mode/sort_order metadata of an init script
// (works for both builtin and custom scripts without modifying script content).
func (s *Store) UpdateInitScriptQuickMeta(id string, pinned bool, execMode string, sortOrder *int) (*InitScript, error) {
	cur, err := s.GetInitScript(id)
	if err != nil {
		return nil, err
	}
	mode := cur.ExecMode
	if strings.TrimSpace(execMode) != "" {
		mode = normalizeScriptExecMode(execMode)
	}
	order := cur.SortOrder
	if sortOrder != nil {
		order = *sortOrder
	}
	_, err = s.db.Exec(`UPDATE init_scripts SET pinned_to_host_menu=?, exec_mode=?, sort_order=?, updated_at=? WHERE id=?`,
		boolToInt(pinned), mode, order, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModHosts, "init_script", id, false)
	return s.GetInitScript(id)
}

func (s *Store) DeleteInitScript(id string) error {
	res, err := s.db.Exec(`DELETE FROM init_scripts WHERE id=? AND category='custom'`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModHosts, "init_script", id, true)
	return nil
}

// SyncUpsertInitScript inserts or updates an init script (custom or builtin overrides/pinning)
// from sync/restore without emitting to sync_outbox.
func (s *Store) SyncUpsertInitScript(sc InitScript) error {
	now := time.Now().UTC()
	cat := strings.TrimSpace(sc.Category)
	if cat != "builtin" {
		cat = "custom"
	}
	execMode := normalizeScriptExecMode(sc.ExecMode)
	platforms := NormalizePlatforms(sc.Platforms)
	_, err := s.db.Exec(`
		INSERT INTO init_scripts (id, name, description, category, script, platforms, pinned_to_host_menu, exec_mode, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, description=excluded.description, category=excluded.category,
			script=excluded.script, platforms=excluded.platforms,
			pinned_to_host_menu=excluded.pinned_to_host_menu, exec_mode=excluded.exec_mode,
			sort_order=excluded.sort_order, updated_at=excluded.updated_at
	`, sc.ID, strings.TrimSpace(sc.Name), sc.Description, cat, sc.Script, platforms, boolToInt(sc.PinnedToHostMenu), execMode, sc.SortOrder, now, now)
	return err
}

// SyncDeleteInitScript deletes a custom init script from sync without emitting to sync_outbox.
// Builtin scripts are never deleted by sync tombstones.
func (s *Store) SyncDeleteInitScript(id string) error {
	_, err := s.db.Exec(`DELETE FROM init_scripts WHERE id=? AND category='custom'`, id)
	return err
}

// ---------- App Settings (Encrypted) ----------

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

func (s *Store) GetCloudflareConfig() (*CloudflareConfig, error) {
	var enc string
	err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key='cloudflare'`).Scan(&enc)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &CloudflareConfig{}, nil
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
	return &CloudflareConfig{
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

func (s *Store) SaveCloudflareConfig(in CloudflareConfigInput) (*CloudflareConfig, error) {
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
func (s *Store) SyncSaveCloudflareConfig(in CloudflareConfig, includeSecrets bool) error {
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

// HashBasicAuthPass converts a plaintext Caddy basic-auth password to bcrypt once, at save time.
// Hashing during rendering produced a new salt each time, so every deploy rewrote the Caddyfile and
// reloaded Caddy, and the plaintext password was kept in the database and returned to the UI.
func HashBasicAuthPass(cfg *CaddyConfig) error {
	pass := strings.TrimSpace(cfg.BasicAuthPass)
	if pass == "" || isBcryptHash(pass) {
		cfg.BasicAuthPass = pass
		return nil
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	cfg.BasicAuthPass = string(hashed)
	return nil
}

func isBcryptHash(s string) bool {
	return strings.HasPrefix(s, "$2a$") || strings.HasPrefix(s, "$2b$") || strings.HasPrefix(s, "$2y$")
}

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
