// Package records is the persistence port of the deploy module: the deploy records
// (modules/deploy/store) plus the records of other modules it works with (projects, frp, the SSH
// key vault, Cloudflare and host quick-action settings). The flagship *store.Store implements it.
package records

import (
	"dashbord/modules/hostkit/model"
)

// Records is everything the deploy module, deployer, task managers and monitor read or write.
type Records interface {
	AckHostReboot(id string) error
	CountFrpClients(serverID string) (int, error)
	CreateArtifact(a model.Artifact) (*model.Artifact, error)
	CreateDeployment(d model.Deployment) (*model.Deployment, error)
	CreateHost(in model.HostInput) (*model.Host, error)
	CreateProject(p model.Project) (*model.Project, error)
	CreateRelease(r model.Release) (*model.Release, error)
	CreateSSHKey(in model.SSHKeyInput) (*model.SSHKey, error)
	// DeleteExpiredArtifact 原子复核候选产物 a 与保留数 keep，返回是否已移除及数据库错误。
	DeleteExpiredArtifact(a model.Artifact, keep int) (bool, error)
	DeleteArtifact(id string) (*model.Artifact, error)
	DeleteDeployment(id string) error
	DeleteFrpClient(id string) error
	DeleteFrpServer(id string) error
	DeleteHost(id string) error
	DeleteInitScript(id string) error
	DeleteProject(id string) error
	DeleteSSHKey(id string) error
	FinishRelease(id, status, logOutput string) error
	GetArtifact(id string) (*model.Artifact, error)
	GetCloudflareConfig() (*model.CloudflareConfig, error)
	GetDeployment(id string) (*model.Deployment, error)
	GetFrpClientByHost(hostID string) (*model.FrpClient, error)
	GetFrpClient(id string) (*model.FrpClient, error)
	GetFrpProxy(id string) (*model.FrpProxy, error)
	GetFrpServer(id string) (*model.FrpServer, error)
	GetFrpServerByHost(hostID string) (*model.FrpServer, error)
	GetHost(id string) (*model.Host, error)
	GetHostActionsSettings() (*model.HostActionsSettings, error)
	GetInitScript(id string) (*model.InitScript, error)
	GetProject(id string) (*model.Project, error)
	GetSSHKey(id string) (*model.SSHKey, error)
	ListArtifacts(projectID string) ([]model.Artifact, error)
	ListDeployProjects() ([]model.Project, error)
	ListDeployments(projectID, hostID string) ([]model.Deployment, error)
	ListFrpProxies(clientID string) ([]*model.FrpProxy, error)
	ListHosts() ([]model.Host, error)
	ListInitScripts() ([]model.InitScript, error)
	ListReleases(deploymentID string, limit int) ([]model.Release, error)
	ListSSHKeys() ([]model.SSHKey, error)
	PurgeProjectDeployments(projectID string, fromSync bool) error
	LocalHost() *model.Host
	ResetHostKeyFP(id string) (*model.Host, error)
	SaveCloudflareConfig(in model.CloudflareConfigInput) (*model.CloudflareConfig, error)
	SaveHostActionsPrefs(in model.HostActionsPrefs) (model.HostActionsPrefs, error)
	SaveInitScript(sc model.InitScript) (*model.InitScript, error)
	SetHostAddress(id, addr string) error
	SetHostComponents(id string, c model.HostComponents) error
	SetHostLocalKeyPath(hostID, localPath string) error
	SetHostOSFamily(id, family string) error
	SetHostTailscaleIPs(id string, ips []string) error
	UpdateArtifactMeta(id string, pinned bool, notes string) (*model.Artifact, error)
	UpdateDeployment(id string, d model.Deployment) (*model.Deployment, error)
	UpdateDeploymentRuntime(id, currentRelease, status, statusMsg string, deployedNow bool) error
	UpdateHost(id string, in model.HostInput) (*model.Host, error)
	UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools model.InstalledTools, status, lastErr string) (*model.Host, error)
	UpdateInitScriptQuickMeta(id string, pinned bool, execMode string, sortOrder *int) (*model.InitScript, error)
	UpdateProject(id string, p model.Project) (*model.Project, error)
	UpdateSSHKey(id string, in model.SSHKeyInput) (*model.SSHKey, error)
	UpsertFrpClient(v *model.FrpClient) error
	UpsertFrpServer(v *model.FrpServer) error
}
