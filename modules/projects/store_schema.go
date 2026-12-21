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
	"time"

	wbmodule "github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// ErrNotFound is returned when a requested project, milestone, task, or account does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModProjects    = "projects"
	SyncModPreferences = "preferences"
	SyncModSchedule    = "schedule"

	TypeProjectsChanged = "projects.changed"
	TypeScheduleChanged = "schedule.changed"

	SharedModeSeedOnce        = "seed_once"
	SharedModeProtectedConfig = "protected_config"

	GitProviderGitHub = "github"
	GitProviderGitLab = "gitlab"
	GitProviderGitea  = "gitea"

	NoReminder = -1
)

type scanner interface {
	Scan(dest ...any) error
}

type rowScanner = scanner

type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type DockerConfig struct {
	DeployMode    string   `json:"deploy_mode"`
	Image         string   `json:"image"`
	Dockerfile    string   `json:"dockerfile"`
	ComposeFile   string   `json:"compose_file"`
	ContainerName string   `json:"container_name"`
	Ports         []string `json:"ports"`
	Volumes       []string `json:"volumes"`
	Network       string   `json:"network"`
	RestartPolicy string   `json:"restart_policy"`
	Command       string   `json:"command"`
	ExtraArgs     string   `json:"extra_args"`
	PullAlways    bool     `json:"pull_always"`
	BuildArgs     []EnvVar `json:"build_args"`
}

type ArtifactMapping struct {
	Source     string `json:"source"`
	Target     string `json:"target"`
	Executable bool   `json:"executable"`
}

type SharedPathRule struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

type ProjectLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Project struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Slug                string            `json:"slug"`
	ServiceType         string            `json:"service_type"`
	Description         string            `json:"description"`
	LocalDir            string            `json:"local_dir"`
	BuildCommand        string            `json:"build_command"`
	ArtifactMappings    []ArtifactMapping `json:"artifact_mappings"`
	IgnorePatterns      []string          `json:"ignore_patterns"`
	SharedPaths         []SharedPathRule  `json:"shared_paths"`
	DefaultRemoteDir    string            `json:"default_remote_dir"`
	DefaultExecStart    string            `json:"default_exec_start"`
	PostExtractCmd      string            `json:"post_extract_cmd"`
	KeepReleases        int               `json:"keep_releases"`
	DefaultEnvVars      []EnvVar          `json:"default_env_vars"`
	DefaultDockerConfig DockerConfig      `json:"default_docker_config"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`

	Kind          string        `json:"kind"`
	RepoRemote    string        `json:"repo_remote"`
	GithubRepo    string        `json:"github_repo"`
	DefaultBranch string        `json:"default_branch"`
	GitAccountID  string        `json:"git_account_id"`
	Tags          []string      `json:"tags"`
	NoteID        string        `json:"note_id"`
	Archived      bool          `json:"archived"`
	Pinned        bool          `json:"pinned"`
	Links         []ProjectLink `json:"links"`
	Git           *GitSnapshot  `json:"git,omitempty"`
}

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

// DeploymentSyncBridge is optionally injected by flagship Dashbord so ProjectsAdapter preserves
// 100% wire compatibility for legacy `entityType="deployment"` records inside SyncModProjects
// without coupling modules/projects to the deploy module.
type DeploymentSyncBridge interface {
	ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error)
	ExportEntity(ctx context.Context, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error)
	ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error)
	ResolveConflict(ctx context.Context, entityID string, deleted bool, payload json.RawMessage, opts syncer.ApplyOpts) error
	RestoreSnapshot(ctx context.Context, recs []syncer.ChangeRecord, opts syncer.ApplyOpts) (int, error)
}

// NoteSummaryItem is a minimal note node returned by NoteTreeBridge for project doc trees.
type NoteSummaryItem struct {
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon"`
	Pinned    bool      `json:"pinned"`
	SortOrder int       `json:"sort_order"`
	Locked    bool      `json:"locked"`
	Excerpt   string    `json:"excerpt,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NoteTreeBridge lets projects display its linked note subtree without importing modules/notes.
type NoteTreeBridge interface {
	GetNote(id string) (*NoteSummaryItem, error)
	ListNotes() ([]NoteSummaryItem, error)
}

// LLMMessage / LLMRequest / LLMResult / LLMStreamer power optional AI commit/diagnose/summary/plan features.
type LLMMessage struct {
	Role    string
	Content string
}

type LLMRequest struct {
	System    string
	Messages  []LLMMessage
	MaxTokens int
}

type LLMResult struct {
	Text  string
	Model string
}

type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error)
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

// StoreHooks installs optional host callbacks for cross-module weak references and credential bridges.
type StoreHooks struct {
	// OnProjectDeleted clears cross-module weak refs (deployments, artifacts, local_services, schedule).
	// When fromSync is false, the host may emit sync outbox updates for affected entities.
	OnProjectDeleted func(projectID string, fromSync bool)
	// GitAccounts bridges global git_accounts (flagship) instead of standalone projects_git_accounts.
	GitAccounts GitAccountStore
	// GetSSHKey resolves an optional managed SSH private key by ID for SSH git clone/fetch/push.
	GetSSHKey func(id string) (*SSHKeyMaterial, error)
	// DeploymentSync bridges legacy deployment entities into ProjectsAdapter.
	DeploymentSync DeploymentSyncBridge
	// RepoRefreshMinutes returns the host's configured background git auto-refresh interval (0 = disabled).
	RepoRefreshMinutes func() int
}

// Store encapsulates SQLite persistence for the standalone projects module.
type Store struct {
	wb    *wbstore.Store
	db    *sql.DB
	hooks StoreHooks
}

func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb, db: wb.DB()}
}

func (s *Store) SetHooks(h StoreHooks) { s.hooks = h }
func (s *Store) Workbench() *wbstore.Store { return s.wb }
func (s *Store) DB() *sql.DB               { return s.db }

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if s.wb != nil {
		_ = s.wb.RecordSyncChange(module, entityType, entityID, deleted)
	}
}

const encPrefix = "enc:"

func (s *Store) marshalEncryptedJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if s.wb != nil && s.wb.Cipher() != nil {
		enc, err := s.wb.Cipher().Encrypt(string(raw))
		if err != nil {
			return "", err
		}
		return encPrefix + enc, nil
	}
	return string(raw), nil
}

func (s *Store) unmarshalProtectedJSON(raw string, dst any) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if strings.HasPrefix(raw, encPrefix) {
		if s.wb != nil && s.wb.Cipher() != nil {
			if dec, err := s.wb.Cipher().Decrypt(strings.TrimPrefix(raw, encPrefix)); err == nil {
				_ = json.Unmarshal([]byte(dec), dst)
			}
		}
		return
	}
	plain := raw
	if s.wb != nil && s.wb.Cipher() != nil && !strings.HasPrefix(raw, "[") && !strings.HasPrefix(raw, "{") {
		if dec, err := s.wb.Cipher().Decrypt(raw); err == nil {
			plain = dec
		}
	}
	_ = json.Unmarshal([]byte(plain), dst)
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
	return out, nil
}

func (s *Store) SaveGitHubSettings(g GitHubSettings, syncable ...bool) error {
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	if err := s.wb.SyncPutSealedSetting("github", string(raw)); err != nil {
		return err
	}
	emit := true
	if len(syncable) > 0 {
		emit = syncable[0]
	}
	if emit {
		s.RecordSyncChange(SyncModPreferences, "pref", "github", false)
	}
	return nil
}

func (s *Store) GetSSHKey(id string) (*SSHKeyMaterial, error) {
	if s.hooks.GetSSHKey == nil {
		return nil, errors.New("当前宿主未启用托管 SSH 密钥库")
	}
	return s.hooks.GetSSHKey(id)
}

// Migrations returns the idempotent SQLite schema migrations owned by the projects module.
// Every table strictly follows the "projects_*" Workbench namespace contract.
func Migrations() []wbmodule.Migration {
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
	}
}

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
