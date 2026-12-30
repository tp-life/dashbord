// 本机服务仓储仅管理当前设备的配置及弱引用，不参与跨设备同步。
package localsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/hostkit/dbguard"
	"dashbord/modules/hostkit/sealjson"
	"dashbord/modules/localsvc/contract"
)

// ErrNotFound is returned when a requested local service does not exist.
var ErrNotFound = errors.New("not found")

// Store 持有本机服务仓储。进程登记和设备提权设置仅属于当前机器，不参加同步和按模块备份。
type Store struct {
	// 仅用于协调同一设备库的设置更新，不记录密钥或设置内容。
	settingsLocation dbguard.Location
	wb               *wbstore.Store
	db               *sql.DB
	cipher           *crypto.Cipher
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

// UnlinkProject 接收 projectID（string，已永久移除的项目标识），返回条件解绑的数据库错误。
// 仅修改仍指向原项目的记录，并使已打开的旧表单失效。单条更新原子提交，重复事件无副作用。
// 解绑不改变运行配置或启停进程，本机数据不产生跨端同步记录。
func (s *Store) UnlinkProject(projectID string) error {
	if projectID == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE local_services SET project_id='',updated_at=? WHERE project_id=?`, time.Now().UTC(), projectID)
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

// serviceVersion 只保留目标身份、弱引用和版本。原始时间文本用于兼容旧库中等价但格式不同的时间值。
type serviceVersion struct {
	kind, ref, scope, project, raw string
	updated                        time.Time
}

// serviceVersion 按 ctx（context.Context）和 id（string，服务标识）读取当前版本或查询错误。
// 单条只读语句不解密环境变量，不持锁等待跨模块查询。后续写入必须携带完整原始版本。
func (s *Store) serviceVersion(ctx context.Context, id string) (serviceVersion, error) {
	var v serviceVersion
	err := s.db.QueryRowContext(ctx, `SELECT kind,ref,scope,project_id,updated_at,CAST(updated_at AS TEXT)
		FROM local_services WHERE id=?`, id).Scan(&v.kind, &v.ref, &v.scope, &v.project, &v.updated, &v.raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// UpdateLocalService 按 id（string）和 in（LocalService，内部更新意图）返回最新服务或版本、编码和存储错误。
// 部署控制等内部调用会回传之前读到的时间。缺少时间的兼容调用仍要在落盘时核对当前读取的版本。
func (s *Store) UpdateLocalService(id string, in LocalService) (*LocalService, error) {
	base, err := s.serviceVersion(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return s.updateServiceVersion(id, in, base)
}

// updateServiceVersion 按 id（string）、in（LocalService）和 base（serviceVersion，授权前快照）执行条件写入。
// 返回最新服务或校验、编码、并发及存储错误。单条更新核对版本与原项目，避免解绑事件在等待期间被旧编辑撤销。
func (s *Store) updateServiceVersion(id string, in LocalService, base serviceVersion) (*LocalService, error) {
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(base.updated) {
		return nil, errServiceChanged
	}
	in.Kind, in.Ref, in.Scope = base.kind, base.ref, base.scope
	if err := normalizeLocalService(&in); err != nil {
		return nil, err
	}
	spec, env, cfg, err := s.encodeLocalService(&in)
	if err != nil {
		return nil, err
	}
	result, err := s.db.Exec(`UPDATE local_services SET name=?, group_name=?, spec_json=?, env_enc=?, config_paths_json=?, notes=?, project_id=?, sort_order=?, updated_at=?
		WHERE id=? AND project_id=? AND CAST(updated_at AS TEXT)=?`,
		in.Name, in.GroupName, spec, env, cfg, in.Notes, in.ProjectID, in.SortOrder, time.Now().UTC(), id, base.project, base.raw)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, errServiceChanged
	}
	return s.GetLocalService(id)
}

// DeleteLocalService 按 id（string）移除一条本机配置，返回存储错误或 ErrNotFound。
// 单语句删除无需额外写锁。项目解绑不会进入这个入口。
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

// loadLocalSettings 无参数，返回当前设备的私有设置及读取、解密或解析错误。
// 单键读取无需事务，只在本模块内部使用，外部只能查询是否已配置。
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

// GetLocalSettings 无参数，返回可公开的设置快照或底层读取错误，不提供认证内容。
func (s *Store) GetLocalSettings() (*LocalSettings, error) {
	p, err := s.loadLocalSettings()
	if err != nil {
		return nil, err
	}
	return &LocalSettings{HasSudoPassword: p.SudoPassword != "", SampleSeconds: p.SampleSeconds}, nil
}

// settingsMu 串行化本进程低频的设备设置修改。宿主能为同一数据库构造多个仓储，
// 按实例加锁会让并发采样配置覆盖刚清空的口令。进程间由设备设置专属文件锁协调，两层锁都不覆盖命令执行。
var settingsMu sync.Mutex

// SaveLocalSettings 接收 in（本机设置变更），返回不含明文的设置或读取、封装与写入错误。
// 单键更新由内核事务提交，读改写在本模块的写锁内完成。清空优先于替换，禁止写入会影响标准输入分隔的字符。
func (s *Store) SaveLocalSettings(in LocalSettingsInput) (*LocalSettings, error) {
	if !in.ClearSudoPassword && strings.ContainsAny(in.SudoPassword, "\r\n\x00") {
		return nil, errors.New("本机提权密码不能包含换行或空字符")
	}
	file, err := s.settingsLocation.Resolve(context.Background(), s.db, "local-settings")
	if err != nil {
		return nil, err
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	// 读取旧值前占用本机设置，跨进程争用时保留用户输入并要求重新读取，不能自动重试旧表单。
	release, err := file.Try(true)
	if errors.Is(err, dbguard.ErrBusy) {
		return nil, errors.New("本机服务设置正在更新，请刷新后再提交")
	}
	if err != nil {
		return nil, err
	}
	defer release()
	p, err := s.loadLocalSettings()
	if err != nil {
		return nil, err
	}
	if in.ClearSudoPassword {
		p.SudoPassword = ""
	} else if in.SudoPassword != "" {
		p.SudoPassword = in.SudoPassword
	}
	// 未配置设备密钥的独立宿主仍能清空历史密码，但禁止把非空密码交给会按明文保存的内核。
	if p.SudoPassword != "" && s.cipher == nil {
		return nil, errors.New("缺少本机加密密钥，无法保存提权密码")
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
	// 设备口令使用本机密钥封装，不产生同步出站记录，也不作为模块快照的一部分。
	if err := s.wb.SyncPutSealedSetting(localSettingsKey, string(raw)); err != nil {
		return nil, err
	}
	return &LocalSettings{HasSudoPassword: p.SudoPassword != "", SampleSeconds: p.SampleSeconds}, nil
}
