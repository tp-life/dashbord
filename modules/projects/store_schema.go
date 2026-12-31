// 项目模块的存储适配和版本迁移。旧库由宿主引导到 v1，后续版本仅在模块注册时执行。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	wbmodule "github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/hostkit/dbguard"
	"dashbord/modules/hostkit/sealjson"
	"dashbord/modules/projects/contract"
)

// ErrNotFound is returned when a requested project, milestone, task, or account does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModProjects    = "projects"
	SyncModPreferences = "preferences"
	SyncModSchedule    = "schedule"

	TypeProjectsChanged = "projects.changed"
	TypeScheduleChanged = "schedule.changed"

	GitProviderGitHub = "github"
	GitProviderGitLab = "gitlab"
	GitProviderGitea  = "gitea"

	NoReminder = -1
)

type scanner interface {
	Scan(dest ...any) error
}

type rowScanner = scanner

// GitAccount stores credentials and defaults for a remote Git hosting account.
type GitAccount struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Provider        string    `json:"provider"`
	BaseURL         string    `json:"base_url"`
	Username        string    `json:"username"`
	HasToken        bool      `json:"has_token"`
	DefaultProtocol string    `json:"default_protocol"`
	SSHKeyID        string    `json:"ssh_key_id"`
	ViaProxy        bool      `json:"via_proxy"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Token           string    `json:"-"`
}

type GitAccountInput struct {
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	BaseURL         string `json:"base_url"`
	Username        string `json:"username"`
	Token           string `json:"token"`
	ClearToken      bool   `json:"clear_token,omitempty"`
	DefaultProtocol string `json:"default_protocol"`
	SSHKeyID        string `json:"ssh_key_id"`
	ViaProxy        bool   `json:"via_proxy"`
}

type GitHubSettings struct {
	Token       string `json:"token"`
	PreferToken bool   `json:"prefer_token"`
}

type SSHKeyMaterial struct {
	ID         string
	Name       string
	PrivateKey string
	Passphrase string
}

// GitAccountStore abstracts global vs standalone Git account persistence.
type GitAccountStore interface {
	ListGitAccounts() ([]GitAccount, error)
	GetGitAccount(id string) (*GitAccount, error)
	CreateGitAccount(in GitAccountInput) (*GitAccount, error)
	UpdateGitAccount(id string, in GitAccountInput) (*GitAccount, error)
	DeleteGitAccount(id string) error
}

// DeploymentSyncV1 是项目侧的兼容分区端口，仅交换内核记录和操作结果。
// 部署所有者决定载荷、凭据和恢复事务。宿主缺少该端口时，已知的部署数据不能当作删除。
type DeploymentSyncV1 interface {
	ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error)
	ExportEntity(ctx context.Context, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error)
	ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error)
	ResolveConflict(ctx context.Context, entityID string, deleted bool, payload json.RawMessage, opts syncer.ApplyOpts) error
	RestoreSnapshot(ctx context.Context, recs []syncer.ChangeRecord, opts syncer.ApplyOpts) (int, error)
}

type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

// PlanCalendarItem mirrors a milestone/task occurrence surfaced to an external calendar/schedule module.
type PlanCalendarItem struct {
	ID            string     `json:"id"`
	Source        string     `json:"source"` // "task" | "milestone"
	Ref           string     `json:"ref"`
	Title         string     `json:"title"`
	Description   string     `json:"description,omitempty"`
	StartAt       time.Time  `json:"start_at"`
	EndAt         time.Time  `json:"end_at"`
	AllDay        bool       `json:"all_day"`
	Done          bool       `json:"done"`
	RemindMinutes int        `json:"remind_minutes"`
	RemindedAt    *time.Time `json:"reminded_at,omitempty"`
	ProjectID     string     `json:"project_id"`
	ProjectName   string     `json:"project_name"`
	Tab           string     `json:"tab"`
	LinkRef       string     `json:"link_ref"`
}

// SSHKeyChoiceV1 是项目对托管密钥候选的只读投影。只允许展示名称和选择标识，不承载指纹、密文或口令状态。
type SSHKeyChoiceV1 struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StoreHooks 绑定项目可选的宿主能力。项目不读取其他模块或宿主的私有表。
type StoreHooks struct {
	// OpenConflictsV1 以请求上下文和是否需要展示摘要为参数，返回当前分区完整索引或错误，不返回冲突正文。
	OpenConflictsV1 func(context.Context, bool) ([]wbstore.SyncConflict, error)
	// GitAccounts bridges global git_accounts (flagship) instead of standalone projects_git_accounts.
	GitAccounts GitAccountStore
	// SSHKeyChoicesV1 接收请求上下文，返回本机有托管材料的候选或查询错误。缺席时不访问其他模块的路由。
	SSHKeyChoicesV1 func(context.Context) ([]SSHKeyChoiceV1, error)
	// GetSSHKey 在实际执行时按标识读取单把密钥。候选列表不代表执行授权，也不能用缓存代替本次解析。
	GetSSHKey func(id string) (*SSHKeyMaterial, error)
	// DeploymentSync 仅在部署所有者已注册时装配。空端口表示无法取得历史实例，不能解释为实例已删除。
	DeploymentSync DeploymentSyncV1
	// RepoRefreshMinutes returns the host's configured background git auto-refresh interval (0 = disabled).
	RepoRefreshMinutes func() int
}

// Store 管理项目模块自己的数据及当前设备的写入保护。
type Store struct {
	// 只记录本进程在途请求，撤权或恢复快照时用于取消。
	aiRuns aiRunBook
	// 主库位置只供本机操作协调，不写入业务表、同步载荷或恢复副本。
	writeLocation dbguard.Location
	// 回执端口和恢复标志均为本机运行态，不持久化、不进入同步与备份。
	peerMu    sync.RWMutex
	peers     projectPeerPort
	restoring atomic.Bool
	// 快照可能复原完全相同的版本号。只在本机提交恢复后推进，防止旧窗口复用恢复前的选择。
	restoreEpoch atomic.Uint64
	// 串行化同一订阅者的事件投递与启动恢复。数据库唯一键负责跨实例去重。
	unlinkMu sync.Mutex
	// 视图实体在偏好通道独立登记。只串行本仓储的视图写入和补登，不占用项目回收锁。
	viewMu sync.Mutex
	// 键位、显示偏好与补登记串行，防止旧回执清除新待办。远端逐项合入也使用此锁。
	optionMu sync.Mutex
	// 串行本仓储任务增改、删除和补登记。数据库事务负责多连接写冲突，序号区分新旧操作。
	removalMu sync.Mutex
	wb        *wbstore.Store
	db        *sql.DB
	hooks     StoreHooks
	publish   func(events.Event)
}

// SetPublisher installs the event sink for contract.EventDeleted (normally the host bus's
// Publish). Every store instance bound to the same database should get one.
func (s *Store) SetPublisher(fn func(events.Event)) { s.publish = fn }

// notifyDeleted 通知本机服务和日程解除弱引用，部署实例及产物由部署所有者保留。
// projectID（string）为已删除项目，fromSync（bool）标明远端来源。无返回值，无发布端时跳过。
func (s *Store) notifyDeleted(projectID string, fromSync bool) {
	if s.publish == nil || projectID == "" {
		return
	}
	s.publish(events.Event{
		Type:    contract.EventDeleted,
		Source:  contract.ModuleID,
		Payload: contract.DeletedEvent{ProjectID: projectID, FromSync: fromSync},
	})
}

func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb, db: wb.DB()}
}

func (s *Store) SetHooks(h StoreHooks)     { s.hooks = h }
func (s *Store) Workbench() *wbstore.Store { return s.wb }
func (s *Store) DB() *sql.DB               { return s.db }

// RecordSyncChange 登记模块、实体类型、稳定标识（均为 string）和删除标记 deleted（bool）。
// 返回内核写入错误。内核独立管理出站表和逻辑时钟，只能在本模块提交并释放写锁后调用。
func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) error {
	if s.wb == nil {
		return errors.New("未连接同步存储")
	}
	return s.wb.RecordSyncChange(module, entityType, entityID, deleted)
}

// marshalEncryptedJSON 将 v（any，配置值）序列化成字符串，返回编码或加密错误。
// 未注入密钥的独立仓储保留原有明文兼容路径，旗舰写入统一使用本机密钥。
func (s *Store) marshalEncryptedJSON(v any) (string, error) {
	if s.wb != nil && s.wb.Cipher() != nil {
		return sealjson.Marshal(s.wb.Cipher(), v)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// unmarshalProtectedJSON 解码历史明文或加密 raw（string）到 dst（any，目标指针）。
// 空字段兼容旧库。返回解密或解析错误，防止损坏的凭据被当成空值重新写入和同步。
func (s *Store) unmarshalProtectedJSON(raw string, dst any) error {
	var c *crypto.Cipher
	if s.wb != nil {
		c = s.wb.Cipher()
	}
	if !sealjson.ReadLegacy(c, raw, dst) {
		return errors.New("项目配置解密或解析失败")
	}
	return nil
}

func (s *Store) GetGitHubSettings() (GitHubSettings, error) {
	var out GitHubSettings
	plain, ok, err := s.wb.GetSealedSetting("github")
	if err != nil || !ok || plain == "" {
		return out, err
	}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return GitHubSettings{}, err
	}
	out.Token = strings.TrimSpace(out.Token)
	return out, nil
}

// SaveGitHubSettings stores the settings; an empty token keeps the saved one unless clearToken is set.
func (s *Store) SaveGitHubSettings(g GitHubSettings, clearToken bool) error {
	cur, err := s.GetGitHubSettings()
	if err != nil {
		return err
	}
	g.Token = strings.TrimSpace(g.Token)
	if g.Token == "" && !clearToken {
		g.Token = cur.Token
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	if err := s.wb.SyncPutSealedSetting("github", string(raw)); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "github", false)
	return nil
}

func (s *Store) GetSSHKey(id string) (*SSHKeyMaterial, error) {
	if s.hooks.GetSSHKey == nil {
		return nil, errors.New("当前宿主未启用托管 SSH 密钥库")
	}
	return s.hooks.GetSSHKey(id)
}

// Migrations 是宿主旧版 v27 引导程序使用的包级入口。无参数，返回冻结的 v1 切片，无错误。
// 旧引导程序逐条执行但只记录版本 1，因此后续迁移必须留给模块注册阶段执行。
// 新调用方使用 (*Module).Migrations 获取完整迁移。
func Migrations() []wbmodule.Migration {
	return (&Module{}).Migrations()[:1:1]
}

// Migrations 无参数，返回按版本排序的项目迁移切片，构造时无错误且不读取模块运行状态。
// 由宿主在模块注册时串行执行事务，建表或索引失败会中止升级。
func (m *Module) Migrations() []wbmodule.Migration {
	return []wbmodule.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS projects_items (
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
	kind TEXT NOT NULL DEFAULT 'deploy',
	repo_remote TEXT NOT NULL DEFAULT '',
	github_repo TEXT NOT NULL DEFAULT '',
	default_branch TEXT NOT NULL DEFAULT '',
	git_account_id TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	note_id TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	pinned INTEGER NOT NULL DEFAULT 0,
	links_json TEXT NOT NULL DEFAULT '[]',
	git_cache_json TEXT NOT NULL DEFAULT '{}',
	scripts_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS projects_milestones (
	id             TEXT PRIMARY KEY,
	project_id     TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
	title          TEXT NOT NULL,
	description    TEXT NOT NULL DEFAULT '',
	due_at         DATETIME,
	done           INTEGER NOT NULL DEFAULT 0,
	remind_minutes INTEGER NOT NULL DEFAULT -1,
	reminded_at    DATETIME,
	sort_order     INTEGER NOT NULL DEFAULT 0,
	created_at     DATETIME NOT NULL,
	updated_at     DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_projects_milestones_project ON projects_milestones(project_id);

CREATE TABLE IF NOT EXISTS projects_tasks (
	id               TEXT PRIMARY KEY,
	project_id       TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
	milestone_id     TEXT REFERENCES projects_milestones(id) ON DELETE SET NULL,
	number           INTEGER NOT NULL,
	title            TEXT NOT NULL,
	description      TEXT NOT NULL DEFAULT '',
	status           TEXT NOT NULL DEFAULT 'todo',
	priority         INTEGER NOT NULL DEFAULT 0,
	due_at           DATETIME,
	all_day          INTEGER NOT NULL DEFAULT 1,
	remind_minutes   INTEGER NOT NULL DEFAULT -1,
	reminded_at      DATETIME,
	sort_order       INTEGER NOT NULL DEFAULT 0,
	closed_by_commit TEXT NOT NULL DEFAULT '',
	created_at       DATETIME NOT NULL,
	updated_at       DATETIME NOT NULL,
	done_at          DATETIME,
	UNIQUE(project_id, number)
);
CREATE INDEX IF NOT EXISTS idx_projects_tasks_project ON projects_tasks(project_id);
CREATE INDEX IF NOT EXISTS idx_projects_tasks_due ON projects_tasks(due_at);

CREATE TABLE IF NOT EXISTS projects_task_commits (
	task_id      TEXT NOT NULL REFERENCES projects_tasks(id) ON DELETE CASCADE,
	sha          TEXT NOT NULL,
	subject      TEXT NOT NULL DEFAULT '',
	author       TEXT NOT NULL DEFAULT '',
	at           DATETIME NOT NULL,
	closes       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (task_id, sha)
);

CREATE TABLE IF NOT EXISTS projects_git_accounts (
	id               TEXT PRIMARY KEY,
	name             TEXT NOT NULL,
	provider         TEXT NOT NULL,
	base_url         TEXT NOT NULL,
	username         TEXT NOT NULL DEFAULT '',
	token_enc        TEXT NOT NULL DEFAULT '',
	default_protocol TEXT NOT NULL DEFAULT 'https',
	ssh_key_id       TEXT NOT NULL DEFAULT '',
	via_proxy        INTEGER NOT NULL DEFAULT 0,
	created_at       DATETIME NOT NULL,
	updated_at       DATETIME NOT NULL
);
`,
			// tx（*sql.Tx）为迁移事务，补齐早期项目列，遇到首个无法升级的列返回错误。
			UpFunc: func(tx *sql.Tx) error {
				for _, c := range [][2]string{
					{"shared_paths_json", "TEXT NOT NULL DEFAULT '[]'"},
					{"kind", "TEXT NOT NULL DEFAULT 'deploy'"},
					{"repo_remote", "TEXT NOT NULL DEFAULT ''"},
					{"github_repo", "TEXT NOT NULL DEFAULT ''"},
					{"default_branch", "TEXT NOT NULL DEFAULT ''"},
					{"git_account_id", "TEXT NOT NULL DEFAULT ''"},
					{"tags_json", "TEXT NOT NULL DEFAULT '[]'"},
					{"note_id", "TEXT NOT NULL DEFAULT ''"},
					{"archived", "INTEGER NOT NULL DEFAULT 0"},
					{"pinned", "INTEGER NOT NULL DEFAULT 0"},
					{"links_json", "TEXT NOT NULL DEFAULT '[]'"},
					{"git_cache_json", "TEXT NOT NULL DEFAULT '{}'"},
					{"scripts_json", "TEXT NOT NULL DEFAULT '[]'"},
				} {
					if err := ensureColumnTx(tx, "projects_items", c[0], c[1]); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			// 按完整列顺序双向定位。索引可由任务重建，不新增用户数据、同步实体或备份字段。
			Version: 2,
			UpSQL:   "CREATE INDEX IF NOT EXISTS idx_projects_tasks_position ON projects_tasks(project_id, status, sort_order, number);",
		},
		{
			// 可携带的发布意图与设备执行流水分表。流水即使在回滚计划后也应保留，防止再次外发。
			// 新表属于项目内部，只有计划跟随父项目删除。模块注册在迁移事务内串行执行。
			Version: 3,
			UpSQL: `
CREATE TABLE projects_release_plans (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
 payload TEXT NOT NULL, needs_outbox INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_projects_release_plans_project ON projects_release_plans(project_id);
CREATE TABLE projects_release_receipts (
 target_key TEXT PRIMARY KEY, plan_id TEXT NOT NULL,
 local_tag INTEGER NOT NULL DEFAULT 0, remote_tag INTEGER NOT NULL DEFAULT 0,
 platform TEXT NOT NULL DEFAULT '' CHECK(platform IN ('','pending','done'))
);`,
		},
		{
			// 仅为研发概览增加可由本模块已有任务重建的索引，不改变数据、出站标识或备份格式。
			// 迁移事务由内核独占执行，任一索引失败时整体回滚。已完成任务无需参与待办排序。
			Version: 4,
			UpSQL: `
CREATE INDEX IF NOT EXISTS idx_projects_tasks_milestone_status ON projects_tasks(milestone_id,project_id,status);
CREATE INDEX IF NOT EXISTS idx_projects_tasks_focus ON projects_tasks(
 (status='doing'),(due_at IS NULL),due_at,priority DESC,updated_at DESC,id,project_id
) WHERE status!='done';`,
		},
		{
			// 本机同步恢复元数据，不是可携带的项目内容。事件只留随机回执，阻止重复投递再次解绑。
			// 任务仅依赖同模块项目，删除项目时清除旧更新意图，禁止级联到宿主账号。
			// 旧库只有整行版本，用其初始化已有绑定的本机时间。此后仅显式写账号字段才刷新绑定时间，
			// 避免改标题或置顶掩盖待处理的删除。远端恢复使用落库时间，不能受其他设备的时钟影响。
			// 触发器只写绑定时间列和本模块待办，不会递归触发自身，业务更新失败时一起回滚。
			Version: 5,
			UpSQL: `
CREATE TABLE projects_account_events (
 event_id TEXT PRIMARY KEY
);
CREATE TABLE projects_pending_unlinks (
 project_id TEXT PRIMARY KEY REFERENCES projects_items(id) ON DELETE CASCADE,
 changed_at DATETIME NOT NULL
);
ALTER TABLE projects_items ADD COLUMN account_bound_at DATETIME;
UPDATE projects_items SET account_bound_at=updated_at WHERE git_account_id<>'';
CREATE TRIGGER projects_initial_account_binding AFTER INSERT ON projects_items WHEN NEW.git_account_id<>''
BEGIN
 UPDATE projects_items SET account_bound_at=NEW.updated_at WHERE id=NEW.id;
END;
CREATE TRIGGER projects_cancel_pending_unlink AFTER UPDATE OF git_account_id ON projects_items
BEGIN
 UPDATE projects_items SET account_bound_at=CASE WHEN NEW.git_account_id<>'' THEN NEW.updated_at END WHERE id=NEW.id;
 DELETE FROM projects_pending_unlinks WHERE project_id=NEW.id;
END;`,
		},
		{
			// 本机删除登记不能外键关联已移除的行。顺序号在清空后也不复用，旧回执不能误清新待办。
			// 仅保留每个稳定标识最后一次操作。原实体重建时，在原写事务内撤销尚未发出的墓碑。
			// 任务还可能仅与里程碑解绑，关联重写或任务移除时要取消被取代的更新，不生成新出站。
			Version: 6,
			UpSQL: `
CREATE TABLE projects_pending_removals (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 entity_type TEXT NOT NULL CHECK(entity_type IN ('project','release_plan','task','milestone')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 deleted INTEGER NOT NULL CHECK(deleted=1 OR (deleted=0 AND entity_type='task')),
 changed_at DATETIME NOT NULL,
 UNIQUE(entity_type,entity_id)
);
CREATE TRIGGER projects_restore_project AFTER INSERT ON projects_items BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='project' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_restore_release_plan AFTER INSERT ON projects_release_plans BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='release_plan' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_restore_milestone AFTER INSERT ON projects_milestones BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='milestone' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_restore_task AFTER INSERT ON projects_tasks BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='task' AND entity_id=NEW.id;
END;
CREATE TRIGGER projects_replace_milestone_link AFTER UPDATE OF milestone_id ON projects_tasks BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='task' AND entity_id=NEW.id AND deleted=0;
END;
CREATE TRIGGER projects_remove_milestone_link AFTER DELETE ON projects_tasks BEGIN
 DELETE FROM projects_pending_removals WHERE entity_type='task' AND entity_id=OLD.id AND deleted=0;
END;`,
		},
		{
			// 旧记录使用空生命周期，原同步摘要不变。登记时间只服务本机故障恢复，不进入便携数据。
			// 视图只隐藏回收中的对象。保留真实里程碑外键，恢复时只显示仍属于它的任务。
			Version: 7,
			UpSQL: `
ALTER TABLE projects_tasks ADD COLUMN lifecycle_json TEXT NOT NULL DEFAULT '';
ALTER TABLE projects_tasks ADD COLUMN recycle_pending_at DATETIME;
ALTER TABLE projects_tasks ADD COLUMN recycled_at TEXT GENERATED ALWAYS AS (json_extract(NULLIF(lifecycle_json,''),'$.recycled_at')) VIRTUAL;
ALTER TABLE projects_milestones ADD COLUMN lifecycle_json TEXT NOT NULL DEFAULT '';
ALTER TABLE projects_milestones ADD COLUMN recycle_pending_at DATETIME;
ALTER TABLE projects_milestones ADD COLUMN recycled_at TEXT GENERATED ALWAYS AS (json_extract(NULLIF(lifecycle_json,''),'$.recycled_at')) VIRTUAL;
CREATE INDEX idx_projects_tasks_recycled ON projects_tasks(project_id,recycled_at DESC,id) WHERE recycled_at IS NOT NULL;
CREATE INDEX idx_projects_milestones_recycled ON projects_milestones(project_id,recycled_at DESC,id) WHERE recycled_at IS NOT NULL;
CREATE INDEX idx_projects_tasks_recycle_pending ON projects_tasks(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
CREATE INDEX idx_projects_milestones_recycle_pending ON projects_milestones(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
CREATE VIEW projects_live_milestones AS SELECT * FROM projects_milestones WHERE recycled_at IS NULL;
CREATE VIEW projects_live_tasks AS SELECT t.*,
 CASE WHEN EXISTS(SELECT 1 FROM projects_milestones m WHERE m.id=t.milestone_id AND m.recycled_at IS NOT NULL)
 THEN NULL ELSE t.milestone_id END AS active_milestone_id
 FROM projects_tasks t WHERE t.recycled_at IS NULL;
CREATE TRIGGER projects_milestone_visibility AFTER UPDATE OF lifecycle_json ON projects_milestones
 WHEN (OLD.recycled_at IS NULL)<>(NEW.recycled_at IS NULL) BEGIN
 UPDATE projects_tasks SET updated_at=NEW.updated_at WHERE project_id=NEW.project_id AND milestone_id=NEW.id;
END;`,
		},
		{
			// 父批次只改变整组对象的可见性，子项独立回收状态和真实外键不动。待登记时间只属于本机。
			// 重建旧视图使所有计划读路径共用父项条件。触发器更新编辑版本，拒绝回收前打开的旧草稿。
			Version: 8,
			UpSQL: `
ALTER TABLE projects_items ADD COLUMN lifecycle_json TEXT NOT NULL DEFAULT '';
ALTER TABLE projects_items ADD COLUMN recycle_pending_at DATETIME;
ALTER TABLE projects_items ADD COLUMN recycled_at TEXT GENERATED ALWAYS AS (json_extract(NULLIF(lifecycle_json,''),'$.recycled_at')) VIRTUAL;
CREATE INDEX idx_projects_items_recycled ON projects_items(recycled_at DESC,id DESC) WHERE recycled_at IS NOT NULL;
CREATE INDEX idx_projects_items_pending ON projects_items(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
CREATE VIEW projects_live_items AS SELECT * FROM projects_items WHERE recycled_at IS NULL;
DROP VIEW projects_live_tasks;
DROP VIEW projects_live_milestones;
CREATE VIEW projects_live_milestones AS SELECT m.* FROM projects_milestones m JOIN projects_live_items p ON p.id=m.project_id WHERE m.recycled_at IS NULL;
CREATE VIEW projects_live_tasks AS SELECT t.*,
 CASE WHEN EXISTS(SELECT 1 FROM projects_milestones m WHERE m.id=t.milestone_id AND m.recycled_at IS NOT NULL)
 THEN NULL ELSE t.milestone_id END AS active_milestone_id
 FROM projects_tasks t JOIN projects_live_items p ON p.id=t.project_id WHERE t.recycled_at IS NULL;
CREATE TRIGGER projects_batch_visibility AFTER UPDATE OF lifecycle_json ON projects_items
 WHEN (OLD.recycled_at IS NULL)<>(NEW.recycled_at IS NULL) BEGIN
 UPDATE projects_tasks SET updated_at=NEW.updated_at WHERE project_id=NEW.id;
 UPDATE projects_milestones SET updated_at=NEW.updated_at WHERE project_id=NEW.id;
END;`,
		},
		{
			// 恢复中断状态只属于本机。与项目正文同一事务提交，应用退出后仍可阻止半成品被同步或备份。
			// 不存正文和凭据，副本编号指向本机主密钥保护的文件，不参与同步、整机备份或模块快照。
			Version: 9,
			UpSQL: `CREATE TABLE projects_restore_pending (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 checkpoint TEXT NOT NULL,
 original_guard TEXT NOT NULL,
 ledger_pending INTEGER NOT NULL DEFAULT 0 CHECK(ledger_pending IN (0,1)),
 affected_json TEXT NOT NULL
);`,
		},
		{
			// 删除基线独立于内核游标与项目外键。模块恢复、项目清理或远端压缩都不能使旧任务或里程碑身份重新可用。
			// 只保存认证回收版本，随项目加密通道及备份携带。互斥触发器同时保护旧导入、幂等创建与冲突决议。
			Version: 10,
			UpSQL: `CREATE TABLE projects_plan_deletions (
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone')),
 entity_id TEXT NOT NULL CHECK(length(trim(entity_id))>0),
 proof TEXT NOT NULL CHECK(json_valid(proof) AND json_extract(proof,'$.entity_id') IS entity_id
   AND json_extract(proof,'$.entity_type') IS entity_type),
 PRIMARY KEY(entity_type,entity_id)
);
CREATE TRIGGER projects_block_deleted_task BEFORE INSERT ON projects_tasks
 WHEN EXISTS(SELECT 1 FROM projects_plan_deletions WHERE entity_type='task' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此任务已永久清理，请使用新的任务标识');
END;
CREATE TRIGGER projects_block_deleted_milestone BEFORE INSERT ON projects_milestones
 WHEN EXISTS(SELECT 1 FROM projects_plan_deletions WHERE entity_type='milestone' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此里程碑已永久清理，请使用新的里程碑标识');
END;
CREATE TRIGGER projects_block_live_proof BEFORE INSERT ON projects_plan_deletions
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'计划记录与删除基线冲突');
END;`,
		},
		{
			// 整批基线随 projects 独立加密传输和归档。成员索引从基线在同一事务重新生成，不另行上传。
			// 基线不能外键依赖已移除的项目。四类原始身份都需要防止旧导入或离线草稿直接重建。
			Version: 11,
			UpSQL: `CREATE TABLE projects_project_deletions(
 project_id TEXT PRIMARY KEY NOT NULL,
 proof TEXT NOT NULL CHECK(json_valid(proof) AND json_extract(proof,'$.project_id') IS project_id)
);
CREATE TABLE projects_deleted_members(
 entity_type TEXT NOT NULL CHECK(entity_type IN ('task','milestone','release_plan')),
 entity_id TEXT NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects_project_deletions(project_id),
 PRIMARY KEY(entity_type,entity_id)
);
CREATE INDEX idx_projects_deleted_members_parent ON projects_deleted_members(project_id);
CREATE TRIGGER projects_block_deleted_project BEFORE INSERT ON projects_items
 WHEN EXISTS(SELECT 1 FROM projects_project_deletions WHERE project_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此项目已永久清理');
END;
CREATE TRIGGER projects_index_deleted_members AFTER INSERT ON projects_project_deletions BEGIN
 SELECT RAISE(ABORT,'不能使用删除基线覆盖现有项目') WHERE EXISTS(SELECT 1 FROM projects_items WHERE id=NEW.project_id);
 INSERT INTO projects_deleted_members(entity_type,entity_id,project_id)
 SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]'),NEW.project_id FROM json_each(NEW.proof,'$.members');
END;
CREATE TRIGGER projects_block_live_member BEFORE INSERT ON projects_deleted_members
 WHEN (NEW.entity_type='task' AND EXISTS(SELECT 1 FROM projects_tasks WHERE id=NEW.entity_id))
 OR (NEW.entity_type='milestone' AND EXISTS(SELECT 1 FROM projects_milestones WHERE id=NEW.entity_id))
 OR (NEW.entity_type='release_plan' AND EXISTS(SELECT 1 FROM projects_release_plans WHERE id=NEW.entity_id)) BEGIN
 SELECT RAISE(ABORT,'项目删除基线包含仍在使用的子项');
END;
CREATE TRIGGER projects_block_batch_task BEFORE INSERT ON projects_tasks
 WHEN EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='task' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此任务所属项目已永久清理');
END;
CREATE TRIGGER projects_block_batch_milestone BEFORE INSERT ON projects_milestones
 WHEN EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='milestone' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此里程碑所属项目已永久清理');
END;
CREATE TRIGGER projects_block_batch_release BEFORE INSERT ON projects_release_plans
 WHEN EXISTS(SELECT 1 FROM projects_deleted_members WHERE entity_type='release_plan' AND entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'此版本计划所属项目已永久清理');
END;`,
		},
		{
			// 仅保存本机各用户的浏览器草稿专用密钥密文。工作台主密钥不会下发给浏览器。
			// 草稿和密钥均不进入同步、模块快照或整机备份。并发首次启用由主键裁决。
			Version: 12,
			UpSQL: `CREATE TABLE projects_local_draft_keys (
 owner_hash TEXT PRIMARY KEY NOT NULL,
 wrapped_key TEXT NOT NULL CHECK(length(wrapped_key)>0)
);`,
		},
		{
			// 仅保留每张卡片最后一次本机拖动的回执。操作和请求只存摘要，顺序号用于补登同事务调整的相邻卡片。
			// 任务物理清理时只级联删除本模块的临时回执，无业务正文，不参加同步、模块快照或整机备份。
			Version: 13,
			UpSQL: `CREATE TABLE projects_local_position_receipts (
 task_id TEXT PRIMARY KEY NOT NULL REFERENCES projects_tasks(id) ON DELETE CASCADE,
 operation_hash BLOB NOT NULL UNIQUE,
 request_hash BLOB NOT NULL,
 result_version DATETIME NOT NULL,
 changed INTEGER NOT NULL CHECK(changed>=0),
 first_seq INTEGER NOT NULL,
 last_seq INTEGER NOT NULL CHECK(last_seq>=first_seq)
);`,
		},
		{
			// 组与项目可以乱序到达。只保存原组标识，不设外键或删除级联，解散后按组状态投影为未分组。
			// 待登记时间只用于本机崩溃恢复，复用项目既有出站补登记流程，不随同步或备份传输。
			Version: 14,
			UpSQL: `CREATE TABLE projects_groups (
 id TEXT PRIMARY KEY NOT NULL,
 name TEXT NOT NULL,
 lifecycle_json TEXT NOT NULL DEFAULT '',
 updated_at DATETIME NOT NULL,
 recycle_pending_at DATETIME
);
CREATE INDEX projects_groups_pending ON projects_groups(recycle_pending_at) WHERE recycle_pending_at IS NOT NULL;
ALTER TABLE projects_items ADD COLUMN group_id TEXT NOT NULL DEFAULT '';
CREATE INDEX projects_items_group ON projects_items(group_id) WHERE group_id<>'';`,
		},
		{
			// 组清理基线独立保留，不能级联项目或依附已删除的组。仅 pending_at 是本机出站补登记标记。
			// 只读视图兼容原计划基线，不重建旧表和既有保护触发器，避免迁移时丢失未完成的删除。
			Version: 15,
			UpSQL: `CREATE TABLE projects_group_deletions (
 entity_id TEXT NOT NULL PRIMARY KEY CHECK(length(trim(entity_id))>0),
 proof TEXT NOT NULL CHECK(json_valid(proof) AND json_extract(proof,'$.entity_id') IS entity_id
   AND json_extract(proof,'$.entity_type') IS 'group'),
 pending_at DATETIME
);
CREATE INDEX projects_group_deletions_pending ON projects_group_deletions(pending_at) WHERE pending_at IS NOT NULL;
CREATE VIEW projects_individual_deletions AS
 SELECT entity_type,entity_id,proof FROM projects_plan_deletions
 UNION ALL SELECT 'group',entity_id,proof FROM projects_group_deletions;
CREATE TRIGGER projects_block_deleted_group BEFORE INSERT ON projects_groups
 WHEN EXISTS(SELECT 1 FROM projects_group_deletions WHERE entity_id=NEW.id) BEGIN
 SELECT RAISE(ABORT,'项目组已永久清理，不能恢复原标识');
END;
CREATE TRIGGER projects_block_live_group_proof BEFORE INSERT ON projects_group_deletions
 WHEN EXISTS(SELECT 1 FROM projects_groups WHERE id=NEW.entity_id)
 OR EXISTS(SELECT 1 FROM projects_items WHERE group_id=NEW.entity_id) BEGIN
 SELECT RAISE(ABORT,'项目组或原关联仍在使用');
END;
CREATE TRIGGER projects_block_retired_group_insert BEFORE INSERT ON projects_items
 WHEN NEW.group_id<>'' AND EXISTS(SELECT 1 FROM projects_group_deletions WHERE entity_id=NEW.group_id) BEGIN
 SELECT RAISE(ABORT,'不能关联已经永久清理的项目组');
END;
CREATE TRIGGER projects_block_retired_group_update BEFORE UPDATE OF group_id ON projects_items
 WHEN NEW.group_id<>'' AND EXISTS(SELECT 1 FROM projects_group_deletions WHERE entity_id=NEW.group_id) BEGIN
 SELECT RAISE(ABORT,'不能关联已经永久清理的项目组');
END;`,
		},
		{
			// 命名视图属于全局偏好通道，数据由项目模块持有。组标识只是筛选条件，解散组不能级联清掉用户视图。
			// 空正文保留已删除身份，防止迟到的创建重试复活旧视图。并发版本及补登时间均不随备份传递。
			Version: 16,
			UpSQL: `CREATE TABLE projects_list_views (
 id TEXT PRIMARY KEY NOT NULL,
 body TEXT CHECK(body IS NULL OR json_valid(body)),
 revision TEXT NOT NULL,
 pending_at DATETIME
);
CREATE INDEX projects_list_views_pending ON projects_list_views(pending_at) WHERE pending_at IS NOT NULL;`,
		},
		{
			// 阶段和暂停前的原值为一个不可拆分字段。旧项目没有阶段依据，保留空值直到用户指定。
			// 归档沿用独立标记，解除归档时不重置阶段。回执按计划汇总只需要本机索引。
			Version: 17,
			UpSQL: `ALTER TABLE projects_items ADD COLUMN stage TEXT NOT NULL DEFAULT ''
 CHECK(stage IN ('','idea','planning','development','maintenance','paused:idea','paused:planning','paused:development','paused:maintenance'));
CREATE INDEX projects_release_receipts_plan ON projects_release_receipts(plan_id);`,
		},
		{
			// 仅本机分页使用的失效标记。和目录编辑在同一事务内更换，不进入同步、备份或项目版本。
			// 频繁重建的 Git 缓存不改变项目集合，不能让后台定时探测持续使后续页失效。
			Version: 18,
			UpSQL: `CREATE TABLE projects_list_revision (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), revision TEXT NOT NULL
);
INSERT INTO projects_list_revision VALUES(1,hex(randomblob(16)));
CREATE TRIGGER projects_list_added AFTER INSERT ON projects_items BEGIN
 UPDATE projects_list_revision SET revision=hex(randomblob(16));
END;
CREATE TRIGGER projects_list_removed AFTER DELETE ON projects_items BEGIN
 UPDATE projects_list_revision SET revision=hex(randomblob(16));
END;
CREATE TRIGGER projects_list_edited AFTER UPDATE OF id,updated_at,recycled_at,archived,stage,group_id ON projects_items BEGIN
 UPDATE projects_list_revision SET revision=hex(randomblob(16));
END;`,
		},
		{
			// 键位归项目模块所有，经偏好通道按动作同步。空串表示停用，空值表示已删除覆盖并恢复默认。
			// 版本与待登记时间仅用于本机并发控制和崩溃恢复，不导出。
			Version: 19,
			UpSQL: `CREATE TABLE projects_shortcuts (
 action TEXT PRIMARY KEY NOT NULL,
 binding TEXT,
 revision TEXT NOT NULL,
 pending_at DATETIME
);`,
		},
		{
			// 每个预设或单项覆盖独占一个偏好身份。与业务表无外键，删除覆盖不删除项目数据。
			// 与键位共用本机登记逻辑，空值仅保留删除的并发版本，不导出临时状态。
			Version: 20,
			UpSQL: `CREATE TABLE projects_display_options (
 action TEXT PRIMARY KEY NOT NULL,
 binding TEXT,
 revision TEXT NOT NULL,
 pending_at DATETIME
);`,
		},
		{
			// 最近计划按更新时间各取少量记录。只为可见行维护顺序，回收与恢复由同一写事务自动更新索引。
			// 索引不含标题或正文，属于本机可重建结构，不参与同步和备份载荷。
			Version: 21,
			UpSQL: `CREATE INDEX projects_tasks_latest ON projects_tasks(updated_at DESC,id) WHERE recycled_at IS NULL;
CREATE INDEX projects_milestones_latest ON projects_milestones(updated_at DESC,id) WHERE recycled_at IS NULL;
CREATE INDEX projects_milestones_due ON projects_milestones(due_at,id) WHERE recycled_at IS NULL;`,
		},
		{
			// 由内核持有迁移事务，原任务（含回收项）按通用读取，不改编辑版本、不触发全量出站。
			// 可见任务视图已投影任务所有列。组合索引同时服务跨项目和单项目的类型筛选。
			Version: 22,
			UpSQL: `ALTER TABLE projects_tasks ADD COLUMN task_type TEXT NOT NULL DEFAULT 'general';
CREATE INDEX projects_tasks_type ON projects_tasks(task_type,project_id,sort_order,number) WHERE recycled_at IS NULL;`,
		},
		// 新增项目需求，并将原有回收、清理基线和出站机制扩展到需求实体。
		{Version: 23, UpSQL: requirementSchema},
		// 旧任务按空明细读取，已有版本和出站标记保持不变。
		{Version: 24, UpSQL: taskWorkSchema},
		// 布局随项目配置，完成前所在列随任务。迁移不改变旧卡片的状态、编号和时间。
		{Version: 25, UpSQL: boardSchema},
		// 迭代独立于里程碑；旧任务默认未分配，保留原版本与待登记水位。
		{Version: 26, UpSQL: iterationSchema},
		// v27 在模块迁移事务内追加，旧任务按原列计算，空权重沿用等权。进度由当前范围派生，不保存快照值。
		{Version: 27, UpSQL: `
ALTER TABLE projects_milestones ADD COLUMN weight INTEGER CHECK(weight IS NULL OR (typeof(weight)='integer' AND weight BETWEEN 0 AND 1000000));
ALTER TABLE projects_tasks ADD COLUMN end_reason TEXT NOT NULL DEFAULT '' CHECK(end_reason='' OR (end_reason='cancelled' AND status='done'));
-- 全项目件数统计先排除取消和回收，再排除仍有有效子项的父任务。子项可属于另一目标。
CREATE VIEW projects_effective_tasks AS
 SELECT t.id,t.project_id,t.active_milestone_id AS milestone_id,t.status FROM projects_live_tasks t
 WHERE t.end_reason='' AND NOT EXISTS (
 SELECT 1 FROM projects_live_tasks c WHERE c.project_id=t.project_id AND c.parent_task_id=t.id AND c.end_reason=''
 AND c.id<>t.id AND t.parent_task_id IS NULL);`},
		// v28 只对可重建的编号查询加索引，旧任务不生成改号记录，既有删除凭证保留原摘要。
		{Version: 28, UpSQL: taskNumberSchema},
		{Version: 29, UpSQL: runProfileSchema},
		{Version: 30, UpSQL: workflowSchema},
		// v31 仅保存本机密钥加密的设备与工作树覆盖，不参与项目同步或便携备份。项目永久删除才级联清理。
		{Version: 31, UpSQL: `CREATE TABLE projects_profile_inputs(
 project_id TEXT NOT NULL REFERENCES projects_items(id) ON DELETE CASCADE,
 profile_id TEXT NOT NULL,
 scope TEXT NOT NULL,
 revision TEXT NOT NULL,
 sealed TEXT NOT NULL CHECK(substr(sealed,1,7)='enc:v1:'),
 PRIMARY KEY(project_id,profile_id,scope)
 );`},
		// v32 在内核独占迁移事务中追加本机回执的核实时间，旧回执没有可靠时刻，留空。设备执行证据不进入同步和备份。
		{Version: 32, UpSQL: `ALTER TABLE projects_release_receipts ADD COLUMN verified_at TEXT NOT NULL DEFAULT '';`},
		// 项目只同步外发限制。空值兼容旧版逐次预览，任何状态都不直接授予模型调用权。
		{Version: 33, UpSQL: `ALTER TABLE projects_items ADD COLUMN ai_policy TEXT NOT NULL DEFAULT '' CHECK(ai_policy IN ('','disabled','review'));`},
		// 资料引用附属于项目，单项版本包含解除历史。正文和标题仅由笔记所有者保存，不建跨模块外键。
		{Version: 34, UpSQL: `ALTER TABLE projects_items ADD COLUMN knowledge_json TEXT NOT NULL DEFAULT '{}';`},
		// v35 由内核在独占迁移事务中建立跨项目时间排序索引。索引仅由原始行重建，无需额外同步或备份。
		{Version: 35, UpSQL: `
CREATE INDEX projects_activity_tasks ON projects_tasks(updated_at DESC,project_id,id) WHERE recycled_at IS NULL;
CREATE INDEX projects_activity_requirements ON projects_requirements(updated_at DESC,project_id,id) WHERE recycled_at IS NULL;
CREATE INDEX projects_activity_commits ON projects_task_commits(at DESC,sha,task_id);
CREATE INDEX projects_activity_commit_owner ON projects_task_commits(sha,task_id);
CREATE INDEX projects_activity_runs ON projects_workflow_runs(updated_at DESC,project_id,id);
CREATE INDEX projects_activity_plans ON projects_release_plans(project_id,id);`},
		// 仅本机活动。由原编辑事务追加，远端合入和恢复不模拟本机用户操作。
		{Version: 36, UpSQL: planActivitySchema},
		// 交接模板归属项目，迁移事务只增加空集合，不补造用户模板和出站。旧项目首次明确保存后再同步。
		{Version: 37, UpSQL: `ALTER TABLE projects_items ADD COLUMN brief_templates_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(brief_templates_json) AND json_type(brief_templates_json)='object');`},
		// v38 由内核在模块迁移事务内建立本机索引。混合工作列允许待办和进行中交错，
		// 按完成与否分区后才能直接按位置、编号寻找邻居。表达式须与 columnFilter 的判断一致。
		// 只索引未回收任务，不改卡片正文、版本或出站。索引随数据库重建，不进入同步和备份载荷。
		{Version: 38, UpSQL: `CREATE INDEX projects_board_neighbors
 ON projects_tasks(project_id, (status='done'), sort_order, number) WHERE recycled_at IS NULL;`},
		// v39 仅索引未归档且声明了 GitHub 仓库的可见项目，空闲轮询无需扫描未绑定项目或排序。
		// 内核在独占迁移事务中建索引，后续归档、回收与改绑随原写事务生效。不改正文或出站，索引无需同步和备份。
		{Version: 39, UpSQL: `CREATE INDEX projects_ci_watch ON projects_items(created_at DESC,id)
 WHERE archived=0 AND github_repo<>'' AND recycled_at IS NULL;`},
		// v40 按分页顺序保存前置候选的检索字段。稀疏子串仍需遍历，但不必逐条取回任务正文和工作明细。
		// 模块迁移事务独占建索引，之后改名、重编号、回收与恢复均随原事务维护，不新增出站。
		// 索引可以从项目数据重建，排除在项目同步和备份载荷之外。
		{Version: 40, UpSQL: `CREATE INDEX projects_prerequisite_search
 ON projects_tasks(id,lower(title),project_id,number) WHERE recycled_at IS NULL;`},
	}
}

// ensureColumnTx 接收迁移事务、表名、列名和列定义，返回读取或加列错误。仅在独占迁移期间检查并补齐旧列。
func ensureColumnTx(tx *sql.Tx, table, column, colType string) error {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, colType))
	return err
}

func nullID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func timeArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)

func normalizeSlug(slug, fallbackName string) string {
	s := strings.TrimSpace(slug)
	if s == "" {
		s = strings.TrimSpace(fallbackName)
	}
	s = strings.ToLower(s)
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = fmt.Sprintf("app-%d", time.Now().Unix())
	}
	return s
}

func normalizeDockerConfig(cfg *DockerConfig) {
	if cfg == nil {
		return
	}
	if cfg.DeployMode == "" {
		cfg.DeployMode = "dockerfile"
	}
	if cfg.RestartPolicy == "" {
		cfg.RestartPolicy = "unless-stopped"
	}
	if cfg.Ports == nil {
		cfg.Ports = []string{}
	}
	if cfg.Volumes == nil {
		cfg.Volumes = []string{}
	}
	if cfg.BuildArgs == nil {
		cfg.BuildArgs = []EnvVar{}
	}
}

func NormalizeSharedPaths(in []SharedPathRule) []SharedPathRule {
	if len(in) == 0 {
		return []SharedPathRule{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]SharedPathRule, 0, len(in))
	for _, r := range in {
		p := strings.TrimSpace(strings.ReplaceAll(r.Path, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		p = strings.Trim(p, "/")
		p = path.Clean(p)
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") {
			continue
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		mode := strings.TrimSpace(r.Mode)
		if mode != SharedModeProtectedConfig {
			mode = SharedModeSeedOnce
		}
		out = append(out, SharedPathRule{Path: p, Mode: mode})
	}
	return out
}

// deploymentEnvironmentSyncV1 是兼容分区的独立扩展。项目仅转发版本化信封，不解析环境字段、访问部署表或推断风险。
type deploymentEnvironmentSyncV1 interface {
	// ExportEnvironmentV1 接收 ctx（请求）和 id（稳定键），返回便携记录、缺失或导出错误。
	ExportEnvironmentV1(ctx context.Context, id string) (*syncer.ChangeRecord, error)
	// ResolveEnvironmentV1 接收 ctx（用户选择）、id（稳定键）、deleted（删除意图）及 payload（原始正文），返回所属模块的决定。
	ResolveEnvironmentV1(ctx context.Context, id string, deleted bool, payload json.RawMessage) error
}
