// 项目聚合及其值对象由项目模块独占。保留历史 JSON 字段和顺序，便于旧客户端、同步及备份继续读取。
package projects

import (
	"time"

	"dashbord/modules/projects/domain/profile"
)

// 项目类型决定是否展示部署设置。代码项目可以在首次配置后启用部署。
const (
	ProjectKindDeploy = "deploy"
	ProjectKindCode   = "code"
)

// ProjectLink 保存由用户命名的项目外部链接。
type ProjectLink = profile.Link

// Project 是项目记录。Git 为本机工作区的可再生缓存，不随配置同步。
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
	Stage         string        `json:"stage"`
	Archived      bool          `json:"archived"`
	AIPolicy      string        `json:"ai_policy,omitempty"`
	Pinned        bool          `json:"pinned"`
	Links         []ProjectLink `json:"links"`
	Git           *GitSnapshot  `json:"git,omitempty"`
}

// GitSnapshot 记录上次后台检查的仓库状态，避免每次加载列表都启动 Git 进程。
type GitSnapshot struct {
	IsRepo     bool      `json:"is_repo"`
	Branch     string    `json:"branch"`
	Detached   bool      `json:"detached,omitempty"`
	Upstream   string    `json:"upstream,omitempty"`
	Ahead      int       `json:"ahead"`
	Behind     int       `json:"behind"`
	Changed    int       `json:"changed"`   // 有改动的已跟踪文件
	Untracked  int       `json:"untracked"` // 未跟踪文件
	Conflicted int       `json:"conflicted,omitempty"`
	HeadSHA    string    `json:"head_sha,omitempty"`
	HeadMsg    string    `json:"head_msg,omitempty"`
	HeadAuthor string    `json:"head_author,omitempty"`
	HeadAt     time.Time `json:"head_at,omitempty"`
	// 首次发现未提交修改的时间，工作区干净时为零值。
	DirtySince time.Time `json:"dirty_since,omitempty"`
	// 仅在返回本机风险证据时派生，供浏览器区分指向同一提交的不同分支。不同步、不参与备份。
	RiskBinding string    `json:"risk_binding,omitempty"`
	Error       string    `json:"error,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
}

// Dirty 无参数，返回快照是否包含未提交修改。空指针表示尚未检查，返回 false，不产生错误。
func (g *GitSnapshot) Dirty() bool { return g != nil && (g.Changed+g.Untracked+g.Conflicted) > 0 }

// bindRisk 接收 project（项目标识字符串）、dir（本机目录字符串），为当前快照生成提醒范围摘要，无返回值。
// 同一工作区切换分支时文件可能一直未提交，首次发现时间仍然有效，但旧延后不能压住新分支的风险。
// 该摘要只用于本机相等性比较。它不包含轮询时刻，不用作授权。无有效改动或摘要生成失败时留空。
func (g *GitSnapshot) bindRisk(project, dir string) {
	g.RiskBinding = ""
	if g.IsRepo && g.Error == "" && g.Dirty() && dir != "" {
		g.RiskBinding = timelineHash([]any{"git-risk/v1", project, dir, g.Branch, g.Detached})
	}
}

// 共享路径初始策略是项目默认配置的一部分，字符串值与历史同步协议一致。
const (
	SharedModeSeedOnce        = "seed_once"
	SharedModeProtectedConfig = "protected_config"
)

// EnvVar 项目默认环境变量，是否可携带值由凭据同步开关决定。
type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// DockerConfig 项目的容器默认配置，不含实例运行态。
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

// ArtifactMapping 描述构建产物与包内路径的对应关系。
type ArtifactMapping struct {
	Source     string `json:"source"`
	Target     string `json:"target"`
	Executable bool   `json:"executable"`
}

// SharedPathRule 定义首次发布与后续发布如何处理该相对路径。
type SharedPathRule struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}
