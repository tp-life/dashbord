// Package records 定义部署所需的持久化端口和外部只读投影。
// 本机服务标识由部署保存，进程只能通过授权能力操作。本接口不提供穿透记录读写。
package records

import (
	"context"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

// HostProbe 是一次远端机器巡检的采样结果。Started 在拨号前确定，组件为空时保留已有组件与组网地址。
// 临时证据只写入本机的运行列，禁止随主机档案同步、备份或作为新连接凭据。
type HostProbe struct {
	Started                                time.Time
	OSInfo, Family, Arch, BootTime, Uptime string
	CPU, Memory, Disk                      float64
	Tools                                  deploymodel.InstalledTools
	Status, Message                        string
	Components                             *deploymodel.HostComponents
	Complete                               bool
	IPs                                    []string
}

// DeploymentReference 仅包含可公开的部署名称和稳定引用，不读取连接、脚本或主机路径。
type DeploymentReference struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ProjectID string `json:"project_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
}

// Records 汇总部署、发布任务与巡检使用的接口，由当前宿主装配。
type Records interface {
	// ListEnvironments 接收 project（项目标识），返回可分配的环境或读取错误。
	ListEnvironments(project string) ([]delivery.Environment, error)
	// SaveEnvironment 接收 ctx（上下文）、e（新定义）、previous（原名称），返回已持久化定义或冲突。
	SaveEnvironment(ctx context.Context, e delivery.Environment, previous string) (delivery.Environment, error)
	// AssignEnvironment 接收 ctx（上下文）、d（实例版本）和 e（用户核对过的环境），返回最新实例或目标冲突。
	AssignEnvironment(ctx context.Context, d deploymodel.Deployment, e delivery.Environment) (*deploymodel.Deployment, error)
	Discovery
	DeliveryReceipts
	// PrepareDeploymentData 无参数，在迁移完成后、开放读写前初始化模块私有数据，返回修复或写入错误。
	PrepareDeploymentData() error
	// HostsSyncAdapter 无参数，返回同一仓储绑定的机器同步适配器，无错误。实例仍由独立分区处理。
	HostsSyncAdapter() syncer.Adapter
	// BeginDeploymentOperation 无参数，在首次读取交付目标之前登记操作。返回无参幂等释放函数或恢复占用错误。
	// 计数跨越实例读写、远端执行和回执，不在网络操作期间占用数据库连接。
	BeginDeploymentOperation() (func(), error)
	// DeploymentReferences 接收上下文、查询类型和目标标识，返回部署引用摘要或查询错误。
	DeploymentReferences(context.Context, string, string) ([]DeploymentReference, error)
	// RecordInspection 接收 d（采样前实例）、sample（巡检证据）与 message（状态说明）。仅更新本机，目标失效时返回冲突。
	RecordInspection(d deploymodel.Deployment, sample delivery.Inspection, message string) error
	// RuntimeSignals 接收 ctx（读取上下文）、deps（当前实例列表）、now（本机时间）。返回按实例索引的状态和近期失败或读取错误。
	RuntimeSignals(ctx context.Context, deps []deploymodel.Deployment, now time.Time) (map[string]delivery.RuntimeSignal, error)
	// ProjectImpact 按上下文和项目标识返回实例总数、上次运行数、未知数及只读查询错误。
	ProjectImpact(context.Context, string) (int, int, int, error)
	// RecoverPendingChanges 无参数，启动时补登记本机的机器删除、实例删除与实例变更，返回读取或登记错误。
	RecoverPendingChanges() error
	AckHostReboot(id string) error
	CreateArtifact(a deploymodel.Artifact) (*deploymodel.Artifact, error)
	CreateDeployment(d deploymodel.Deployment) (*deploymodel.Deployment, error)
	CreateHost(in deploymodel.HostInput) (*deploymodel.Host, error)

	CreateRelease(r deploymodel.Release) (*deploymodel.Release, error)
	CreateSSHKey(in model.SSHKeyInput) (*model.SSHKey, error)
	// DeleteExpiredArtifact 原子复核候选产物 a 与保留数 keep，返回是否已移除及数据库错误。
	DeleteExpiredArtifact(a deploymodel.Artifact, keep int) (bool, error)
	DeleteArtifact(id string) (*deploymodel.Artifact, error)
	// DeleteDeploymentIfUnchanged 根据 dep（实例快照）与 rollback（是否撤回新建）条件删除，返回冲突或写入错误。
	DeleteDeploymentIfUnchanged(dep deploymodel.Deployment, rollback bool) error
	DeleteHost(id string) error
	DeleteInitScript(id string) error
	DeleteSSHKey(id string) error
	// BindReleaseConfiguration 以 r（发布流水）、config（执行配置）原子记录交付身份和密文，返回冲突或写入错误。
	BindReleaseConfiguration(r deploymodel.Release, config ReleaseConfiguration) error
	// ConfigurationVersions 按实例、偏移和数量读取已确认的本机配置索引，返回有序记录或查询错误。
	ConfigurationVersions(deploymentID string, offset, limit int) ([]ConfigurationVersion, error)
	// ReadConfiguration 按实例和成功回执标识返回已解密的本机配置，缺失、损坏或身份不匹配时拒绝访问。
	ReadConfiguration(deploymentID, releaseID string) (ReleaseConfiguration, error)
	// CopyConfigurationDraft 接收 d（当前实例）与 previous（已验证历史），返回保存后的实例或并发冲突，不启动发布。
	CopyConfigurationDraft(d deploymodel.Deployment, previous ReleaseConfiguration) (*deploymodel.Deployment, error)
	// FinishRelease 将 r（执行终态）与 runtime（可选实例状态）同事务写入。dep 为开始时的实例。
	// 返回已提交记录和错误。提交后出站失败时同时返回记录与错误，调用方不得重复执行。
	FinishRelease(r deploymodel.Release, dep deploymodel.Deployment, runtime *delivery.Runtime) (*deploymodel.Release, error)
	GetArtifact(id string) (*deploymodel.Artifact, error)
	GetCloudflareConfig() (*model.CloudflareConfig, error)
	// UpdateLocalProcess 按 dep（*deploymodel.Deployment，控制前版本）写入服务标识和自启意图。
	// 成功时回填本次写入的版本，供后续巡检使用。关联、版本变化或写入失败时返回错误。
	UpdateLocalProcess(dep *deploymodel.Deployment, serviceID string, autoStart bool) error
	GetDeployment(id string) (*deploymodel.Deployment, error)
	GetHost(id string) (*deploymodel.Host, error)
	// GetHostActionsSettings 无参数，返回按当前设备开关解析的菜单及偏好读取错误。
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
	// ReleaseCommit 按实例和版本目录读取本机成功发布来源，返回完整提交、空来源或读取错误。
	ReleaseCommit(deploymentID, version string) (string, error)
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
	// RecordHostProbe 接收拨号前的主机快照和本次采样，返回已更新档案或目标漂移、迟到、存储错误。
	RecordHostProbe(before deploymodel.Host, result HostProbe) (*deploymodel.Host, error)
	UpdateInitScriptQuickMeta(id string, pinned bool, execMode string, sortOrder *int) (*deploymodel.InitScript, error)

	UpdateSSHKey(id string, in model.SSHKeyInput) (*model.SSHKey, error)
}
