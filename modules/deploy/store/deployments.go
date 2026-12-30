// 部署实例由部署模块持有，项目和主机按稳定标识解析，查询时投影关联可用性。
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

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/hostkit/sealjson"
)

// CreateDeployment 接收 d（实例配置），返回新实例或校验、存储错误。单条插入由数据库保证原子性。
func (s *Store) CreateDeployment(d Deployment) (*Deployment, error) {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return nil, windowErr
	}
	defer finishOperation()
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

	// 校验与写入之间可能收到主机墓碑。用同一条写语句重新确认目标，不给本机新增悬空实例。
	// 虚拟本机不在 hosts 表中，始终通过本机部署通道处理。
	result, err := s.db.Exec(`
		INSERT INTO deployments (
			id, project_id, host_id, instance_name, remote_dir, process_mode, service_name, exec_start,
			run_user, auto_start, env_vars_json, config_files_json, shared_dirs_json, shared_paths_json, docker_config_json,
			legacy_check_cmd, legacy_start_cmd, legacy_stop_cmd, legacy_log_path,
			health_check_type, health_check_target, health_check_timeout,
			caddy_enabled, caddy_config_json, local_service_id, created_at, updated_at, sync_pending_at
		) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CASE WHEN ? THEN NULL ELSE ? END WHERE ? OR EXISTS(SELECT 1 FROM hosts WHERE id=?)
	`, d.ID, d.ProjectID, d.HostID, d.InstanceName, strings.TrimSpace(d.RemoteDir), d.ProcessMode,
		strings.TrimSpace(d.ServiceName), d.ExecStart, strings.TrimSpace(d.RunUser), boolToInt(d.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		d.LegacyCheckCmd, d.LegacyStartCmd, d.LegacyStopCmd, d.LegacyLogPath,
		d.HealthCheckType, d.HealthCheckTarget, d.HealthCheckTimeout,
		boolToInt(d.CaddyEnabled), caddyEnc, strings.TrimSpace(d.LocalServiceID), now, now, isLocal, now, isLocal, d.HostID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errors.New("目标机器已移除，未创建部署实例")
	}
	return s.committedDeployment(d.ID, d.ProjectID, d.HostID, now)
}

// committedDeployment 接收 id、projectID、hostID（string，提交的实例和关联）与 at（time.Time，配置提交版本）。
// 返回已确认的实例或回读冲突。只在提交后登记，本机实例不出站。不能将后来发生的改绑当成本次保存的回执。
// 回读失败时只返回本次条件撤回需要的身份，供批量创建按版本补偿，禁止把另一版本用于后续远端动作。
func (s *Store) committedDeployment(id, projectID, hostID string, at time.Time) (*Deployment, error) {
	var pending bool
	if !IsLocalHostID(hostID) {
		pending = s.registerDeployment(id, at) != nil
	}
	current, err := s.GetDeployment(id)
	if err != nil || current.HostID != hostID || current.ProjectID != projectID || !current.UpdatedAt.Equal(at) {
		return &Deployment{ID: id, HostID: hostID, ProjectID: projectID, UpdatedAt: at, SyncPending: pending}, ErrDeploymentReceipt
	}
	return current, nil
}

// ErrDeploymentReceipt 说明本次配置落库后无法确认当前版本。请求方须先刷新，不能自动重放。
var ErrDeploymentReceipt = errors.New("实例配置已写入，但无法确认当前版本，请刷新核对后再操作")

// normalizeCaddyConfig 接收 processMode（string，运行方式）、caddyEnabled（bool，是否开启站点）与 cfg（*CaddyConfig，配置）。
// 无返回值或错误。原始片段与空配置直接保留，仅在静态站点缺少明确规则时补默认值。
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

// ErrDeploymentChanged 表示提交的配置版本或归属过期，客户端应保留表单并重新核对。
var ErrDeploymentChanged = errors.New("实例配置或关联已变化，请刷新后重新编辑")

// UpdateDeployment 接收 id（string，实例标识）和 d（Deployment，新配置），返回更新后的实例或关联、加密、写入错误。
// 编辑不能把旧表单中的环境变量发送到同步后改变的机器或项目，写入点在同一语句核对两个标识。
func (s *Store) UpdateDeployment(id string, d Deployment) (*Deployment, error) {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return nil, windowErr
	}
	defer finishOperation()
	existing, err := s.GetDeployment(id)
	if err != nil {
		return nil, err
	}
	if existing.HostMissing {
		return nil, errors.New("原机器记录缺失，请先恢复机器")
	}
	if _, err := s.GetHost(existing.HostID); err != nil {
		return nil, err
	}
	// 新版表单携带读取时的版本。旧调用未携带时间时仍用本次读取的版本保护最后一次写入。
	if (!d.UpdatedAt.IsZero() && !d.UpdatedAt.Equal(existing.UpdatedAt)) || (d.HostID != "" && d.HostID != existing.HostID) || (d.ProjectID != "" && d.ProjectID != existing.ProjectID) {
		return nil, ErrDeploymentChanged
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

	result, err := s.db.Exec(`
		UPDATE deployments SET
			instance_name=?, remote_dir=?, process_mode=?, service_name=?, exec_start=?, run_user=?, auto_start=?,
			env_vars_json=?, config_files_json=?, shared_dirs_json=?, shared_paths_json=?, docker_config_json=?,
			legacy_check_cmd=?, legacy_start_cmd=?, legacy_stop_cmd=?, legacy_log_path=?,
			health_check_type=?, health_check_target=?, health_check_timeout=?,
			caddy_enabled=?, caddy_config_json=?, updated_at=?,
            sync_pending_at=CASE WHEN trim(host_id)=? THEN NULL ELSE ? END
        WHERE id=? AND host_id=? AND project_id=? AND updated_at=?
          AND (trim(host_id)=? OR EXISTS (SELECT 1 FROM hosts WHERE id=deployments.host_id))
	`, strings.TrimSpace(d.InstanceName), strings.TrimSpace(d.RemoteDir), d.ProcessMode, strings.TrimSpace(d.ServiceName),
		d.ExecStart, strings.TrimSpace(d.RunUser), boolToInt(d.AutoStart),
		envEnc, cfgEnc, string(sharedDirsJSON), string(sharedPathsJSON), string(dockerJSON),
		d.LegacyCheckCmd, d.LegacyStartCmd, d.LegacyStopCmd, d.LegacyLogPath,
		d.HealthCheckType, d.HealthCheckTarget, d.HealthCheckTimeout,
		boolToInt(d.CaddyEnabled), caddyEnc, now, LocalHostID, now, id, existing.HostID, existing.ProjectID, existing.UpdatedAt, LocalHostID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, ErrDeploymentChanged
	}
	return s.committedDeployment(id, existing.ProjectID, existing.HostID, now)
}

// BindLocalService 兼容按 id、previous、next（三个字符串，实例、旧服务和新服务）调用的绑定入口。
// 返回读取或条件写入错误。读写之间不持锁，最终写入仍要核对读取到的配置版本与调用方提供的旧绑定。
func (s *Store) BindLocalService(id, previous, next string) error {
	dep, err := s.GetDeployment(id)
	if err != nil {
		return err
	}
	if dep.LocalServiceID != previous {
		return ErrDeploymentChanged
	}
	return s.UpdateLocalProcess(dep, next, dep.AutoStart)
}

// UpdateLocalProcess 接收 dep（*Deployment，本次操作独占的实例副本）、serviceID（string，绑定标识）与 autoStart（bool，自启意图）。
// 成功时将已提交的版本回填到副本，失败返回恢复占用、版本冲突或存储错误。设备专属的进程绑定与自启不进入同步或备份。
func (s *Store) UpdateLocalProcess(dep *Deployment, serviceID string, autoStart bool) error {
	if dep == nil || dep.HostID != LocalHostID || dep.ProcessMode != "process" {
		return ErrDeploymentChanged
	}
	finish, err := s.BeginDeploymentOperation()
	if err != nil {
		return err
	}
	defer finish()
	// 进程控制调用期间不能持有 SQLite 写锁。用一条语句核对原项目、绑定、配置和发布版本，
	// 防止把旧进程的回执写到新目标。直接传递此次写入的时间，重新按标识读取可能误用并发编辑的版本。
	now := time.Now().UTC()
	result, err := s.db.Exec(`UPDATE deployments SET local_service_id=?, auto_start=?, updated_at=?
 WHERE id=? AND project_id=? AND host_id=? AND process_mode='process' AND local_service_id=?
 AND updated_at=? AND current_release=?`, serviceID, boolToInt(autoStart), now, dep.ID, dep.ProjectID,
		LocalHostID, dep.LocalServiceID, dep.UpdatedAt, dep.CurrentRelease)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDeploymentChanged
	}
	dep.LocalServiceID, dep.AutoStart, dep.UpdatedAt = serviceID, autoStart, now
	return nil
}

// SetDeploymentAutoStart 接收 id（string，实例标识）和 autoStart（bool，自启设置），返回更新或登记错误。
// 单条语句同时写入配置和待办，返回本次变更归属。本机进程规格只在当前设备生效。
func (s *Store) SetDeploymentAutoStart(id string, autoStart bool) error {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	now := time.Now().UTC()
	var hostID string
	err := s.db.QueryRow(`UPDATE deployments SET auto_start=?,updated_at=?,
        sync_pending_at=CASE WHEN trim(host_id)=? THEN NULL ELSE ? END WHERE id=? RETURNING host_id`,
		boolToInt(autoStart), now, LocalHostID, now, id).Scan(&hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || IsLocalHostID(hostID) {
		return err
	}
	return s.registerDeployment(id, now)
}

// UpdateDeploymentRuntime 接收 id、currentRelease、status、statusMsg（string，标识、版本与探活结果）及 deployedNow（bool，是否确认部署）。
// 返回写入或登记错误。探活只更改本机状态，不推进配置版本，否则巡检会让用户手中的删除和编辑确认不断失效。
func (s *Store) UpdateDeploymentRuntime(id, currentRelease, status, statusMsg string, deployedNow bool) error {
	if !deployedNow && currentRelease == "" {
		_, err := s.db.Exec("UPDATE deployments SET runtime_status=?,last_status_msg=? WHERE id=?", status, statusMsg, id)
		return err
	}
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	// 当前版本是便携字段，单条更新绑定待办和目标。只有实际发布才改写最近部署时间。
	now := time.Now().UTC()
	var hostID string
	err := s.db.QueryRow(`UPDATE deployments SET current_artifact_sha256=CASE WHEN current_release=? THEN current_artifact_sha256 ELSE '' END,current_release=?,runtime_status=?,last_status_msg=?,
        last_deployed_at=CASE WHEN ? THEN ? ELSE last_deployed_at END,updated_at=?,
        sync_pending_at=CASE WHEN trim(host_id)=? THEN NULL ELSE ? END WHERE id=? RETURNING host_id`,
		currentRelease, currentRelease, status, statusMsg, deployedNow, now, now, LocalHostID, now, id).Scan(&hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || IsLocalHostID(hostID) {
		return err
	}
	return s.registerDeployment(id, now)
}

// DeleteDeployment 接收 id（string，实例标识），返回关联读取、条件删除或同步登记错误。
// 直接调用同样必须保留失联实例。同步墓碑使用独立的 SyncDeleteDeployment。
func (s *Store) DeleteDeployment(id string) error {
	// 兼容入口自行取得待删快照，读取之前就要排除恢复，不能拿到旧版本后等待恢复结束再执行。
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	dep, err := s.GetDeployment(id)
	if err != nil {
		return err
	}
	return s.DeleteDeploymentIfUnchanged(*dep, false)
}

// DeleteDeploymentIfUnchanged 接收 dep（Deployment，确认时的实例快照）和 rollback（bool，是否撤回刚创建的实例）。
// 返回未找到、目标不可用、并发修改、删除或同步登记错误。远端清理可能耗时，禁止跨网络持有数据库事务。
// 用同一条语句复核版本和绑定，再返回实际删除的机器标识。批量撤回还需保证没有任何发布记录。
func (s *Store) DeleteDeploymentIfUnchanged(dep Deployment, rollback bool) error {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	id := dep.ID
	var hostID string
	// 同步实例在同一事务保存删除待办。虚拟本机从不产生跨端墓碑。
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`DELETE FROM deployments
        WHERE id=? AND project_id=? AND host_id=? AND updated_at=?
          AND (trim(host_id)=? OR EXISTS (SELECT 1 FROM hosts WHERE id=deployments.host_id))
          AND (NOT ? OR NOT EXISTS (SELECT 1 FROM releases WHERE deployment_id=deployments.id))
        RETURNING host_id`, id, dep.ProjectID, dep.HostID, dep.UpdatedAt, LocalHostID, rollback).Scan(&hostID)
	if errors.Is(err, sql.ErrNoRows) {
		// 在当前事务内确认目标是否存在，失败时连同待办一起回滚。
		err = tx.QueryRow("SELECT host_id FROM deployments WHERE id=?", id).Scan(&hostID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return errors.New("机器不可用或实例已变化，已保留部署实例和发布记录，请刷新核对")
	}
	if err != nil {
		return err
	}
	if IsLocalHostID(hostID) {
		return tx.Commit()
	}
	return s.commitRemoval(tx, "deployment", id)
}

const deploymentSelectSQL = `
	SELECT d.id, d.project_id, d.host_id, d.instance_name,
		COALESCE(h.name, ''), COALESCE(h.host, ''), COALESCE(h.status, ''), COALESCE(h.rebooted_recently, 0), h.id IS NULL,
		COALESCE(h.port,0), COALESCE(h.username,''), COALESCE(h.jump_host_id,''), COALESCE(h.via_proxy,0),
		d.remote_dir, d.process_mode, d.service_name, d.exec_start, d.run_user, d.auto_start,
		d.env_vars_json, d.config_files_json, d.shared_dirs_json, d.shared_paths_json, d.docker_config_json,
		d.legacy_check_cmd, d.legacy_start_cmd, d.legacy_stop_cmd, d.legacy_log_path,
		d.health_check_type, d.health_check_target, d.health_check_timeout,
		d.caddy_enabled, d.caddy_config_json, d.local_service_id,
		d.current_release, d.runtime_status, d.last_status_msg, d.last_deployed_at,
		d.created_at, d.updated_at, d.sync_pending_at IS NOT NULL,
		COALESCE(d.environment_id,''),COALESCE(e.name,''),COALESCE(e.risk,''),e.builtin,d.current_artifact_sha256
	FROM deployments d
	LEFT JOIN hosts h ON h.id = d.host_id
	LEFT JOIN deploy_environments e ON e.id=d.environment_id AND e.project_id=d.project_id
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
	// 项目名称在关闭行集后由授权端口补齐，同名实例沿用此处的稳定顺序。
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
	if err := rows.Close(); err != nil {
		return nil, err
	}
	cache := s.listProjectSummaries(all)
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

// listProjectSummaries 接收 all（已关闭行集的实例列表），返回仅本次列表复用的摘要。端口失败按不可用处理。
// 未装配批量端口的独立宿主沿用单项查询。已装配时把缺项也记入本次结果，避免越权重试或逐项加载敏感配置。
func (s *Store) listProjectSummaries(all []Deployment) map[string]*Project {
	cache := make(map[string]*Project)
	if s.hooks.ProjectSummaries == nil {
		return cache
	}
	var ids []string
	for i := range all {
		id := all[i].ProjectID
		if _, seen := cache[id]; seen {
			continue
		}
		cache[id] = nil
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return cache
	}
	projects, err := s.hooks.ProjectSummaries(ids)
	if err != nil {
		return cache
	}
	for _, id := range ids {
		if p := projects[id]; p != nil && p.ID == id {
			cache[id] = p
		}
	}
	return cache
}

// scanDeployment 从 sc（scanner，单行或游标）解码部署，返回实例、未找到或配置读取错误。
// 只使用当前查询快照，不另取连接或加锁。解密失败必须阻断执行和编辑，避免空凭据覆盖原值。
func (s *Store) scanDeployment(sc scanner) (*Deployment, error) {
	var d Deployment
	var envJSON, cfgJSON, sharedDirsJSON, sharedPathsJSON, dockerJSON, caddyJSON string
	var autoStart, caddyEnabled, hostRebooted int
	var lastDeployed sql.NullTime
	var builtin sql.NullString

	err := sc.Scan(
		&d.ID, &d.ProjectID, &d.HostID, &d.InstanceName,
		&d.HostName, &d.HostAddress, &d.HostStatus, &hostRebooted, &d.HostMissing,
		&d.ProbeRoute.Port, &d.ProbeRoute.Username, &d.ProbeRoute.JumpHostID, &d.ProbeRoute.ViaProxy,
		&d.RemoteDir, &d.ProcessMode, &d.ServiceName, &d.ExecStart, &d.RunUser, &autoStart,
		&envJSON, &cfgJSON, &sharedDirsJSON, &sharedPathsJSON, &dockerJSON,
		&d.LegacyCheckCmd, &d.LegacyStartCmd, &d.LegacyStopCmd, &d.LegacyLogPath,
		&d.HealthCheckType, &d.HealthCheckTarget, &d.HealthCheckTimeout,
		&caddyEnabled, &caddyJSON, &d.LocalServiceID,
		&d.CurrentRelease, &d.RuntimeStatus, &d.LastStatusMsg, &lastDeployed,
		&d.CreatedAt, &d.UpdatedAt, &d.SyncPending, &d.EnvironmentID, &d.EnvironmentName, &d.EnvironmentRisk, &builtin, &d.CurrentArtifactSHA256,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	// 同一查询中已关联的定义必须通过与同步导入相同的归属和风险校验。损坏数据保留弱引用，
	// 但不能向发布、巡检或自动恢复提供低风险证明。内置项也不能在损坏后静默回退为默认值。
	if builtin.Valid {
		row := delivery.Environment{ID: d.EnvironmentID, ProjectID: d.ProjectID, Name: d.EnvironmentName, Risk: d.EnvironmentRisk, Builtin: builtin.String}
		if validateEnvironment(row) != nil {
			d.EnvironmentName, d.EnvironmentRisk = "", ""
		}
	} else if d.EnvironmentID != "" {
		// 只有确实没有数据行时才能派生本项目的内置环境，尚未到达的自定义定义继续等待同步。
		for _, entry := range environmentDefaults(d.ProjectID) {
			if entry.ID == d.EnvironmentID {
				d.EnvironmentName, d.EnvironmentRisk = entry.Name, entry.Risk
				break
			}
		}
	}
	d.AutoStart = autoStart == 1
	d.CaddyEnabled = caddyEnabled == 1
	d.HostRebooted = hostRebooted == 1
	if IsLocalHostID(d.HostID) {
		d.HostMissing = false
		d.HostName = "本机"
		d.HostAddress = "127.0.0.1"
		d.HostStatus = "online"
		d.HostRebooted = false
	} else if d.HostMissing {
		// 主机缺席不代表进程停止。仅修改本次响应，保留最后发布版本和数据库中的巡检证据。
		d.HostName = "原机器不可用"
		d.RuntimeStatus = "unknown"
		d.LastStatusMsg = "机器记录缺失，运行状态待核实"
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
// 单条插入由主键保证唯一，登记执行意图前先排除实例恢复占用。尚未解析的产物与目录保持空值，执行流水仅留本机。
func (s *Store) CreateRelease(r Release) (*Release, error) {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return nil, windowErr
	}
	defer finishOperation()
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

// ListReleases 接收 deploymentID（实例标识）及 limit（最大条数），返回本机发布历史和查询错误。
// 单条只读查询在同一快照内取得终态和恢复证据，无需写锁。旧数据或损坏的报告不影响查阅其他流水。
func (s *Store) ListReleases(deploymentID string, limit int) ([]Release, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, deployment_id, artifact_id, version, action, status, log_output, started_at, finished_at, recovery_report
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
		var report string
		if err := rows.Scan(&r.ID, &r.DeploymentID, &r.ArtifactID, &r.Version, &r.Action, &r.Status, &r.LogOutput, &r.StartedAt, &finished, &report); err != nil {
			return nil, err
		}
		if report != "" {
			var evidence delivery.RecoveryReport
			if json.Unmarshal([]byte(report), &evidence) == nil && evidence.Valid() {
				r.Recovery = &evidence
			}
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
