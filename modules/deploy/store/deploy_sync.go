// 部署实例的便携存储投影与远端合入。运行态、本机服务和本机部署不属于多端数据。
package deploystore

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dashbord/modules/hostkit/sealjson"
)

// DeploymentSyncRow 仅携带配置与最近发布元数据。构建参数、环境变量、配置文件和认证信息受凭据开关控制。
type DeploymentSyncRow struct {
	// 空指针来自未支持环境的旧端，不能覆盖已确认的分配。非空的空串表示用户主动解除。
	EnvironmentID      *string          `json:"environment_id,omitempty"`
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
	// 当前确认版本只共享内容标识，异机不能借此推断本地存在文件或获得执行权。
	CurrentArtifactSHA256 string     `json:"current_artifact_sha256,omitempty"`
	CurrentRelease        string     `json:"current_release"`
	LastDeployedAt        *time.Time `json:"last_deployed_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

const deploymentSyncCols = `id, project_id, host_id, instance_name, remote_dir, process_mode,
	service_name, exec_start, run_user, auto_start, env_vars_json, config_files_json,
	shared_dirs_json, shared_paths_json, docker_config_json,
	legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
	health_check_type, health_check_target, health_check_timeout,
	caddy_enabled, caddy_config_json, current_release, last_deployed_at, created_at, environment_id,current_artifact_sha256`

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
		&caddyEnabled, &caddyJSON, &r.CurrentRelease, &lastDeployed, &r.CreatedAt, &r.EnvironmentID, &r.CurrentArtifactSHA256,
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
	return s.deploymentForSync(s.db, id)
}

// deploymentForSync 接收 src（removalReader，数据库或当前裁决事务）、id（string，实例标识）。
// 返回便携配置或查询错误。单条只读查询在裁决时复用事务，防止判定完成后另一写入替换原件。
func (s *Store) deploymentForSync(src removalReader, id string) (*DeploymentSyncRow, error) {
	r, err := s.scanDeploymentSyncRow(src.QueryRow(`SELECT `+deploymentSyncCols+` FROM deployments WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	if IsLocalHostID(r.HostID) {
		return nil, ErrNotFound
	}
	return r, nil
}

// validPortableReference 接收 id（string，跨设备稳定标识），返回能否原样用于存储与消息寻址，无错误。
// 旧设备可能使用非 UUID 标识。只拒绝空值、控制字符和需要修剪的别名，不能静默修正后覆盖另一个实体。
func validPortableReference(id string) bool {
	return id != "" && utf8.ValidString(id) && strings.TrimSpace(id) == id && strings.IndexFunc(id, unicode.IsControl) < 0
}

// validPortableInstance 接收 id（string，实例标识），返回是否属于部署实例的同步命名空间，无错误。
// 环境与实例共用兼容通道，冲突处理和删除也必须排除环境键，避免把同一条出站登记交给不同所有者。
func validPortableInstance(id string) bool {
	return validPortableReference(id) && !validEnvironmentID(id)
}

// SyncUpsertDeployment 接受 r（DeploymentSyncRow，远端配置）和 includeSecrets（bool，凭据权限）。
// 返回读取、加密或写入错误。远端弱引用允许项目稍后出现，保留其稳定 ID，不触发本机服务和出站。
// 查询旧凭据和写入共用事务，防止并发编辑的本机值被旧快照覆盖。
func (s *Store) SyncUpsertDeployment(r DeploymentSyncRow, includeSecrets bool) error {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 在同一事务检查本机待办，避免旧合入越过配置提交与账本标脏之间的窗口。
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	if err := s.upsertDeployment(tx, r, includeSecrets); err != nil {
		return err
	}
	return tx.Commit()
}

// upsertDeployment 在 tx（*sql.Tx）中合入 r（DeploymentSyncRow），includeSecrets（bool）决定是否接受远端凭据。
// 返回缺失标识、冲突或数据库错误。必须检查原行归属，避免远端构造相同标识覆盖本机进程配置。
func (s *Store) upsertDeployment(tx *sql.Tx, r DeploymentSyncRow, includeSecrets bool) error {
	if !validPortableInstance(r.ID) || !validPortableReference(r.HostID) || IsLocalHostID(r.HostID) {
		return errors.New("无效的远端部署目标")
	}
	if !validPortableReference(r.ProjectID) {
		return errors.New("部署记录缺少项目标识")
	}
	existing, err := s.scanDeploymentSyncRow(tx.QueryRow("SELECT "+deploymentSyncCols+" FROM deployments WHERE id=?", r.ID))
	if existing != nil && IsLocalHostID(existing.HostID) {
		return errors.New("部署标识与本机实例冲突")
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	// 本机编辑不允许更换实例的项目与主机。同步和恢复同样不能把历史回执及保留的本机凭据交给另一目标。
	// 只核对本模块已保存的稳定标识，首次合入仍允许项目、主机档案按任意顺序到达。
	if existing != nil && (existing.ProjectID != r.ProjectID || existing.HostID != r.HostID) {
		return errors.New("部署标识已属于其他项目或主机，请核对实例来源")
	}
	if !validCurrentDigest(r.CurrentRelease, r.CurrentArtifactSHA256) {
		return errors.New("部署版本或产物摘要无效")
	}
	if r.EnvironmentID != nil && *r.EnvironmentID != "" && !validEnvironmentID(*r.EnvironmentID) {
		return errEnvironmentChanged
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

	// 恢复或接收后必须重新巡检，不能用本机先前的运行说明证明新配置已经生效。
	// 旧设备没有摘要时只在同一目录、同一版本下沿用已有摘要，不把不同站点的同名目录视为同一制品。
	_, err = tx.Exec(`
		INSERT INTO deployments (
			id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
			run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
			legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
			health_check_type, health_check_target, health_check_timeout,
			caddy_enabled, caddy_config_json, local_service_id, current_release, runtime_status, last_status_msg,
			last_deployed_at, created_at, updated_at, environment_id,current_artifact_sha256
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, 'unknown', '', ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			environment_id=COALESCE(excluded.environment_id,deployments.environment_id),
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
			runtime_status='unknown',last_status_msg='',
			current_artifact_sha256=CASE WHEN excluded.current_artifact_sha256='' AND deployments.current_release=excluded.current_release
    AND deployments.remote_dir=excluded.remote_dir
    THEN deployments.current_artifact_sha256 ELSE excluded.current_artifact_sha256 END,
   current_release=excluded.current_release, last_deployed_at=excluded.last_deployed_at,
			updated_at=excluded.updated_at
	`, r.ID, r.ProjectID, r.HostID, strings.TrimSpace(r.InstanceName), strings.TrimSpace(r.RemoteDir),
		r.ProcessMode, strings.TrimSpace(r.ServiceName), r.ExecStart, strings.TrimSpace(r.RunUser), boolToInt(r.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		r.LegacyCheckCmd, r.LegacyStartCmd, r.LegacyStopCmd, r.LegacyLogPath,
		r.HealthCheckType, r.HealthCheckTarget, r.HealthCheckTimeout,
		boolToInt(r.CaddyEnabled), caddyEnc, r.CurrentRelease, lastDeployed, r.CreatedAt.UTC(), now, r.EnvironmentID, r.CurrentArtifactSHA256)
	return err
}

// SyncDeleteDeployment 接收 id（string，实例标识），返回待登记或数据库错误。
// 只处理远端实例。事务内复核本机待办，避免检查结束后出现本机编辑却仍按原基线删除。
func (s *Store) SyncDeleteDeployment(id string) error {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	if err = deleteSyncedDeployment(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// deleteSyncedDeployment 接收 tx（*sql.Tx，已核对待办的事务）和 id（string，远端实例标识），返回删除错误。
// 仅在当前合入事务内移除远端目标，同标识本机实例保留。重复墓碑允许命中零行。
func deleteSyncedDeployment(tx *sql.Tx, id string) error {
	if !validPortableInstance(id) {
		return errors.New("无效的部署同步标识")
	}
	_, err := tx.Exec("DELETE FROM deployments WHERE id=? AND trim(host_id)<>?", id, LocalHostID)
	return err
}

// validCurrentDigest 接收 version（已确认版本）、digest（SHA-256 字符串），返回格式是否有效，无异常。
// 旧版和无归档交付允许缺失摘要。有摘要时必须能关联实际版本，禁止把未知数据当作包体来源。
func validCurrentDigest(version, digest string) bool {
	// 无摘要的旧端同样只能提交单个版本目录名，避免把路径或控制字符带入巡检与后续发布。
	if version == "." || version == ".." || version != "" && !validPortableReference(version) || strings.ContainsAny(version, "/\\") {
		return false
	}
	if digest == "" {
		return true
	}
	if version == "" || len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
