// 部署实例的便携存储投影与远端合入。运行态、本机服务和本机部署不属于多端数据。
package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/hostkit/sealjson"
)

// DeploymentSyncRow 仅携带配置与最近发布元数据。构建参数、环境变量、配置文件和认证信息受凭据开关控制。
type DeploymentSyncRow struct {
	ID                 string           `json:"id"`
	ProjectID          string           `json:"project_id"`
	HostID             string           `json:"host_id"`
	InstanceName       string           `json:"instance_name"`
	RemoteDir          string           `json:"remote_dir"`
	ProcessMode        string           `json:"process_mode"`
	ServiceName        string           `json:"service_name"`
	ExecStart          string           `json:"exec_start"`
	RunUser            string           `json:"run_user"`
	AutoStart          bool             `json:"auto_start"`
	EnvVars            []EnvVar         `json:"env_vars,omitempty"`
	ConfigFiles        []ConfigFile     `json:"config_files,omitempty"`
	SharedDirs         []string         `json:"shared_dirs"`
	SharedPaths        []SharedPathRule `json:"shared_paths,omitempty"`
	DockerConfig       DockerConfig     `json:"docker_config"`
	LegacyCheckCmd     string           `json:"legacy_check_cmd"`
	LegacyStartCmd     string           `json:"legacy_start_cmd"`
	LegacyStopCmd      string           `json:"legacy_stop_cmd"`
	LegacyLogPath      string           `json:"legacy_log_path"`
	HealthCheckType    string           `json:"health_check_type"`
	HealthCheckTarget  string           `json:"health_check_target"`
	HealthCheckTimeout int              `json:"health_check_timeout"`
	CaddyEnabled       bool             `json:"caddy_enabled"`
	CaddyConfig        CaddyConfig      `json:"caddy_config"`
	CurrentRelease     string           `json:"current_release"`
	LastDeployedAt     *time.Time       `json:"last_deployed_at,omitempty"`
	CreatedAt          time.Time        `json:"created_at"`
}

const deploymentSyncCols = `id, project_id, host_id, instance_name, remote_dir, process_mode,
	service_name, exec_start, run_user, auto_start, env_vars_json, config_files_json,
	shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, current_release, last_deployed_at, created_at`

// scanDeploymentSyncRow 接受游标 sc（scanner），返回规范化实例。缺失、解密或解析失败均需报告，防止空配置覆盖已有凭据。
func (s *Store) scanDeploymentSyncRow(sc scanner) (*DeploymentSyncRow, error) {
	var r DeploymentSyncRow
	var autoStart, caddyEnabled int
	var envJSON, cfgJSON, sharedDirsJSON, sharedPathsJSON, dockerJSON, caddyJSON string
	var lastDeployed sql.NullTime
	err := sc.Scan(
		&r.ID, &r.ProjectID, &r.HostID, &r.InstanceName, &r.RemoteDir, &r.ProcessMode,
		&r.ServiceName, &r.ExecStart, &r.RunUser, &autoStart, &envJSON, &cfgJSON,
		&sharedDirsJSON, &sharedPathsJSON, &dockerJSON,
		&r.LegacyCheckCmd, &r.LegacyStartCmd, &r.LegacyStopCmd, &r.LegacyLogPath,
		&r.HealthCheckType, &r.HealthCheckTarget, &r.HealthCheckTimeout,
		&caddyEnabled, &caddyJSON, &r.CurrentRelease, &lastDeployed, &r.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.AutoStart = autoStart == 1
	r.CaddyEnabled = caddyEnabled == 1
	if lastDeployed.Valid {
		t := lastDeployed.Time.UTC()
		r.LastDeployedAt = &t
	}
	if !sealjson.ReadLegacy(s.cipher, envJSON, &r.EnvVars) || !sealjson.ReadLegacy(s.cipher, cfgJSON, &r.ConfigFiles) || !sealjson.ReadLegacy(s.cipher, caddyJSON, &r.CaddyConfig) {
		return nil, errors.New("无法读取部署凭据，已停止同步")
	}
	if json.Unmarshal([]byte(sharedDirsJSON), &r.SharedDirs) != nil || json.Unmarshal([]byte(sharedPathsJSON), &r.SharedPaths) != nil || json.Unmarshal([]byte(dockerJSON), &r.DockerConfig) != nil {
		return nil, errors.New("无法解析部署配置，已停止同步")
	}
	if r.EnvVars == nil {
		r.EnvVars = []EnvVar{}
	}
	if r.ConfigFiles == nil {
		r.ConfigFiles = []ConfigFile{}
	}
	r.SharedDirs = NormalizeSharedDirs(r.SharedDirs)
	r.SharedPaths = NormalizeSharedPaths(r.SharedPaths)
	normalizeDockerConfig(&r.DockerConfig)
	if r.CaddyConfig.Upstreams == nil {
		r.CaddyConfig.Upstreams = []CaddyUpstream{}
	}
	if r.CaddyConfig.CustomHeaders == nil {
		r.CaddyConfig.CustomHeaders = []CaddyHeader{}
	}
	return &r, nil
}

// ListDeploymentsForSync 无参数，单次只读查询返回远端实例配置及查询或解码错误，遍历结束即释放连接。
func (s *Store) ListDeploymentsForSync() ([]DeploymentSyncRow, error) {
	return s.deploymentRowsForSync(s.db)
}

// deploymentRows 只暴露列表读取，允许恢复时使用同一个 SQLite 事务检查本机版本。
type deploymentRows interface {
	Query(string, ...any) (*sql.Rows, error)
}

// deploymentRowsForSync 接收 db（连接池或当前写事务），返回全部远端实例或查询、解码错误。
// 只读便携字段，本机实例不参与比较，也不会因本机运行状态变化而中止恢复。
func (s *Store) deploymentRowsForSync(db deploymentRows) ([]DeploymentSyncRow, error) {
	rows, err := db.Query(`SELECT ` + deploymentSyncCols + ` FROM deployments WHERE trim(host_id) <> '__local__' ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DeploymentSyncRow, 0)
	for rows.Next() {
		r, err := s.scanDeploymentSyncRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetDeploymentForSync 按 id（string）只读查询一条记录，无额外锁。返回可同步实例，缺失、本机实例及解码失败均返回错误。
func (s *Store) GetDeploymentForSync(id string) (*DeploymentSyncRow, error) {
	r, err := s.scanDeploymentSyncRow(s.db.QueryRow(`SELECT `+deploymentSyncCols+` FROM deployments WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	if IsLocalHostID(r.HostID) {
		return nil, ErrNotFound
	}
	return r, nil
}

// SyncUpsertDeployment 接受 r（DeploymentSyncRow，远端配置）和 includeSecrets（bool，凭据权限）。
// 返回读取、加密或写入错误。远端弱引用允许项目稍后出现，保留其稳定 ID，不触发本机服务和出站。
// 查询旧凭据和写入共用事务，防止并发编辑的本机值被旧快照覆盖。
func (s *Store) SyncUpsertDeployment(r DeploymentSyncRow, includeSecrets bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.upsertDeployment(tx, r, includeSecrets); err != nil {
		return err
	}
	return tx.Commit()
}

// upsertDeployment 在 tx（*sql.Tx）中合入 r（DeploymentSyncRow），includeSecrets（bool）决定是否接受远端凭据。
// 返回缺失标识、冲突或数据库错误。必须检查原行归属，避免远端构造相同标识覆盖本机进程配置。
func (s *Store) upsertDeployment(tx *sql.Tx, r DeploymentSyncRow, includeSecrets bool) error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.HostID) == "" || IsLocalHostID(r.HostID) {
		return errors.New("无效的远端部署目标")
	}
	if strings.TrimSpace(r.ProjectID) == "" {
		return errors.New("部署记录缺少项目标识")
	}
	existing, err := s.scanDeploymentSyncRow(tx.QueryRow("SELECT "+deploymentSyncCols+" FROM deployments WHERE id=?", r.ID))
	if existing != nil && IsLocalHostID(existing.HostID) {
		return errors.New("部署标识与本机实例冲突")
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	if r.HealthCheckType == "" {
		r.HealthCheckType = "none"
	}
	if r.HealthCheckTimeout <= 0 {
		r.HealthCheckTimeout = 15
	}
	r.SharedDirs = NormalizeSharedDirs(r.SharedDirs)
	r.SharedPaths = NormalizeSharedPaths(r.SharedPaths)
	normalizeDockerConfig(&r.DockerConfig)
	if r.CaddyConfig.Upstreams == nil {
		r.CaddyConfig.Upstreams = []CaddyUpstream{}
	}
	if r.CaddyConfig.CustomHeaders == nil {
		r.CaddyConfig.CustomHeaders = []CaddyHeader{}
	}

	envVars := r.EnvVars
	configFiles := r.ConfigFiles
	caddyCfg := r.CaddyConfig
	if !includeSecrets {
		if existing != nil {
			r.DockerConfig.BuildArgs = existing.DockerConfig.BuildArgs
			envVars = existing.EnvVars
			configFiles = existing.ConfigFiles
			caddyCfg.BasicAuthPass = existing.CaddyConfig.BasicAuthPass
		} else {
			r.DockerConfig.BuildArgs = []EnvVar{}
			envVars = []EnvVar{}
			configFiles = []ConfigFile{}
			caddyCfg.BasicAuthPass = ""
		}
	}
	if envVars == nil {
		envVars = []EnvVar{}
	}
	if configFiles == nil {
		configFiles = []ConfigFile{}
	}
	if err := HashBasicAuthPass(&caddyCfg); err != nil {
		return err
	}

	envEnc, err := sealjson.Marshal(s.cipher, envVars)
	if err != nil {
		return err
	}
	cfgEnc, err := sealjson.Marshal(s.cipher, configFiles)
	if err != nil {
		return err
	}
	sharedDirsJSON, _ := json.Marshal(r.SharedDirs)
	sharedPathsJSON, _ := json.Marshal(r.SharedPaths)
	dockerJSON, _ := json.Marshal(r.DockerConfig)
	caddyEnc, err := sealjson.Marshal(s.cipher, caddyCfg)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	var lastDeployed any
	if r.LastDeployedAt != nil && !r.LastDeployedAt.IsZero() {
		lastDeployed = r.LastDeployedAt.UTC()
	}

	_, err = tx.Exec(`
		INSERT INTO deployments (
			id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
			run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
			legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
			health_check_type, health_check_target, health_check_timeout,
			caddy_enabled, caddy_config_json, local_service_id, current_release, runtime_status, last_status_msg,
			last_deployed_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, 'unknown', '', ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, host_id=excluded.host_id,
			instance_name=excluded.instance_name, remote_dir=excluded.remote_dir,
			process_mode=excluded.process_mode, service_name=excluded.service_name,
			exec_start=excluded.exec_start, run_user=excluded.run_user, auto_start=excluded.auto_start,
			env_vars_json=excluded.env_vars_json, config_files_json=excluded.config_files_json,
			shared_dirs_json=excluded.shared_dirs_json, shared_paths_json=excluded.shared_paths_json,
			docker_config_json=excluded.docker_config_json,
			legacy_check_cmd=excluded.legacy_check_cmd, legacy_start_cmd=excluded.legacy_start_cmd,
			legacy_stop_cmd=excluded.legacy_stop_cmd, legacy_log_path=excluded.legacy_log_path,
			health_check_type=excluded.health_check_type, health_check_target=excluded.health_check_target,
			health_check_timeout=excluded.health_check_timeout,
			caddy_enabled=excluded.caddy_enabled, caddy_config_json=excluded.caddy_config_json,
			current_release=excluded.current_release, last_deployed_at=excluded.last_deployed_at,
			updated_at=excluded.updated_at
	`, r.ID, r.ProjectID, r.HostID, strings.TrimSpace(r.InstanceName), strings.TrimSpace(r.RemoteDir),
		r.ProcessMode, strings.TrimSpace(r.ServiceName), r.ExecStart, strings.TrimSpace(r.RunUser), boolToInt(r.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		r.LegacyCheckCmd, r.LegacyStartCmd, r.LegacyStopCmd, r.LegacyLogPath,
		r.HealthCheckType, r.HealthCheckTarget, r.HealthCheckTimeout,
		boolToInt(r.CaddyEnabled), caddyEnc, r.CurrentRelease, lastDeployed, r.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteDeployment 按 id（string）应用墓碑，返回数据库错误。单条条件删除不触碰本机实例，无需额外锁或出站。
func (s *Store) SyncDeleteDeployment(id string) error {
	_, err := s.db.Exec(`DELETE FROM deployments WHERE id=? AND trim(host_id)<>?`, id, LocalHostID)
	return err
}
