// 部署模块独占历史 projects 通道内的 deployment 记录。通道名称、稳定标识及载荷字段保持兼容。
package deploystore

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// DeploymentSyncV1 只依赖部署仓储和内核同步记录，不以其他模块是否在线决定关联数据的生死。
type DeploymentSyncV1 struct{ st *Store }

// NewDeploymentSyncV1 接收已初始化的内核仓储 wb（*wbstore.Store），返回部署分区端口，无错误。
// 同步只保存稳定引用，无需装配交互式发布所需的项目查询、SSH 密钥及进程管理权限。
func NewDeploymentSyncV1(wb *wbstore.Store) *DeploymentSyncV1 {
	return &DeploymentSyncV1{st: NewStore(wb, Hooks{})}
}

// deploymentSyncPayload 固定旧版线上结构，不带运行状态、日志或本机服务引用。
type deploymentSyncPayload struct {
	EnvironmentID      *string          `json:"environment_id,omitempty"`
	ProjectID          string           `json:"project_id"`
	HostID             string           `json:"host_id"`
	InstanceName       string           `json:"instance_name"`
	RemoteDir          string           `json:"remote_dir"`
	ProcessMode        string           `json:"process_mode"`
	ServiceName        string           `json:"service_name"`
	ExecStart          string           `json:"exec_start"`
	RunUser            string           `json:"run_user"`
	AutoStart          bool             `json:"auto_start"`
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
	CurrentArtifactSHA256 string       `json:"current_artifact_sha256,omitempty"`
	CurrentRelease        string       `json:"current_release"`
	LastDeployedAt        *time.Time   `json:"last_deployed_at,omitempty"`
	EnvVars               []EnvVar     `json:"env_vars,omitempty"`
	ConfigFiles           []ConfigFile `json:"config_files,omitempty"`
	HasSecrets            bool         `json:"has_secrets,omitempty"`
	CreatedAt             time.Time    `json:"created_at"`
}

// toDeploymentSyncPayload 接收 r（DeploymentSyncRow）和 includeCreds（bool），返回规范化的旧通道消息，无错误。
// 关闭凭据时必须创建新的空切片，不得修改查询结果，避免同一快照随后用于用户授权的备份时丢值。
func toDeploymentSyncPayload(r DeploymentSyncRow, includeCreds bool) deploymentSyncPayload {
	sharedDirs := r.SharedDirs
	if sharedDirs == nil {
		sharedDirs = []string{}
	}
	caddy := r.CaddyConfig
	if !includeCreds {
		caddy.BasicAuthPass = ""
		r.DockerConfig.BuildArgs = []EnvVar{}
	}
	p := deploymentSyncPayload{
		EnvironmentID:         r.EnvironmentID,
		CurrentArtifactSHA256: r.CurrentArtifactSHA256,
		ProjectID:             r.ProjectID,
		HostID:                r.HostID,
		InstanceName:          r.InstanceName,
		RemoteDir:             r.RemoteDir,
		ProcessMode:           r.ProcessMode,
		ServiceName:           r.ServiceName,
		ExecStart:             r.ExecStart,
		RunUser:               r.RunUser,
		AutoStart:             r.AutoStart,
		SharedDirs:            sharedDirs,
		SharedPaths:           NormalizeSharedPaths(r.SharedPaths),
		DockerConfig:          r.DockerConfig,
		LegacyCheckCmd:        r.LegacyCheckCmd,
		LegacyStartCmd:        r.LegacyStartCmd,
		LegacyStopCmd:         r.LegacyStopCmd,
		LegacyLogPath:         r.LegacyLogPath,
		HealthCheckType:       r.HealthCheckType,
		HealthCheckTarget:     r.HealthCheckTarget,
		HealthCheckTimeout:    r.HealthCheckTimeout,
		CaddyEnabled:          r.CaddyEnabled,
		CaddyConfig:           caddy,
		CurrentRelease:        r.CurrentRelease,
		LastDeployedAt:        syncer.TruncTimePtr(r.LastDeployedAt),
		CreatedAt:             r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(p.SharedPaths) == 0 {
		p.SharedPaths = nil
	}
	if includeCreds {
		p.EnvVars = r.EnvVars
		p.ConfigFiles = r.ConfigFiles
		p.HasSecrets = true
	}
	return p
}

// fromDeploymentSyncPayload 接收外层稳定标识 id（string）及 p（deploymentSyncPayload），返回待写入行，无错误。
// 不从消息恢复本机服务标识或探活状态，是否接受凭据由仓储结合接收端授权判断。
func fromDeploymentSyncPayload(id string, p deploymentSyncPayload) DeploymentSyncRow {
	return DeploymentSyncRow{
		EnvironmentID:         p.EnvironmentID,
		CurrentArtifactSHA256: p.CurrentArtifactSHA256,
		ID:                    id,
		ProjectID:             p.ProjectID,
		HostID:                p.HostID,
		InstanceName:          p.InstanceName,
		RemoteDir:             p.RemoteDir,
		ProcessMode:           p.ProcessMode,
		ServiceName:           p.ServiceName,
		ExecStart:             p.ExecStart,
		RunUser:               p.RunUser,
		AutoStart:             p.AutoStart,
		EnvVars:               p.EnvVars,
		ConfigFiles:           p.ConfigFiles,
		SharedDirs:            p.SharedDirs,
		SharedPaths:           p.SharedPaths,
		DockerConfig:          p.DockerConfig,
		LegacyCheckCmd:        p.LegacyCheckCmd,
		LegacyStartCmd:        p.LegacyStartCmd,
		LegacyStopCmd:         p.LegacyStopCmd,
		LegacyLogPath:         p.LegacyLogPath,
		HealthCheckType:       p.HealthCheckType,
		HealthCheckTarget:     p.HealthCheckTarget,
		HealthCheckTimeout:    p.HealthCheckTimeout,
		CaddyEnabled:          p.CaddyEnabled,
		CaddyConfig:           p.CaddyConfig,
		CurrentRelease:        p.CurrentRelease,
		LastDeployedAt:        p.LastDeployedAt,
		CreatedAt:             p.CreatedAt,
	}
}

// deploymentRecord 将 row（DeploymentSyncRow）按 include（bool，凭据许可）编码成内核记录。
// 返回载荷和哈希，任何编码错误都必须终止导出，禁止用空载荷推进基线。
func deploymentRecord(row DeploymentSyncRow, include bool) (syncer.ChangeRecord, error) {
	// 校验放在生成消息时，避免历史库中的异常标识或版本越过接收端限制。修复旧行时仍可读取原凭据。
	if !validPortableInstance(row.ID) || !validPortableReference(row.ProjectID) || !validPortableReference(row.HostID) ||
		IsLocalHostID(row.HostID) || !validCurrentDigest(row.CurrentRelease, row.CurrentArtifactSHA256) {
		return syncer.ChangeRecord{}, errors.New("无法核对部署标识、版本或产物摘要")
	}
	p := toDeploymentSyncPayload(row, include)
	raw, err := json.Marshal(p)
	if err != nil {
		return syncer.ChangeRecord{}, err
	}
	hash, err := syncer.CanonicalHash(p)
	if err != nil {
		return syncer.ChangeRecord{}, err
	}
	return syncer.ChangeRecord{EntityType: "deployment", EntityID: row.ID, Hash: hash, Payload: raw}, nil
}

// ExportAll 接受 ctx（context.Context）及 opts（syncer.ExportOpts），返回全部远端实例记录或查询、取消和编码错误。
// 单次游标读取后释放连接，不在读锁内调用外部模块。
func (b *DeploymentSyncV1) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	// 实例变更或删除尚未登记时保留原基线。只检查部署所有者的待办，机器通道故障不影响实例通道。
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := b.st.ListDeploymentsForSync()
	if err != nil {
		return nil, err
	}
	envs, err := readEnvironments(b.st.db, "", "")
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(rows)+len(envs))
	for _, e := range envs {
		out = append(out, environmentRecord(e))
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rec, err := deploymentRecord(row, opts.IncludeCredentials)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	// 列举期间可能有新的业务事务提交。尚无登记回执时不能以这批正文建立恢复基线。
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return nil, err
	}
	return out, nil
}

// ExportEntity 按 ctx（context.Context）、id（string）及 opts（syncer.ExportOpts）返回单条远端实例记录。
// 不存在或属于本机时返回空结果，其他读取、编码和取消错误原样传递。单行查询无需额外锁。
func (b *DeploymentSyncV1) ExportEntity(ctx context.Context, id string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	// 实例变更或删除尚未登记时保留原基线。只检查部署所有者的待办，机器通道故障不影响实例通道。
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	row, err := b.st.GetDeploymentForSync(id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := deploymentRecord(*row, opts.IncludeCredentials)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// decodeDeployment 接受 payload（json.RawMessage）及 allow（bool，接收端凭据权限），返回校验后的部署消息。
// 旧发送端可能遗漏凭据过滤，合入和保存冲突副本前都需剔除。无效关联、本机实例或损坏数据返回错误。
func decodeDeployment(payload json.RawMessage, allow bool) (deploymentSyncPayload, error) {
	var p deploymentSyncPayload
	if !utf8.Valid(payload) || json.Unmarshal(payload, &p) != nil || !validPortableReference(p.ProjectID) || !validPortableReference(p.HostID) || IsLocalHostID(p.HostID) {
		return deploymentSyncPayload{}, errors.New("部署同步数据无效或目标属于本机")
	}
	if !validCurrentDigest(p.CurrentRelease, p.CurrentArtifactSHA256) {
		return deploymentSyncPayload{}, errors.New("部署版本或产物摘要无效")
	}
	if p.EnvironmentID != nil && *p.EnvironmentID != "" && !validEnvironmentID(*p.EnvironmentID) {
		return deploymentSyncPayload{}, errEnvironmentChanged
	}
	if !allow || !p.HasSecrets {
		p.HasSecrets = false
		p.EnvVars = nil
		p.ConfigFiles = nil
		p.CaddyConfig.BasicAuthPass = ""
		p.DockerConfig.BuildArgs = []EnvVar{}
	}
	return p, nil
}

// ApplyRemote 根据 ctx（context.Context）、rec（syncer.ChangeRecord）、base（*wbstore.SyncState）和 opts（syncer.ApplyOpts）
// 返回合并回执或错误。内核按本地未推送修改的时钟裁定冲突，项目尚未到达时仅保存弱引用，无二次出站。
func (b *DeploymentSyncV1) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return syncer.ApplyResult{}, err
	}
	if rec.EntityType == environmentKind {
		return b.applyEnvironment(ctx, rec, base, opts)
	}
	if rec.EntityType != "deployment" || !validPortableInstance(rec.EntityID) {
		return syncer.ApplyResult{}, errors.New("无效的部署同步标识")
	}
	var p deploymentSyncPayload
	if !rec.Deleted {
		var err error
		p, err = decodeDeployment(rec.Payload, opts.IncludeCredentials)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if !p.HasSecrets {
			rec.Payload, rec.Hash = syncer.MarshalAndHash(p)
		}
	}
	finishOperation, windowErr := b.st.BeginDeploymentOperation()
	if windowErr != nil {
		// 恢复占用时保留日志位置，持久的目录或文件保护故障应让同步界面报告失败。
		if errors.Is(windowErr, ErrDeploymentRestoring) {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		return syncer.ApplyResult{}, windowErr
	}
	defer finishOperation()
	// 读取待办、装载本机版本和实际合入共用一个 SQLite 快照。裁决回调只访问当前事务，
	// 不能在单连接数据库内再次进入仓储公共入口。并发写入使事务失效时由下一轮重新裁决。
	tx, err := b.st.db.BeginTx(ctx, nil)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: "deployment", Rec: rec, Base: base, Opts: opts,
		// 无参读取同一实例，返回存在性、哈希、安全载荷及名称，查询失败时禁止将其解释为删除。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			row, err := b.st.deploymentForSync(tx, rec.EntityID)
			if errors.Is(err, ErrNotFound) {
				return false, "", nil, "", nil
			}
			if err != nil {
				return false, "", nil, "", err
			}
			local, err := deploymentRecord(*row, opts.IncludeCredentials)
			return true, local.Hash, local.Payload, cmp.Or(row.ServiceName, row.InstanceName), err
		},
		// 无参标签仅用于冲突展示，返回服务名或实例名，不拼接凭据，无错误。
		RemoteLabel: func() string { return cmp.Or(p.ServiceName, p.InstanceName) },
		// 无参回调只在内核裁定远端胜出后写入，返回是否成功及写入错误。
		ApplyRemote: func() (bool, error) {
			err := b.st.upsertDeployment(tx, fromDeploymentSyncPayload(rec.EntityID, p), p.HasSecrets)
			return err == nil, err
		},
		// 无参删除仅处理远端实例，返回数据库错误，不重新登记墓碑。
		DeleteLocal: func() error { return deleteSyncedDeployment(tx, rec.EntityID) },
	})
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return syncer.ApplyResult{}, err
	}
	return result, nil
}

// ResolveConflict 将用户在 ctx（context.Context）下对 id（string）的决定写回，deleted（bool）指示是否删除。
// payload（json.RawMessage）按 opts（syncer.ApplyOpts）过滤。返回验证、写入或出站错误，普通同步不经过此入口。
func (b *DeploymentSyncV1) ResolveConflict(ctx context.Context, id string, deleted bool, payload json.RawMessage, opts syncer.ApplyOpts) error {
	finishOperation, windowErr := b.st.BeginDeploymentOperation()
	if windowErr != nil {
		return windowErr
	}
	defer finishOperation()
	// 实例变更或删除尚未登记时保留原基线。只检查部署所有者的待办，机器通道故障不影响实例通道。
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validPortableInstance(id) {
		return errors.New("无效的部署同步标识")
	}
	if deleted {
		return b.st.resolveInstanceDeletion(ctx, id)
	}
	p, err := decodeDeployment(payload, opts.IncludeCredentials)
	if err != nil {
		return err
	}
	// 人工决议属于新的本机编辑。与普通远端合入共用凭据规则，只在此事务额外写入补登时间。
	tx, err := b.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	if err = b.st.upsertDeployment(tx, fromDeploymentSyncPayload(id, p), p.HasSecrets); err != nil {
		return err
	}
	at := time.Now().UTC()
	if err = requireReleaseWrite(tx.Exec("UPDATE deployments SET sync_pending_at=? WHERE id=?", at, id)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return b.st.registerDeployment(id, at)
}

// RestoreSnapshot 接收 ctx（context.Context）、recs（[]syncer.ChangeRecord）和 opts（syncer.ApplyOpts）。
// 在同一个部署事务中恢复整批实例，仅提交成功后返回数量。无效数据、取消或任一写入失败均返回零和错误。
func (b *DeploymentSyncV1) RestoreSnapshot(ctx context.Context, recs []syncer.ChangeRecord, opts syncer.ApplyOpts) (int, error) {
	// 兼容调用没有宿主持有的窗口，必须自行独占到部署事务返回，防止覆盖尚未提交回执的发布。
	window, err := b.st.claimDeploymentWindow(ctx, true)
	if err != nil {
		return 0, err
	}
	defer window.leave(b.st.db, true)
	return b.restoreSnapshot(ctx, recs, opts, nil)
}

// RestoreCheckedV1 接收 ctx（上下文）、recs（来源实例）、opts（本机授权）和 expected（安全副本的实例标识到摘要映射）。
// 返回已提交数量或错误。未取得保护范围时拒绝执行，已确认本机无实例则允许传入非空指针的空映射。
func (b *DeploymentSyncV1) RestoreCheckedV1(ctx context.Context, recs []syncer.ChangeRecord, opts syncer.ApplyOpts, expected map[string]string) (int, error) {
	// 兼容调用没有宿主持有的窗口，必须自行独占到部署事务返回，防止覆盖尚未提交回执的发布。
	window, err := b.st.claimDeploymentWindow(ctx, true)
	if err != nil {
		return 0, err
	}
	defer window.leave(b.st.db, true)
	if expected == nil {
		return 0, errors.New("缺少部署安全副本的版本")
	}
	return b.restoreSnapshot(ctx, recs, opts, expected)
}

// restoreSnapshot 接收 ctx（上下文）、recs（待恢复记录）、opts（授权）及 expected（可选的本机摘要）。
// 返回提交数量或读取、版本、写入错误。条件恢复在同一事务读取和更新，任何版本漂移或锁冲突均回滚，无自动重试。
func (b *DeploymentSyncV1) restoreSnapshot(ctx context.Context, recs []syncer.ChangeRecord, opts syncer.ApplyOpts, expected map[string]string) (int, error) {
	// 实例变更或删除尚未登记时保留原基线。只检查部署所有者的待办，机器通道故障不影响实例通道。
	if err := requireDeploymentReceipts(b.st.db); err != nil {
		return 0, err
	}
	tx, err := b.st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// 在恢复事务内重新读取待办，覆盖外层预检后刚提交的本机编辑。整批共享同一个读写快照。
	if err = requireDeploymentReceipts(tx); err != nil {
		return 0, err
	}
	if expected != nil {
		// 在实际写事务内重查，不能将获得恢复占用时的预检当作最终提交条件。
		if err := b.checkDeploymentBaseline(ctx, tx, expected); err != nil {
			return 0, err
		}
	}
	seen := make(map[string]bool, len(recs))
	for _, r := range recs {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		// 环境和实例在同一恢复事务内写入，安装顺序无关。任何一项校验失败都回滚整组。
		if r.EntityType == environmentKind {
			if seen[r.EntityID] {
				return 0, errEnvironmentChanged
			}
			seen[r.EntityID] = true
			e, err := decodeEnvironment(r)
			if err != nil {
				return 0, err
			}
			if err = putEnvironment(tx, e, nil); err != nil {
				return 0, err
			}
			continue
		}
		if r.EntityType != "deployment" || r.Deleted || !validPortableInstance(r.EntityID) || seen[r.EntityID] {
			return 0, errors.New("部署恢复记录无效或重复")
		}
		seen[r.EntityID] = true
		p, err := decodeDeployment(r.Payload, opts.IncludeCredentials)
		if err != nil {
			return 0, fmt.Errorf("部署 %s：%w", r.EntityID, err)
		}
		if err := b.st.upsertDeployment(tx, fromDeploymentSyncPayload(r.EntityID, p), p.HasSecrets); err != nil {
			return 0, fmt.Errorf("恢复部署 %s 失败：%w", r.EntityID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(recs), nil
}

// RestoreComparisonV1 接收 ctx（预览上下文）和 rec（部署记录），返回项目弱引用、无凭据摘要、来源凭据标记及校验错误。
// 仅部署所有者解释载荷。预览不解析主机、访问远端或写入实例，凭据内容不会传给项目界面。
func (b *DeploymentSyncV1) RestoreComparisonV1(ctx context.Context, rec syncer.ChangeRecord) (string, string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", "", false, err
	}
	if rec.EntityType == environmentKind {
		e, err := decodeEnvironment(rec)
		if err != nil {
			return "", "", false, err
		}
		return e.ProjectID, environmentRecord(e).Hash, false, nil
	}
	if rec.EntityType != "deployment" || rec.Deleted || !validPortableInstance(rec.EntityID) {
		return "", "", false, errors.New("部署恢复记录类型不正确")
	}
	p, err := decodeDeployment(rec.Payload, true)
	if err != nil {
		return "", "", false, err
	}
	public, err := deploymentRecord(fromDeploymentSyncPayload(rec.EntityID, p), false)
	return p.ProjectID, public.Hash, p.HasSecrets, err
}
