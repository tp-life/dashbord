package deploystore

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"dashbord/modules/hostkit/sealjson"
)

// CreateDeployment 接收 d（实例配置），返回新实例或校验、存储错误。单条插入由数据库保证原子性。
func (s *Store) CreateDeployment(d Deployment) (*Deployment, error) {
	// 外部请求不能借用已存在的本机服务标识。仅允许登记成功后经条件更新写入。
	if d.LocalServiceID != "" {
		return nil, errors.New("不允许指定本机服务标识")
	}
	// 创建登记覆盖项目解析到实例入库的整个窗口，避免清理预检看见空集合后留下失效引用。
	finishBinding := s.trackBinding(d.ProjectID)
	defer finishBinding()
	proj, err := s.getProject(d.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("project lookup: %w", err)
	}
	if proj == nil || proj.Recycled {
		return nil, errors.New("项目不可用或已回收，请恢复项目后再创建部署实例")
	}
	host, err := s.GetHost(d.HostID)
	if err != nil {
		return nil, fmt.Errorf("host lookup: %w", err)
	}

	now := time.Now().UTC()
	d.ID = uuid.NewString()
	d.InstanceName = strings.TrimSpace(d.InstanceName)
	instSlug := SanitizeIdentifier(d.InstanceName)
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
		// 本机目标沿用远端默认目录时，改用当前用户可写的应用目录，避免要求管理员权限。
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

	envEnc, err := sealjson.Marshal(s.cipher, d.EnvVars)
	if err != nil {
		return nil, err
	}
	cfgEnc, err := sealjson.Marshal(s.cipher, d.ConfigFiles)
	if err != nil {
		return nil, err
	}
	sharedDirsJSON, _ := json.Marshal(d.SharedDirs)
	sharedPathsJSON, _ := json.Marshal(d.SharedPaths)
	dockerJSON, _ := json.Marshal(d.DockerConfig)
	if err := HashBasicAuthPass(&d.CaddyConfig); err != nil {
		return nil, err
	}
	caddyEnc, err := sealjson.Marshal(s.cipher, d.CaddyConfig)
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
		s.recordSyncChange(SyncModProjects, "deployment", d.ID, false)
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
	envEnc, err := sealjson.Marshal(s.cipher, d.EnvVars)
	if err != nil {
		return nil, err
	}
	cfgEnc, err := sealjson.Marshal(s.cipher, d.ConfigFiles)
	if err != nil {
		return nil, err
	}
	sharedDirsJSON, _ := json.Marshal(d.SharedDirs)
	sharedPathsJSON, _ := json.Marshal(d.SharedPaths)
	dockerJSON, _ := json.Marshal(d.DockerConfig)
	if err := HashBasicAuthPass(&d.CaddyConfig); err != nil {
		return nil, err
	}
	caddyEnc, err := sealjson.Marshal(s.cipher, d.CaddyConfig)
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
		s.recordSyncChange(SyncModProjects, "deployment", id, false)
	}
	return s.GetDeployment(id)
}

// BindLocalService 用 id、previous、next（三个字符串）对本机进程绑定作条件更新。
// 单条语句比较旧值，避免并发发布覆盖他人绑定，不持事务跨越能力调用。设备专属标识不写同步队列。
// 返回存储错误，或在实例已删除、目标改变、绑定已更新时返回冲突。
func (s *Store) BindLocalService(id, previous, next string) error {
	result, err := s.db.Exec(`UPDATE deployments SET local_service_id=?, updated_at=? WHERE id=? AND host_id=? AND process_mode='process' AND local_service_id=?`, next, time.Now().UTC(), id, LocalHostID, previous)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("本机服务关联已变更，请刷新部署实例")
	}
	return nil
}

// SetDeploymentAutoStart 按 id（实例标识）和 autoStart（布尔值）更新自启配置，写入失败时返回错误。
// 单条更新同时返回同步归属，避免并发删除导致先读后写误报成功，无需额外事务或锁。
// 只有远端实例参与同步，本机进程规格与部署意图只在当前设备生效。
func (s *Store) SetDeploymentAutoStart(id string, autoStart bool) error {
	var hostID string
	err := s.db.QueryRow(`UPDATE deployments SET auto_start=?,updated_at=? WHERE id=? RETURNING host_id`,
		boolToInt(autoStart), time.Now().UTC(), id).Scan(&hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err == nil && hostID != "" && !IsLocalHostID(hostID) {
		s.recordSyncChange(SyncModProjects, "deployment", id, false)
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
			s.recordSyncChange(SyncModProjects, "deployment", id, false)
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
		s.recordSyncChange(SyncModProjects, "deployment", id, true)
	}
	return nil
}

const deploymentSelectSQL = `
	SELECT d.id, d.project_id, d.host_id, d.instance_name,
		COALESCE(h.name, ''), COALESCE(h.host, ''), COALESCE(h.status, ''), COALESCE(h.rebooted_recently, 0),
		d.remote_dir, d.process_mode, d.service_name, d.exec_start, d.run_user, d.auto_start,
		d.env_vars_json, d.config_files_json, d.shared_dirs_json, d.shared_paths_json, d.docker_config_json,
		d.legacy_check_cmd, d.legacy_start_cmd, d.legacy_stop_cmd, d.legacy_log_path,
		d.health_check_type, d.health_check_target, d.health_check_timeout,
		d.caddy_enabled, d.caddy_config_json, d.local_service_id,
		d.current_release, d.runtime_status, d.last_status_msg, d.last_deployed_at,
		d.created_at, d.updated_at
	FROM deployments d
	LEFT JOIN hosts h ON h.id = d.host_id
`

// GetDeployment 根据 id（string，实例标识）返回 *Deployment 和查询错误。
// 单次只读查询后再解析项目，无需写锁。无法核实目标时返回 ErrNotFound，禁止以占位名称控制服务。
func (s *Store) GetDeployment(id string) (*Deployment, error) {
	row := s.db.QueryRow(deploymentSelectSQL+` WHERE d.id=?`, id)
	d, err := s.scanDeployment(row)
	if err != nil {
		return nil, err
	}
	// 执行入口仍须解析出真实项目。列表可以降级展示，控制、发布和配置写入不能猜测目标。
	if !s.fillProject(d, map[string]*Project{}) {
		return nil, ErrNotFound
	}
	return d, nil
}

// ListDeployments 按 projectID 和 hostID（string，空值表示不限）返回 []Deployment 和查询错误。
// 主库单连接，先关闭游标再解析可选项目。只读快照无需写锁，解析失败仍保留运维线索。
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
	// Ordered by project name in Go below (projects live in the projects module).
	query += " ORDER BY CASE WHEN d.host_id = '__local__' THEN 0 ELSE 1 END ASC, COALESCE(h.name, '') ASC, d.instance_name ASC, d.created_at ASC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	all := make([]Deployment, 0)
	for rows.Next() {
		d, err := s.scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	cache := map[string]*Project{}
	for i := range all {
		if !s.fillProject(&all[i], cache) {
			// 不从私有项目表补信息，也不伪造可执行的项目标识。名称只取部署自己保存的字段。
			all[i].ProjectName = "项目不可用 · " + cmp.Or(all[i].ServiceName, all[i].ID)
		}
	}
	// 比较两个下标（int）的展示名称，返回是否排在前方，无异常。保留同名实例在查询中的次序。
	sort.SliceStable(all, func(i, j int) bool { return all[i].ProjectName < all[j].ProjectName })
	return all, nil
}

// scanDeployment 从 sc（scanner，单行或游标）解码部署，返回实例、未找到或配置读取错误。
// 只使用当前查询快照，不另取连接或加锁。解密失败必须阻断执行和编辑，避免空凭据覆盖原值。
func (s *Store) scanDeployment(sc scanner) (*Deployment, error) {
	var d Deployment
	var envJSON, cfgJSON, sharedDirsJSON, sharedPathsJSON, dockerJSON, caddyJSON string
	var autoStart, caddyEnabled, hostRebooted int
	var lastDeployed sql.NullTime

	err := sc.Scan(
		&d.ID, &d.ProjectID, &d.HostID, &d.InstanceName,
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
	if !sealjson.ReadLegacy(s.cipher, envJSON, &d.EnvVars) ||
		!sealjson.ReadLegacy(s.cipher, cfgJSON, &d.ConfigFiles) ||
		!sealjson.ReadLegacy(s.cipher, caddyJSON, &d.CaddyConfig) {
		return nil, errors.New("无法读取部署凭据，已停止操作")
	}
	_ = json.Unmarshal([]byte(sharedDirsJSON), &d.SharedDirs)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &d.SharedPaths)
	_ = json.Unmarshal([]byte(dockerJSON), &d.DockerConfig)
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

// CreateRelease 以 r（Release）登记一次执行意图，返回带标识和开始时间的记录或插入错误。
// 单条插入由主键保证唯一，无需额外锁。尚未解析的产物与目录保持空值，执行流水仅留本机。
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
