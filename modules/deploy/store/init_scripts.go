// 部署模块管理内置与自定义初始化脚本。初始化只写脚本定义，不执行脚本。
package deploystore

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SeedBuiltinInitScripts 无参数，使用当前仓储补齐内置脚本，返回事务或写入错误。
func (s *Store) SeedBuiltinInitScripts() error { return SeedBuiltinInitScripts(s.db) }

// SeedBuiltinInitScripts 接收 db（*sql.DB，已迁移的部署库），返回事务或写入错误。
// 稳定标识由各安装共享，已有脚本保留用户修改。安装不算用户编辑，首次同步仍由完整导出提供脚本。
func SeedBuiltinInitScripts(db *sql.DB) error {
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

	// 同一事务补齐全部平台，失败时回滚本次安装。由 SQLite 串行化写入，
	// 使用主键冲突和空字段条件保护已有脚本，无需在查询和写入之间持有进程锁。
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sc := range builtins {
		_, err := tx.Exec(`
			INSERT OR IGNORE INTO init_scripts (id, name, description, category, script, platforms, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, sc.ID, sc.Name, sc.Description, sc.Category, sc.Script, sc.Platforms, now, now)
		if err != nil {
			return err
		}
		// 旧脚本缺少平台标记时只补平台。自定义脚本和已指定平台的内置脚本都必须保留原值。
		if _, err := tx.Exec(`UPDATE init_scripts SET platforms=? WHERE id=? AND category='builtin' AND platforms=''`,
			sc.Platforms, sc.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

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
		s.recordSyncChange(SyncModHosts, "init_script", sc.ID, false)
		return s.GetInitScript(sc.ID)
	}
	_, err := s.db.Exec(`
		UPDATE init_scripts SET name=?, description=?, script=?, platforms=?, pinned_to_host_menu=?, exec_mode=?, sort_order=?, updated_at=? WHERE id=?
	`, strings.TrimSpace(sc.Name), sc.Description, sc.Script, NormalizePlatforms(sc.Platforms), boolToInt(sc.PinnedToHostMenu), execMode, sc.SortOrder, now, sc.ID)
	if err != nil {
		return nil, err
	}
	s.recordSyncChange(SyncModHosts, "init_script", sc.ID, false)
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
	s.recordSyncChange(SyncModHosts, "init_script", id, false)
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
	s.recordSyncChange(SyncModHosts, "init_script", id, true)
	return nil
}

// SyncUpsertInitScript 接收 sc（InitScript，远端脚本），返回写入错误。单条合入不登记本机出站。
func (s *Store) SyncUpsertInitScript(sc InitScript) error {
	return upsertInitScript(s.db, sc)
}

// upsertInitScript 接收 dst（syncRecordWriter，数据库或恢复事务）及 sc（脚本记录）。
// 返回规范化后的单条写入错误。批量恢复共用调用者的事务，失败后由调用者回滚整批脚本与主机。
func upsertInitScript(dst syncRecordWriter, sc InitScript) error {
	now := time.Now().UTC()
	cat := strings.TrimSpace(sc.Category)
	if cat != "builtin" {
		cat = "custom"
	}
	execMode := normalizeScriptExecMode(sc.ExecMode)
	platforms := NormalizePlatforms(sc.Platforms)
	_, err := dst.Exec(`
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
