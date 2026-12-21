package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/sealjson"
)

// DeploymentSyncRow holds portable deployment configuration and last deployed release metadata.
// Machine-local fields (local_service_id, runtime_status, last_status_msg) and __local__ deployments
// are strictly excluded. EnvVars, ConfigFiles, and CaddyConfig.BasicAuthPass are gated by sync_credentials.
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
	sealjson.Unmarshal(s.cipher, envJSON, &r.EnvVars)
	sealjson.Unmarshal(s.cipher, cfgJSON, &r.ConfigFiles)
	_ = json.Unmarshal([]byte(sharedDirsJSON), &r.SharedDirs)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &r.SharedPaths)
	_ = json.Unmarshal([]byte(dockerJSON), &r.DockerConfig)
	sealjson.Unmarshal(s.cipher, caddyJSON, &r.CaddyConfig)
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

// ListDeploymentsForSync returns every non-local deployment instance with portable fields.
func (s *Store) ListDeploymentsForSync() ([]DeploymentSyncRow, error) {
	rows, err := s.db.Query(`SELECT ` + deploymentSyncCols + ` FROM deployments WHERE host_id <> '__local__' ORDER BY created_at ASC, id ASC`)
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

// GetDeploymentForSync returns one non-local deployment's portable sync row.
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

// SyncUpsertDeployment inserts or updates a remote deployment instance from sync/restore without emitting to outbox.
// - __local__ deployments are strictly ignored.
// - Returns ErrNotFound if the parent project does not exist locally yet.
// - Local runtime fields (local_service_id, runtime_status, last_status_msg) are never overwritten (new rows start unknown).
// - When includeSecrets is false, existing local env_vars, config_files, and caddy_config.basic_auth_pass are preserved.
func (s *Store) SyncUpsertDeployment(r DeploymentSyncRow, includeSecrets bool) error {
	if IsLocalHostID(r.HostID) {
		return nil
	}
	if _, err := s.getProject(r.ProjectID); err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	existing, _ := s.GetDeploymentForSync(r.ID)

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
			envVars = existing.EnvVars
			configFiles = existing.ConfigFiles
			caddyCfg.BasicAuthPass = existing.CaddyConfig.BasicAuthPass
		} else {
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

	_, err = s.db.Exec(`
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

// SyncDeleteDeployment deletes a deployment instance from sync without emitting to outbox.
func (s *Store) SyncDeleteDeployment(id string) error {
	_, err := s.db.Exec(`DELETE FROM deployments WHERE id=?`, id)
	return err
}
