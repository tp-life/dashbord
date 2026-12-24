package deploystore

import (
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

func (s *Store) CreateDeployment(d Deployment) (*Deployment, error) {
	proj, err := s.getProject(d.ProjectID)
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

// PurgeProjectDeployments drops a deleted project's deployments and build artifacts
// (projects.deleted). Remote deployments sync inside the projects module: their tombstones are
// recorded only for a deletion made on this device; for a remote tombstone (fromSync) each device
// purges its own copy.
func (s *Store) PurgeProjectDeployments(projectID string, fromSync bool) error {
	if projectID == "" {
		return nil
	}
	var depIDs []string
	if !fromSync {
		rows, err := s.db.Query(`SELECT id FROM deployments WHERE project_id=? AND host_id<>?`, projectID, LocalHostID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				depIDs = append(depIDs, id)
			}
		}
		_ = rows.Close()
	}
	if _, err := s.db.Exec(`DELETE FROM deployments WHERE project_id=?`, projectID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM artifacts WHERE project_id=?`, projectID); err != nil {
		return err
	}
	for _, id := range depIDs {
		s.recordSyncChange(SyncModProjects, "deployment", id, true)
	}
	return nil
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

func (s *Store) GetDeployment(id string) (*Deployment, error) {
	row := s.db.QueryRow(deploymentSelectSQL+` WHERE d.id=?`, id)
	d, err := s.scanDeployment(row)
	if err != nil {
		return nil, err
	}
	// Deployments of a project that no longer exists are hidden (the former projects JOIN).
	if !s.fillProject(d, map[string]*Project{}) {
		return nil, ErrNotFound
	}
	return d, nil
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
	out := make([]Deployment, 0, len(all))
	for i := range all {
		if s.fillProject(&all[i], cache) {
			out = append(out, all[i])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ProjectName < out[j].ProjectName })
	return out, nil
}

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
	sealjson.Unmarshal(s.cipher, envJSON, &d.EnvVars)
	sealjson.Unmarshal(s.cipher, cfgJSON, &d.ConfigFiles)
	_ = json.Unmarshal([]byte(sharedDirsJSON), &d.SharedDirs)
	_ = json.Unmarshal([]byte(sharedPathsJSON), &d.SharedPaths)
	_ = json.Unmarshal([]byte(dockerJSON), &d.DockerConfig)
	sealjson.Unmarshal(s.cipher, caddyJSON, &d.CaddyConfig)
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
