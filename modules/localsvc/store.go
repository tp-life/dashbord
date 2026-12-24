package localsvc

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/hostkit/sealjson"
	"dashbord/modules/localsvc/contract"
)

// ErrNotFound is returned when a requested local service does not exist.
var ErrNotFound = errors.New("not found")

// Store is the local services module's data access over the host kernel store.
//
// Multi-device sync (AGENTS.md 1.1-3 — explicitly excluded): local_services and the "local"
// settings row describe processes, units and a sudo password of this machine only.
type Store struct {
	wb     *wbstore.Store
	db     *sql.DB
	cipher *crypto.Cipher
}

// NewStore binds the local services store to the host kernel's *wbstore.Store.
func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb, db: wb.DB(), cipher: wb.Cipher()} }

// Local service kinds managed by the "local" module.
const (
	LocalKindSystemd = contract.KindSystemd
	LocalKindLaunchd = contract.KindLaunchd
	LocalKindBrew    = contract.KindBrew
	LocalKindDocker  = contract.KindDocker
	LocalKindProcess = "process" // spawned & supervised by dashbord
	LocalKindAttach  = "attach"  // bound to an already running process by match rules
)

var validLocalKinds = map[string]bool{
	LocalKindSystemd: true, LocalKindLaunchd: true, LocalKindBrew: true,
	LocalKindDocker: true, LocalKindProcess: true, LocalKindAttach: true,
}

// ErrDuplicateLocalService is returned when the same kind+scope+ref is already managed.
var ErrDuplicateLocalService = errors.New("该服务已经纳管，无需重复添加")

// LocalMatchRule selects running processes for "attach" services. Every non-empty field must match.
type LocalMatchRule struct {
	PID          int    `json:"pid,omitempty"`
	Name         string `json:"name,omitempty"`          // exact process name
	CmdlineRegex string `json:"cmdline_regex,omitempty"` // regexp against the full command line
	Port         int    `json:"port,omitempty"`          // process listening on this TCP port
}

func (m LocalMatchRule) IsEmpty() bool {
	return m.PID == 0 && m.Name == "" && m.CmdlineRegex == "" && m.Port == 0
}

// LocalServiceSpec holds kind-specific settings.
type LocalServiceSpec struct {
	// process / attach (optional start command for attach)
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Cwd       string   `json:"cwd,omitempty"`
	Restart   string   `json:"restart,omitempty"` // never | on-failure | always
	AutoStart bool     `json:"autostart,omitempty"`
	// Build runs before the command on 重新构建并重启 (process): e.g. "make build". Plain starts,
	// crash restarts and start-with-dashbord run the existing build.
	Build string `json:"build,omitempty"`
	// attach
	Match LocalMatchRule `json:"match,omitempty"`
	// optional log file to tail (attach / launchd without StandardOutPath)
	LogPath string `json:"log_path,omitempty"`
	// docker: "docker" | "podman"
	Engine string `json:"engine,omitempty"`
}

type LocalService struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	GroupName   string           `json:"group_name"`
	Kind        string           `json:"kind"`
	Ref         string           `json:"ref"`   // unit / label / formula / container name
	Scope       string           `json:"scope"` // system | user (systemd/launchd); empty otherwise
	Spec        LocalServiceSpec `json:"spec"`
	EnvVars     []EnvVar         `json:"env_vars"`
	ConfigPaths []string         `json:"config_paths"`
	Notes       string           `json:"notes"`
	// ProjectID links a service run from a project (项目 › 本机运行); empty otherwise.
	ProjectID string    `json:"project_id"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	localRefRe   = regexp.MustCompile(`^[A-Za-z0-9@._:+\-/\\]{1,200}$`)
	localScopeOK = map[string]bool{"": true, "system": true, "user": true}
)

func normalizeLocalService(in *LocalService) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Kind = strings.TrimSpace(in.Kind)
	in.Ref = strings.TrimSpace(in.Ref)
	in.Scope = strings.TrimSpace(in.Scope)
	in.GroupName = strings.TrimSpace(in.GroupName)
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if !validLocalKinds[in.Kind] {
		return fmt.Errorf("未知的服务类型: %q", in.Kind)
	}
	if !localScopeOK[in.Scope] {
		return fmt.Errorf("非法的 scope: %q", in.Scope)
	}
	if in.GroupName == "" {
		in.GroupName = "默认分组"
	}
	switch in.Kind {
	case LocalKindProcess:
		in.Ref = ""
		if strings.TrimSpace(in.Spec.Command) == "" {
			return errors.New("自定义进程必须填写启动命令")
		}
	case LocalKindAttach:
		in.Ref = ""
		if in.Spec.Match.IsEmpty() {
			return errors.New("绑定运行中进程至少需要一个匹配条件（PID / 进程名 / 命令行 / 端口）")
		}
		if in.Spec.Match.CmdlineRegex != "" {
			if _, err := regexp.Compile(in.Spec.Match.CmdlineRegex); err != nil {
				return fmt.Errorf("命令行正则无效: %w", err)
			}
		}
	default:
		if !localRefRe.MatchString(in.Ref) || strings.HasPrefix(in.Ref, "-") {
			return fmt.Errorf("非法的服务标识: %q", in.Ref)
		}
	}
	switch in.Spec.Restart {
	case "", "never", "on-failure", "always":
	default:
		return fmt.Errorf("非法的重启策略: %q", in.Spec.Restart)
	}
	if in.Name == "" {
		in.Name = in.Ref
	}
	if in.Name == "" {
		in.Name = strings.TrimSpace(in.Spec.Command)
	}
	if in.Name == "" {
		return errors.New("服务名称不能为空")
	}
	cleaned := make([]string, 0, len(in.ConfigPaths))
	seen := map[string]bool{}
	for _, p := range in.ConfigPaths {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
			return fmt.Errorf("配置文件路径必须是绝对路径: %q", p)
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	in.ConfigPaths = cleaned
	if in.EnvVars == nil {
		in.EnvVars = []EnvVar{}
	}
	return nil
}

// UnlinkProject clears a deleted project from the local services linked to it (projects.deleted).
// Local services are machine-local, so nothing is recorded for sync.
func (s *Store) UnlinkProject(projectID string) error {
	if projectID == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE local_services SET project_id='' WHERE project_id=?`, projectID)
	return err
}

const localServiceCols = `id, name, group_name, kind, ref, scope, spec_json, env_enc, config_paths_json, notes, project_id, sort_order, created_at, updated_at`

func (s *Store) scanLocalService(sc interface{ Scan(...any) error }) (*LocalService, error) {
	var ls LocalService
	var specJSON, envEnc, cfgJSON string
	if err := sc.Scan(&ls.ID, &ls.Name, &ls.GroupName, &ls.Kind, &ls.Ref, &ls.Scope, &specJSON, &envEnc, &cfgJSON,
		&ls.Notes, &ls.ProjectID, &ls.SortOrder, &ls.CreatedAt, &ls.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(specJSON), &ls.Spec)
	_ = json.Unmarshal([]byte(cfgJSON), &ls.ConfigPaths)
	sealjson.Unmarshal(s.cipher, envEnc, &ls.EnvVars)
	if ls.EnvVars == nil {
		ls.EnvVars = []EnvVar{}
	}
	if ls.ConfigPaths == nil {
		ls.ConfigPaths = []string{}
	}
	return &ls, nil
}

func (s *Store) ListLocalServices() ([]LocalService, error) {
	rows, err := s.db.Query(`SELECT ` + localServiceCols + ` FROM local_services ORDER BY group_name ASC, sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LocalService, 0)
	for rows.Next() {
		ls, err := s.scanLocalService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ls)
	}
	return out, rows.Err()
}

func (s *Store) GetLocalService(id string) (*LocalService, error) {
	ls, err := s.scanLocalService(s.db.QueryRow(`SELECT `+localServiceCols+` FROM local_services WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return ls, err
}

func (s *Store) encodeLocalService(in *LocalService) (spec, env, cfg string, err error) {
	rawSpec, err := json.Marshal(in.Spec)
	if err != nil {
		return
	}
	rawCfg, err := json.Marshal(in.ConfigPaths)
	if err != nil {
		return
	}
	env, err = sealjson.Marshal(s.cipher, in.EnvVars)
	return string(rawSpec), env, string(rawCfg), err
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}

func (s *Store) CreateLocalService(in LocalService) (*LocalService, error) {
	if err := normalizeLocalService(&in); err != nil {
		return nil, err
	}
	spec, env, cfg, err := s.encodeLocalService(&in)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	id := uuid.NewString()
	_, err = s.db.Exec(`INSERT INTO local_services (`+localServiceCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, in.Name, in.GroupName, in.Kind, in.Ref, in.Scope, spec, env, cfg, in.Notes, in.ProjectID, in.SortOrder, now, now)
	if isUniqueViolation(err) {
		return nil, ErrDuplicateLocalService
	}
	if err != nil {
		return nil, err
	}
	return s.GetLocalService(id)
}

// UpdateLocalService replaces editable fields. Kind / ref / scope identify the managed object and are immutable.
func (s *Store) UpdateLocalService(id string, in LocalService) (*LocalService, error) {
	cur, err := s.GetLocalService(id)
	if err != nil {
		return nil, err
	}
	in.Kind, in.Ref, in.Scope = cur.Kind, cur.Ref, cur.Scope
	if err := normalizeLocalService(&in); err != nil {
		return nil, err
	}
	spec, env, cfg, err := s.encodeLocalService(&in)
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`UPDATE local_services SET name=?, group_name=?, spec_json=?, env_enc=?, config_paths_json=?, notes=?, project_id=?, sort_order=?, updated_at=? WHERE id=?`,
		in.Name, in.GroupName, spec, env, cfg, in.Notes, in.ProjectID, in.SortOrder, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	return s.GetLocalService(id)
}

func (s *Store) DeleteLocalService(id string) error {
	res, err := s.db.Exec(`DELETE FROM local_services WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------- Local module settings (encrypted app_settings row) ----------

type LocalSettings struct {
	HasSudoPassword bool `json:"has_sudo_password"`
	SampleSeconds   int  `json:"sample_seconds"`
}

type LocalSettingsInput struct {
	SudoPassword      string `json:"sudo_password"`
	ClearSudoPassword bool   `json:"clear_sudo_password"`
	SampleSeconds     *int   `json:"sample_seconds"`
}

type localSettingsPayload struct {
	SudoPassword  string `json:"sudo_password"`
	SampleSeconds int    `json:"sample_seconds"`
}

const DefaultLocalSampleSeconds = 5

// localSettingsKey is the encrypted app_settings row holding the local module settings.
const localSettingsKey = "local"

func (s *Store) loadLocalSettings() (localSettingsPayload, error) {
	var p localSettingsPayload
	plain, ok, err := s.wb.GetSealedSetting(localSettingsKey)
	if err != nil {
		return p, err
	}
	if ok && plain != "" {
		if err := json.Unmarshal([]byte(plain), &p); err != nil {
			return p, fmt.Errorf("解析本机服务设置失败: %w", err)
		}
	}
	if p.SampleSeconds <= 0 {
		p.SampleSeconds = DefaultLocalSampleSeconds
	}
	return p, nil
}

func (s *Store) GetLocalSettings() (*LocalSettings, error) {
	p, err := s.loadLocalSettings()
	if err != nil {
		return nil, err
	}
	return &LocalSettings{HasSudoPassword: p.SudoPassword != "", SampleSeconds: p.SampleSeconds}, nil
}

// LocalSudoPassword returns the decrypted local sudo password ("" when not configured).
func (s *Store) LocalSudoPassword() string {
	p, err := s.loadLocalSettings()
	if err != nil {
		return ""
	}
	return p.SudoPassword
}

func (s *Store) SaveLocalSettings(in LocalSettingsInput) (*LocalSettings, error) {
	p, err := s.loadLocalSettings()
	if err != nil {
		return nil, err
	}
	if in.ClearSudoPassword {
		p.SudoPassword = ""
	} else if in.SudoPassword != "" {
		p.SudoPassword = in.SudoPassword
	}
	if in.SampleSeconds != nil {
		v := *in.SampleSeconds
		if v < 2 {
			v = 2
		}
		if v > 300 {
			v = 300
		}
		p.SampleSeconds = v
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	// Local only (sudo password of this machine): never recorded for sync.
	if err := s.wb.SyncPutSealedSetting(localSettingsKey, string(raw)); err != nil {
		return nil, err
	}
	return &LocalSettings{HasSudoPassword: p.SudoPassword != "", SampleSeconds: p.SampleSeconds}, nil
}
