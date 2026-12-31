// 项目适配器负责便携配置、版本计划、里程碑和任务与同步协议之间的转换。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/modules/hostkit/dbguard"
	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/disclosure"
	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/relation"
	"dashbord/modules/projects/domain/release"
	"dashbord/modules/projects/domain/repository"
	"dashbord/modules/projects/domain/script"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// ProjectsAdapter 处理项目、脚本、里程碑和任务，历史部署分区由数据所有者处理。
// 本机目录、提交缓存和提醒状态不参与同步。账号仅保存弱引用，环境变量与构建参数受凭据开关控制。
type ProjectsAdapter struct {
	st *Store
}

// NewProjectsAdapter 接收 st（*Store，项目仓储），返回同步适配器，不访问数据库，无错误。
func NewProjectsAdapter(st *Store) *ProjectsAdapter {
	return &ProjectsAdapter{st: st}
}

// BindDeploymentSyncV1 接收 owner（实例分区的版本化端口），无返回值或错误。
// 组合根在注册结束、首次请求和同步之前绑定。项目页面与归档适配器共用当前仓储的端口，
// 不安装部署时保留空端口，遇到历史实例基线、待办或外来实例时由兼容检查暂停对应操作。
func (a *ProjectsAdapter) BindDeploymentSyncV1(owner DeploymentSyncV1) {
	a.st.hooks.DeploymentSync = owner
}

// Module 无参数，返回稳定的同步通道名，无错误。
func (a *ProjectsAdapter) Module() string { return SyncModProjects }

// projectPayload 保留项目的便携正文和生命周期。未发生过回收的对象不增加字段，维持旧摘要。
type projectPayload struct {
	Columns             board.Layout              `json:"columns,omitempty"`
	BriefTemplates      disclosure.BriefTemplates `json:"brief_templates,omitempty"`
	Knowledge           relation.Links            `json:"knowledge,omitempty"`
	AIPolicy            string                    `json:"ai_policy,omitempty"`
	Stage               string                    `json:"stage,omitempty"`
	GroupID             string                    `json:"group_id,omitempty"`
	Recycle             *lifecycle.ProjectBatch   `json:"recycle,omitempty"`
	Name                string                    `json:"name"`
	Slug                string                    `json:"slug"`
	ServiceType         string                    `json:"service_type"`
	Description         string                    `json:"description"`
	BuildCommand        string                    `json:"build_command"`
	ArtifactMappings    []ArtifactMapping         `json:"artifact_mappings"`
	IgnorePatterns      []string                  `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule          `json:"shared_paths,omitempty"`
	DefaultRemoteDir    string                    `json:"default_remote_dir"`
	DefaultExecStart    string                    `json:"default_exec_start"`
	PostExtractCmd      string                    `json:"post_extract_cmd"`
	KeepReleases        int                       `json:"keep_releases"`
	DefaultDockerConfig DockerConfig              `json:"default_docker_config"`
	Kind                string                    `json:"kind"`
	RepoRemote          string                    `json:"repo_remote"`
	GithubRepo          string                    `json:"github_repo"`
	DefaultBranch       string                    `json:"default_branch"`
	GitAccountID        string                    `json:"git_account_id,omitempty"`
	Tags                []string                  `json:"tags"`
	NoteID              string                    `json:"note_id,omitempty"`
	Archived            bool                      `json:"archived"`
	Pinned              bool                      `json:"pinned,omitempty"`
	Links               []ProjectLink             `json:"links,omitempty"`
	Scripts             []ProjectScript           `json:"scripts"`
	DefaultEnvVars      []EnvVar                  `json:"default_env_vars,omitempty"`
	HasSecrets          bool                      `json:"has_secrets,omitempty"`
	CreatedAt           time.Time                 `json:"created_at"`
}

type projectMilestonePayload struct {
	Weight        *int             `json:"weight,omitempty"`
	Lifecycle     *lifecycle.State `json:"lifecycle,omitempty"`
	ProjectID     string           `json:"project_id"`
	Title         string           `json:"title"`
	Description   string           `json:"description"`
	DueAt         *time.Time       `json:"due_at,omitempty"`
	Done          bool             `json:"done"`
	RemindMinutes int              `json:"remind_minutes"`
	SortOrder     int              `json:"sort_order"`
	CreatedAt     time.Time        `json:"created_at"`
}

type projectTaskPayload struct {
	EndReason string `json:"end_reason,omitempty"`
	board.Location
	// 空明细省略全部字段，保持历史任务摘要。检查项版本随任务一并导出。
	board.Work
	TaskType       board.TaskType   `json:"task_type,omitempty"`
	Lifecycle      *lifecycle.State `json:"lifecycle,omitempty"`
	ProjectID      string           `json:"project_id"`
	MilestoneID    string           `json:"milestone_id,omitempty"`
	Number         int              `json:"number"`
	Title          string           `json:"title"`
	Description    string           `json:"description"`
	Status         string           `json:"status"`
	Priority       int              `json:"priority"`
	DueAt          *time.Time       `json:"due_at,omitempty"`
	AllDay         bool             `json:"all_day"`
	RemindMinutes  int              `json:"remind_minutes"`
	SortOrder      int              `json:"sort_order"`
	ClosedByCommit string           `json:"closed_by_commit,omitempty"`
	DoneAt         *time.Time       `json:"done_at,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
}

// toProjectPayload 接收 r（ProjectSyncRow）和 includeCreds（bool），返回去除本机字段和未授权凭据的项目消息，无错误。
func toProjectPayload(r ProjectSyncRow, includeCreds bool) projectPayload {
	mappings := r.ArtifactMappings
	if mappings == nil {
		mappings = []ArtifactMapping{}
	}
	ignores := r.IgnorePatterns
	if ignores == nil {
		ignores = []string{}
	}
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	scripts := make([]ProjectScript, len(r.Scripts))
	for i, sc := range r.Scripts {
		scripts[i] = sc
		if !includeCreds {
			scripts[i].Env = nil
		}
	}
	p := projectPayload{
		Columns: r.Columns, Stage: r.Stage, AIPolicy: r.AIPolicy, Knowledge: r.Knowledge, BriefTemplates: r.BriefTemplates,
		GroupID:             r.GroupID,
		Recycle:             r.recycle,
		Name:                r.Name,
		Slug:                r.Slug,
		ServiceType:         r.ServiceType,
		Description:         r.Description,
		BuildCommand:        r.BuildCommand,
		ArtifactMappings:    mappings,
		IgnorePatterns:      ignores,
		SharedPaths:         NormalizeSharedPaths(r.SharedPaths),
		DefaultRemoteDir:    r.DefaultRemoteDir,
		DefaultExecStart:    r.DefaultExecStart,
		PostExtractCmd:      r.PostExtractCmd,
		KeepReleases:        r.KeepReleases,
		DefaultDockerConfig: r.DefaultDockerConfig,
		Kind:                r.Kind,
		RepoRemote:          r.RepoRemote,
		GithubRepo:          r.GithubRepo,
		DefaultBranch:       r.DefaultBranch,
		GitAccountID:        r.GitAccountID,
		Tags:                tags,
		NoteID:              r.NoteID,
		Archived:            r.Archived,
		Pinned:              r.Pinned,
		Links:               r.Links,
		Scripts:             scripts,
		CreatedAt:           r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(p.SharedPaths) == 0 {
		p.SharedPaths = nil
	}
	if len(p.Links) == 0 {
		p.Links = nil
	}
	if includeCreds {
		p.DefaultEnvVars = r.DefaultEnvVars
		p.HasSecrets = true
	} else {
		// 构建参数与默认环境变量同样可能携带令牌。无凭据载荷统一输出空数组以稳定哈希。
		p.DefaultDockerConfig.BuildArgs = []EnvVar{}
	}
	return p
}

// fromProjectPayload 把 id（标识）与 p（便携消息）还原为项目同步行，无错误，批次由写入事务校验。
func fromProjectPayload(id string, p projectPayload) ProjectSyncRow {
	return ProjectSyncRow{
		Columns: p.Columns, Stage: p.Stage, AIPolicy: p.AIPolicy, Knowledge: p.Knowledge, BriefTemplates: p.BriefTemplates,
		GroupID:             p.GroupID,
		recycle:             p.Recycle,
		ID:                  id,
		Name:                p.Name,
		Slug:                p.Slug,
		ServiceType:         p.ServiceType,
		Description:         p.Description,
		BuildCommand:        p.BuildCommand,
		ArtifactMappings:    p.ArtifactMappings,
		IgnorePatterns:      p.IgnorePatterns,
		SharedPaths:         p.SharedPaths,
		DefaultRemoteDir:    p.DefaultRemoteDir,
		DefaultExecStart:    p.DefaultExecStart,
		PostExtractCmd:      p.PostExtractCmd,
		KeepReleases:        p.KeepReleases,
		DefaultEnvVars:      p.DefaultEnvVars,
		DefaultDockerConfig: p.DefaultDockerConfig,
		Kind:                p.Kind,
		RepoRemote:          p.RepoRemote,
		GithubRepo:          p.GithubRepo,
		DefaultBranch:       p.DefaultBranch,
		GitAccountID:        p.GitAccountID,
		Tags:                p.Tags,
		NoteID:              p.NoteID,
		Archived:            p.Archived,
		Pinned:              p.Pinned,
		Links:               p.Links,
		Scripts:             p.Scripts,
		CreatedAt:           p.CreatedAt,
	}
}

// toMilestonePayload 接收 Milestone，生成便携数据和生命周期，无错误。未回收过的对象保持旧协议摘要。
func toMilestonePayload(m Milestone) projectMilestonePayload {
	return projectMilestonePayload{
		Lifecycle:   m.life,
		ProjectID:   m.ProjectID,
		Title:       m.Title,
		Description: m.Description,
		DueAt:       syncer.TruncTimePtr(m.DueAt),
		Done:        m.Done, Weight: m.Weight,
		RemindMinutes: m.RemindMinutes,
		SortOrder:     m.SortOrder,
		CreatedAt:     m.CreatedAt.UTC().Truncate(time.Second),
	}
}

// toTaskPayload 接收 t（Task），返回便携任务及生命周期，不读取数据库，无错误。
// 结束时刻和确认时的来源版本要按同一精度比较。截到整秒会让本来更早的安排排在结束之后，
// 导致仅在接收端或快照恢复后无法释放。保留原字段和空值语义，旧载荷缺失的精度不做推断。
func toTaskPayload(t Task) projectTaskPayload {
	var doneAt *time.Time
	if t.DoneAt != nil {
		utc := t.DoneAt.UTC()
		doneAt = &utc
	}
	return projectTaskPayload{
		Location: t.Location, Work: t.details(), Lifecycle: t.life,
		ProjectID:   t.ProjectID,
		MilestoneID: t.MilestoneID,
		Number:      t.Number,
		TaskType:    t.TaskType.Portable(),
		Title:       t.Title,
		Description: t.Description,
		Status:      t.Status, EndReason: t.EndReason,
		Priority:       t.Priority,
		DueAt:          syncer.TruncTimePtr(t.DueAt),
		AllDay:         t.AllDay,
		RemindMinutes:  t.RemindMinutes,
		SortOrder:      t.SortOrder,
		ClosedByCommit: t.ClosedByCommit,
		DoneAt:         doneAt,
		CreatedAt:      t.CreatedAt.UTC().Truncate(time.Second),
	}
}

// fromMilestonePayload 将 id（string，稳定标识）和 p（projectMilestonePayload）还原为 Milestone。
// 纯字段映射无错误，本机提醒送达水位由存储层保留。
func fromMilestonePayload(id string, p projectMilestonePayload) Milestone {
	return Milestone{
		life: p.Lifecycle,
		ID:   id, ProjectID: p.ProjectID, Title: p.Title, Description: p.Description,
		DueAt: p.DueAt, Done: p.Done, Weight: p.Weight, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder, CreatedAt: p.CreatedAt,
	}
}

// fromTaskPayload 将 id（string，稳定标识）和 p（projectTaskPayload）还原为 Task。
// 纯字段映射无错误，历史关闭信息保留，本机提交缓存不随载荷恢复。
func fromTaskPayload(id string, p projectTaskPayload) Task {
	return Task{
		Location: p.Location, life: p.Lifecycle, Work: &p.Work,
		ID: id, ProjectID: p.ProjectID, MilestoneID: p.MilestoneID, Number: p.Number, TaskType: p.TaskType,
		Title: p.Title, Description: p.Description, Status: p.Status, EndReason: p.EndReason, Priority: p.Priority,
		DueAt: p.DueAt, AllDay: p.AllDay, RemindMinutes: p.RemindMinutes, SortOrder: p.SortOrder,
		ClosedByCommit: p.ClosedByCommit, DoneAt: p.DoneAt, CreatedAt: p.CreatedAt,
	}
}

// ExportAll 受 ctx（context.Context）控制，按 opts（syncer.ExportOpts）导出当前可同步记录。
// 返回 []syncer.ChangeRecord。任一查询、编码或部署分区导出失败时返回错误，避免生成残缺备份。
// 各集合沿用独立只读查询，不跨部署端口持有数据库锁，不能保证跨所有者的同一时刻视图。
func (a *ProjectsAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if ctx.Value(projectRestorePolicy{a}) == nil {
		if err := a.requireRestoreComplete(ctx); err != nil {
			return nil, err
		}
	}
	states, err := a.compatibleStates()
	if err != nil {
		return nil, err
	}
	rows, err := a.exportRecords(ctx, a.st.db, opts, a.st.hooks.DeploymentSync)
	if err != nil {
		return nil, err
	}
	// 字段版本属于当前数据集。备份、恢复预览和本机保护只取正文，避免在只读预览时改变账本。
	if ctx.Value(projectRestorePolicy{a}) == nil && ctx.Value(projectArchiveRead{}) == nil {
		if err := a.prepareFieldExport(ctx, rows, opts.DeviceID, states); err != nil {
			return nil, err
		}
	}
	// 项目和部署分开读取，恢复可能在扫描中途提交首个事务。普通导出再次确认暂停状态，避免交付半份结果。
	if ctx.Value(projectRestorePolicy{a}) == nil {
		if err := a.requireRestoreComplete(ctx); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// exportRecords 接收 ctx（上下文）、db（读取快照）、opts（导出范围）和 bridge（可选的外部所有者）。
// 返回规范化的同步记录或首个读取、编码错误。事务内复核必须传空端口，禁止持有数据库锁调用其他所有者。
func (a *ProjectsAdapter) exportRecords(ctx context.Context, db projectRows, opts syncer.ExportOpts, bridge DeploymentSyncV1) ([]syncer.ChangeRecord, error) {
	groups, err := readProjectGroups(db)
	if err != nil {
		return nil, err
	}
	var out []syncer.ChangeRecord
	for _, g := range groups {
		rec, err := encodeProjectRecord("group", g.ID, g.Group)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	projs, err := a.st.projectRowsForSync(db)
	if err != nil {
		return nil, err
	}
	for _, proj := range projs {
		rec, err := encodeProjectRecord("project", proj.ID, toProjectPayload(proj, opts.IncludeCredentials))
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}

	if bridge != nil {
		depRecs, err := bridge.ExportAll(ctx, opts)
		if err != nil {
			return nil, err
		}
		out = append(out, depRecs...)
	}

	// 计划独立于标签和本地回执。跨机恢复只产生可选的计划输入，不会自动执行。
	for _, kind := range []string{"run_profile", "workflow"} {
		versions, err := readRevisions(db, "", "", kind)
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			rec, err := encodeProjectRecord(kind, v.ID(), v)
			if err != nil {
				return nil, err
			}
			out = append(out, rec)
		}
	}
	plans, err := readReleasePlans(db, "")
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		rec, err := encodeProjectRecord("release_plan", p.ID(), p)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	iterations, err := readIterations(db, "", true)
	if err != nil {
		return nil, err
	}
	for _, r := range iterations {
		rec, err := encodeProjectRecord("iteration", r.ID, r.iterationPayload)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	requirements, err := readRequirements(db, "", true)
	if err != nil {
		return nil, err
	}
	for _, r := range requirements {
		rec, err := encodeProjectRecord("requirement", r.ID, r.requirementPayload)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	milestones, err := readMilestones(db, "", true)
	if err != nil {
		return nil, err
	}
	for _, m := range milestones {
		rec, err := encodeProjectRecord("milestone", m.ID, toMilestonePayload(m))
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}

	tasks, err := readTasks(db, TaskFilter{}, true)
	if err != nil {
		return nil, err
	}
	for _, tk := range tasks {
		rec, err := encodeProjectRecord("task", tk.ID, toTaskPayload(tk))
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}

	if ctx.Value(liveProjectExport{}) == true {
		return out, nil
	}
	// 备份和本机保护需要独立携带删除事实，避免恢复时仅凭已压缩的云端日志判断旧任务是否存在。
	proofs, err := deletionRecords(db, "", "")
	if err != nil {
		return nil, err
	}
	return append(out, proofs...), nil
}

// ExportEntity 用 ctx（context.Context）按 entityType、entityID（string）导出单条记录。
// opts（syncer.ExportOpts）控制凭据。返回 *syncer.ChangeRecord 和 error，记录不存在返回 nil、nil。
// 部署仅交给所属适配器，本模块的单条导出不应依赖可选分区是否可用。
func (a *ProjectsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.requireRestoreComplete(ctx); err != nil {
		return nil, err
	}
	if err := a.knownEntity(entityType); err != nil {
		return nil, err
	}
	if isPlanDeletion(entityType) {
		proofs, err := deletionRecords(a.st.db, entityType, entityID)
		if err != nil || len(proofs) == 0 || entityID == "" {
			return nil, err
		}
		return &proofs[0], nil
	}
	if entityType == "deploy_environment" {
		owner, ok := a.st.hooks.DeploymentSync.(deploymentEnvironmentSyncV1)
		if !ok {
			return nil, errDeploymentUnavailable
		}
		return owner.ExportEnvironmentV1(ctx, entityID)
	}
	if entityType == "deployment" {
		if a.st.hooks.DeploymentSync == nil {
			return nil, errDeploymentUnavailable
		}
		return a.st.hooks.DeploymentSync.ExportEntity(ctx, entityID, opts)
	}
	rec, _, err := a.localRecord(ctx, entityType, entityID, opts.IncludeCredentials)
	if err != nil || entityType == "release_plan" || entityType == "run_profile" || entityType == "workflow" {
		return rec, err
	}
	// 单项导出仍只访问目标主键和对应账本，不遍历其他任务，也不回填本机旧记录。
	base, err := a.st.wb.GetSyncState(SyncModProjects, entityType, entityID)
	if err != nil {
		return nil, err
	}
	// 单条导出的空记录也可能被内核解释为墓碑。正文缺席时仍要确认旧客户端能识别该基线。
	if rec == nil {
		return nil, checkLedgerVersion(entityType, base)
	}
	if err = exportFields(rec, base, opts.DeviceID); err != nil {
		return nil, err
	}
	return rec, nil
}

// localRecord 按 kind、id（string，类型与稳定标识）读取本机基线，ctx（context.Context）控制取消。
// credentials（bool）决定是否包含凭据，返回记录、冲突展示名称和 error。缺失时返回空记录。
// 每类只需一次只读主键查询，无需写锁或事务。任务不读取可再生的提交缓存。
func (a *ProjectsAdapter) localRecord(ctx context.Context, kind, id string, credentials bool) (*syncer.ChangeRecord, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	var payload any
	var label string
	var err error
	switch kind {
	case "group":
		g, readErr := scanProjectGroup(a.st.db.QueryRow(groupSelect+" WHERE id=?", id))
		if errors.Is(readErr, sql.ErrNoRows) {
			return nil, "", nil
		}
		if readErr != nil {
			return nil, "", readErr
		}
		payload, label = g.Group, g.Name
	case "project":
		var p *ProjectSyncRow
		p, err = a.st.GetProjectForSync(id)
		if err == nil {
			payload, label = toProjectPayload(*p, credentials), p.Name
		}
	case "run_profile", "workflow":
		var v script.Revision
		v, err = getRunProfile(a.st.db, kind, id)
		if err == nil {
			payload, label = v, "已移除的定义"
			if v.Flow != nil {
				label = v.Flow.Name
			}
			if v.Definition != nil {
				label = v.Definition.Name
			}
		}
	case "release_plan":
		var p release.Plan
		p, err = getReleasePlan(a.st.db, id)
		if err == nil {
			payload, label = p, p.Version
		}
	case "iteration":
		var it iterationRecord
		it, err = scanIteration(a.st.db.QueryRowContext(ctx, iterationSelect+" WHERE id=?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", nil
		}
		payload, label = it.iterationPayload, it.Title
	case "requirement":
		var r requirementRecord
		r, err = scanRequirement(a.st.db.QueryRowContext(ctx, requirementSelect+" WHERE id=?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", nil
		}
		payload, label = r.requirementPayload, r.Title
	case "milestone":
		var m *Milestone
		m, err = a.st.milestoneRow(id, true)
		if err == nil {
			payload, label = toMilestonePayload(*m), m.Title
		}
	case "task":
		var t *Task
		t, err = a.st.readTaskRowContext(ctx, id, true)
		if err == nil {
			payload, label = toTaskPayload(*t), t.Title
		}
	default:
		return nil, "", nil
	}
	if errors.Is(err, ErrNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	rec, err := encodeProjectRecord(kind, id, payload)
	if err != nil {
		return nil, "", err
	}
	return &rec, label, nil
}

// encodeProjectRecord 将 kind、id（string，实体类型和稳定标识）及 payload（any，已过滤的载荷）编码。
// 返回 syncer.ChangeRecord 和编码或哈希错误，保证全量、增量与冲突比较使用相同内容。
func encodeProjectRecord(kind, id string, payload any) (syncer.ChangeRecord, error) {
	// 整组拦截，避免只删去一条敏感命令后，其他设备将缺项当成用户删除。保留本机正文供手工修复。
	if p, ok := payload.(projectPayload); ok {
		if err := checkScriptCommands(p.Scripts); err != nil {
			return syncer.ChangeRecord{}, fmt.Errorf("项目 %s 无法同步或备份，%w", id, err)
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return syncer.ChangeRecord{}, err
	}
	hash, err := syncer.CanonicalHash(payload)
	if err != nil {
		return syncer.ChangeRecord{}, err
	}
	return syncer.ChangeRecord{EntityType: kind, EntityID: id, Hash: hash, Payload: raw}, nil
}

// ApplyRemote 在 ctx（context.Context）下按 base（*wbstore.SyncState，本地基线）合入 rec（syncer.ChangeRecord）。
// opts（syncer.ApplyOpts）提供权限和设备信息，返回 syncer.ApplyResult 与解析、读取或写入错误。
// 与导出共用同一规范化规则，避免将设备缓存或无关实体误算为本地差异。
func (a *ProjectsAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if err := a.st.enterProjectWrite(ctx, nil, false); err != nil {
		// 短时占用保留游标。路径和权限故障需要用户处理，不能伪装成可以无限等待的普通占用。
		if errors.Is(err, dbguard.ErrUnavailable) || ctx.Err() != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Deferred: true}, nil
	}
	defer a.st.endProjectWrite()
	// 直接注入后端时没有宿主列表拦截，仍要以延迟回执保留日志位置，不能把未恢复完的记录当作已合入。
	if err := a.requireRestoreComplete(ctx); err != nil {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	if err := checkFieldVersion(rec); err != nil {
		return syncer.ApplyResult{}, err
	}
	if !rec.Deleted {
		if err := checkPortableFields(rec.EntityType, rec.Payload); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	// 脱敏会改变正文与摘要。先核对发送端版本，只向事务传递显式提交的安全字段名。
	patch, err := legacyInput(rec, base)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	// 重入设备可能先收到旧快照，再收到原始墓碑。只接受清理过的身份对应的删除确认，
	// 保留未上传的本机墓碑。任务与里程碑在计划合入事务内做相同判断。
	if rec.EntityType == "project" || rec.EntityType == "release_plan" || (rec.EntityType == "run_profile" || rec.EntityType == "workflow") {
		retired, err := retiredByProject(a.st.db, rec.EntityType, rec.EntityID)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if retired {
			if rec.Deleted && (base == nil || !base.LocalDirty) {
				return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
			}
			return syncer.ApplyResult{}, nil
		}
	}
	// 无参回调仅读取当前实体，返回是否存在、哈希、内容、标签及错误。缺失与读取失败必须区分。
	loadLocal := func() (bool, string, json.RawMessage, string, error) {
		local, label, err := a.localRecord(ctx, rec.EntityType, rec.EntityID, opts.IncludeCredentials)
		if err != nil || local == nil {
			return false, "", nil, "", err
		}
		return true, local.Hash, local.Payload, label, nil
	}
	switch rec.EntityType {
	case "project":
		var p projectPayload
		if !rec.Deleted {
			if err := decodePortable(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			// 未知限制不能进冲突候选，避免旧版本无法表达限制时误选允许。
			if err := p.BriefTemplates.Validate(); err != nil {
				return syncer.ApplyResult{}, err
			}
			if err := p.Knowledge.Validate(); err != nil {
				return syncer.ApplyResult{}, err
			}
			if p.AIPolicy != "" && p.AIPolicy != "review" && p.AIPolicy != "disabled" {
				return syncer.ApplyResult{}, errors.New("不支持的项目 AI 限制")
			}
			if strings.TrimSpace(p.Name) == "" && (patch == nil || base == nil) {
				return syncer.ApplyResult{}, errors.New("项目同步记录缺少名称")
			}
			// 在生成冲突候选前拒绝身份歧义，不能等到用户选定候选才发现无法合入。
			if _, err := scriptProjection(rec.EntityID, p.Scripts); err != nil {
				return syncer.ApplyResult{}, err
			}
			// 冲突中心会直接保留远端载荷。旧端传入的认证片段必须在生成冲突副本前移除。
			// 旧端曾在关闭凭据时附带构建参数，写入冲突中心前按接收端权限重新规范化。
			redact := !opts.IncludeCredentials || !p.HasSecrets
			if redact {
				p.HasSecrets = false
				p.DefaultEnvVars = nil
				p.DefaultDockerConfig.BuildArgs = []EnvVar{}
				for i := range p.Scripts {
					p.Scripts[i].Env = nil
				}
			}
			remote, slug := repository.PortableRemote(p.RepoRemote), repository.GitHubSlug(p.GithubRepo)
			if redact || remote != p.RepoRemote || slug != p.GithubRepo {
				p.RepoRemote, p.GithubRepo = remote, slug
				rec.Payload, rec.Hash = syncer.MarshalAndHash(p)
			}
		}
		return a.applyProjectVersion(ctx, rec, p, base, opts, patch)

	case "deployment", "deploy_environment":
		if a.st.hooks.DeploymentSync == nil {
			return syncer.ApplyResult{}, errDeploymentUnavailable
		}
		return a.st.hooks.DeploymentSync.ApplyRemote(ctx, rec, base, opts)

	case "run_profile", "workflow", "release_plan":
		var p release.Plan
		var version script.Revision
		label := ""
		if !rec.Deleted && (rec.EntityType == "run_profile" || rec.EntityType == "workflow") {
			version, err = decodeRunProfile(rec.EntityType, rec.EntityID, rec.Payload)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			label = "已移除的定义"
			if version.Flow != nil {
				label = version.Flow.Name
			}
			if version.Definition != nil {
				label = version.Definition.Name
			}
			rec.Payload, rec.Hash = syncer.MarshalAndHash(version)
		} else if !rec.Deleted {
			var err error
			p, err = decodeReleasePlan(rec.EntityID, rec.Payload)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			rec.Payload, rec.Hash = syncer.MarshalAndHash(p)
			label = p.Version
		}
		// 内容决定身份，不同版本不会互相覆盖。同内容并发登记由通用合并规则收敛，父项目晚到时延后。
		result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModProjects, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts, LoadLocal: loadLocal,
			// 无参数，返回已校验版本名称供冲突界面展示，无异常。
			RemoteLabel: func() string { return label },
			// 无参数，仅写计划，返回是否已合入与存储错误，不登记本地出站。
			ApplyRemote: func() (bool, error) {
				var err error
				if rec.EntityType == "run_profile" || rec.EntityType == "workflow" {
					err = insertRunProfile(a.st.db, version, false)
				} else {
					_, err = insertReleasePlan(a.st.db, p, false)
				}
				if errors.Is(err, ErrNotFound) {
					return false, nil
				}
				return err == nil, err
			},
			// 无参数，按主键幂等删除计划，返回存储错误，保留本机执行流水。
			DeleteLocal:        func() error { return a.st.removeOwned(rec.EntityType, rec.EntityID, remoteRemoval) },
			DeferWhenUnapplied: true,
		})
		// 版本计划不可变，删除事务发现父批次时保留原计划并回推。若随后已由快照移除，则留到下一轮复核。
		if errors.Is(err, errProtectedParent) {
			exists, _, raw, label, readErr := loadLocal()
			if readErr != nil {
				return syncer.ApplyResult{}, readErr
			}
			if !exists {
				return syncer.ApplyResult{Deferred: true}, nil
			}
			return retainRecycled(rec, base, opts, raw, label), nil
		}
		return result, err

	case "group", "iteration", "requirement", "milestone", "task":
		return a.applyPlan(ctx, rec, base, opts, patch)
	}
	// 旧版账号已迁移到偏好通道，保留读兼容。未知实体不能视为已成功消费。
	if rec.EntityType == "git_account" {
		return syncer.ApplyResult{}, nil
	}
	return syncer.ApplyResult{}, errors.New("无法识别项目同步类型，请升级后重试")
}

var _ syncer.ConflictResolver = (*ProjectsAdapter)(nil)

// ApplyConflictPayload 在 ctx（context.Context）下将用户确认的冲突结果登记为本地变更。
// entityType、entityID（string）定位实体，payload（json.RawMessage）为所选内容，deleted（bool）表示删除。
// opts（syncer.ApplyOpts）决定凭据权限。返回解析、所有者处理或写入错误。
func (a *ProjectsAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if err := a.st.beginProjectWrite(); err != nil {
		return err
	}
	defer a.st.endProjectWrite()
	if err := a.requireRestoreComplete(ctx); err != nil {
		return err
	}
	if !deleted {
		if err := checkPortableFields(entityType, payload); err != nil {
			return err
		}
	}
	// 计划单项可在冲突中心回收。现存项目必须先预览，不能借冲突决议级联删除。部署仍交给其数据所有者。
	if deleted && entityType == "group" {
		return errors.New("请从项目组管理中解散项目组")
	}
	if deleted && (entityType == "iteration" || entityType == "requirement" || entityType == "milestone" || entityType == "task") {
		return a.st.recycleConflict(ctx, entityType, entityID)
	}
	if entityType == "deploy_environment" {
		owner, ok := a.st.hooks.DeploymentSync.(deploymentEnvironmentSyncV1)
		if !ok {
			return errDeploymentUnavailable
		}
		return owner.ResolveEnvironmentV1(ctx, entityID, deleted, payload)
	}
	if deleted && entityType != "deployment" {
		return a.st.removeOwned(entityType, entityID, conflictRemoval)
	}
	switch entityType {
	case "project":
		var p projectPayload
		if err := decodePortable(payload, &p); err != nil {
			return err
		}
		if err := p.Recycle.Validate(); err != nil {
			return err
		}
		return a.st.resolveProjectContent(ctx, fromProjectPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets)

	case "deployment":
		if a.st.hooks.DeploymentSync != nil {
			return a.st.hooks.DeploymentSync.ResolveConflict(ctx, entityID, deleted, payload, opts)
		}
		return errDeploymentUnavailable

	case "run_profile", "workflow":
		v, err := decodeRunProfile(entityType, entityID, payload)
		if err != nil {
			return err
		}
		if err = insertRunProfile(a.st.db, v, false); err != nil {
			return err
		}
		return a.st.RecordSyncChange(SyncModProjects, entityType, entityID, false)
	case "release_plan":
		p, err := decodeReleasePlan(entityID, payload)
		if err != nil {
			return err
		}
		if _, err = insertReleasePlan(a.st.db, p, false); err != nil {
			return err
		}
		return a.st.RecordSyncChange(SyncModProjects, "release_plan", entityID, false)

	case "group", "iteration", "requirement", "milestone", "task":
		return a.st.resolvePlanContent(ctx, entityType, entityID, payload)
	}
	return errors.New("无法识别项目冲突类型，请升级后重试")
}

var errDeploymentUnavailable = errors.New("部署同步能力不可用，已暂停处理含部署记录的项目同步")

// requireKnownPartitions 无参数，返回本机账本是否可由当前版本完整恢复的检查错误。不会修改游标或触发回填。
func (a *ProjectsAdapter) requireKnownPartitions() error {
	_, err := a.compatibleStates()
	return err
}

// compatibleStates 无参数，返回项目通道的基线列表或版本、能力、读取错误。
// 一次批量读取供完整导出与字段回填复用。检查所有基线，包括本机已无正文的实体，避免将未知对象误报为删除。
// 两个内核查询均为只读，不在项目事务内持有连接。外部分区由提供者校验其私有协议。
func (a *ProjectsAdapter) compatibleStates() ([]wbstore.SyncState, error) {
	states, err := a.st.wb.ListSyncStates(SyncModProjects)
	if err != nil {
		return nil, err
	}
	for i := range states {
		st := &states[i]
		if err = a.knownEntity(st.EntityType); err != nil {
			return nil, err
		}
		if err = checkLedgerVersion(st.EntityType, st); err != nil {
			return nil, err
		}
	}
	pending, err := a.st.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		return nil, err
	}
	for _, item := range pending {
		if err = a.knownEntity(item.EntityType); err != nil {
			return nil, err
		}
	}
	return states, nil
}

// knownEntity 接收 kind（账本类型），返回类型不兼容或提供者缺席错误。历史账号由原迁移流程接续。
// 本机已登记的部署必须能完整导出。只读预览外来快照时可独立展示缺席分区，不在此检查权限。
func (a *ProjectsAdapter) knownEntity(kind string) error {
	if (kind == "deployment" || kind == "deploy_environment") && a.st.hooks.DeploymentSync == nil {
		return errDeploymentUnavailable
	}
	return checkProjectKind(kind)
}

// checkProjectKind 接收 kind（协议中的类型名），返回类型不兼容错误。仅识别协议，不访问数据库或可选提供者。
// 在跳过历史墓碑前也必须检查，避免恢复时清理本机账本后无法再识别未来版本的删除事实。
func checkProjectKind(kind string) error {
	switch kind {
	case "group", "project", "task", "milestone", "release_plan", "run_profile", "workflow", "iteration", "requirement", iterationDeletionKind, requirementDeletionKind, projectDeletionKind, groupDeletionKind, taskDeletionKind, milestoneDeletionKind, "git_account", "deployment", "deploy_environment":
		return nil
	default:
		return errors.New("项目同步包含未知类型，请升级后再同步或恢复")
	}
}
