// Package records 定义部署所需的持久化端口和外部只读投影。
// 本机服务标识由部署保存，进程只能通过授权能力操作。本接口不提供穿透记录读写。
package records

import (
	"context"

	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

// DeploymentReference 仅包含可公开的部署名称和稳定引用，不读取连接、脚本或主机路径。
type DeploymentReference struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ProjectID string `json:"project_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
}

// Records 汇总部署、发布任务与巡检使用的接口，由当前宿主装配。
type Records interface {
	Discovery
	// DeploymentReferences 接收上下文、查询类型和目标标识，返回部署引用摘要或查询错误。
	DeploymentReferences(context.Context, string, string) ([]DeploymentReference, error)
	// ProjectImpact 按上下文和项目标识返回实例总数、上次运行数、未知数及只读查询错误。
	ProjectImpact(context.Context, string) (int, int, int, error)
	AckHostReboot(id string) error
	CreateArtifact(a deploymodel.Artifact) (*deploymodel.Artifact, error)
	CreateDeployment(d deploymodel.Deployment) (*deploymodel.Deployment, error)
	CreateHost(in deploymodel.HostInput) (*deploymodel.Host, error)

	CreateRelease(r deploymodel.Release) (*deploymodel.Release, error)
	CreateSSHKey(in model.SSHKeyInput) (*model.SSHKey, error)
	// DeleteExpiredArtifact 原子复核候选产物 a 与保留数 keep，返回是否已移除及数据库错误。
	DeleteExpiredArtifact(a deploymodel.Artifact, keep int) (bool, error)
	DeleteArtifact(id string) (*deploymodel.Artifact, error)
	DeleteDeployment(id string) error
	DeleteHost(id string) error
	DeleteInitScript(id string) error
	DeleteSSHKey(id string) error
	// BindRelease 用已解析的 r（deploymodel.Release）固化本机执行目标，记录失效或持久化失败时返回错误。
	BindRelease(r deploymodel.Release) error
	// FinishRelease 将 r（执行终态）与 runtime（可选实例状态）同事务写入。dep 为开始时的实例。
	// 返回已提交记录和错误。提交后出站失败时同时返回记录与错误，调用方不得重复执行。
	FinishRelease(r deploymodel.Release, dep deploymodel.Deployment, runtime *delivery.Runtime) (*deploymodel.Release, error)
	GetArtifact(id string) (*deploymodel.Artifact, error)
	GetCloudflareConfig() (*model.CloudflareConfig, error)
	// BindLocalService 按 id（实例标识）及 previous（旧服务标识）绑定 next（新标识），并发变化或写入失败时返回错误。
	BindLocalService(id, previous, next string) error
	// SetDeploymentAutoStart 按 id（实例标识）保存自动启动标志，写入失败返回错误。
	SetDeploymentAutoStart(id string, autoStart bool) error
	GetDeployment(id string) (*deploymodel.Deployment, error)
	GetHost(id string) (*deploymodel.Host, error)
	GetHostActionsSettings() (*deploymodel.HostActionsSettings, error)
	GetInitScript(id string) (*deploymodel.InitScript, error)
	// GetProject 以稳定标识 id（string）读取发布所需投影，返回项目配置或不可用、无权及失效错误。
	GetProject(id string) (*Project, error)
	GetSSHKey(id string) (*model.SSHKey, error)
	ListArtifacts(projectID string) ([]deploymodel.Artifact, error)
	// CountDeployProjects 无参数，只返回服务数量和查询错误，不批量读取环境变量。
	CountDeployProjects() (int, error)
	ListDeployments(projectID, hostID string) ([]deploymodel.Deployment, error)
	ListHosts() ([]deploymodel.Host, error)
	ListInitScripts() ([]deploymodel.InitScript, error)
	ListReleases(deploymentID string, limit int) ([]deploymodel.Release, error)
	ListSSHKeys() ([]model.SSHKey, error)
	LocalHost() *deploymodel.Host
	ResetHostKeyFP(id string) (*deploymodel.Host, error)
	SaveCloudflareConfig(in model.CloudflareConfigInput) (*model.CloudflareConfig, error)
	SaveHostActionsPrefs(in deploymodel.HostActionsPrefs) (deploymodel.HostActionsPrefs, error)
	SaveInitScript(sc deploymodel.InitScript) (*deploymodel.InitScript, error)
	SetHostAddress(id, addr string) error
	// SaveHostProbeComponents 按 id 保存组件快照 c，complete 为假时原子保留穿透状态，返回实际保存值或存储错误。
	SaveHostProbeComponents(id string, c deploymodel.HostComponents, complete bool) (deploymodel.HostComponents, error)
	SetHostLocalKeyPath(hostID, localPath string) error
	SetHostOSFamily(id, family string) error
	SetHostTailscaleIPs(id string, ips []string) error
	UpdateArtifactMeta(id string, pinned bool, notes string) (*deploymodel.Artifact, error)
	UpdateDeployment(id string, d deploymodel.Deployment) (*deploymodel.Deployment, error)
	UpdateDeploymentRuntime(id, currentRelease, status, statusMsg string, deployedNow bool) error
	UpdateHost(id string, in deploymodel.HostInput) (*deploymodel.Host, error)
	UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools deploymodel.InstalledTools, status, lastErr string) (*deploymodel.Host, error)
	UpdateInitScriptQuickMeta(id string, pinned bool, execMode string, sortOrder *int) (*deploymodel.InitScript, error)

	UpdateSSHKey(id string, in model.SSHKeyInput) (*model.SSHKey, error)
}
