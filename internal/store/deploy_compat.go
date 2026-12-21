package store

import (
	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
)

// Deploy records (hosts, artifacts, deployments, releases, init scripts) are owned by
// modules/deploy/store; the flagship keeps the legacy DDL (migrate) and these forwarders.

type (
	HostSyncRow       = deploystore.HostSyncRow
	DeploymentSyncRow = deploystore.DeploymentSyncRow
)

// EffectiveSharedPaths merges project defaults, legacy SharedDirs and instance SharedPaths.
func EffectiveSharedPaths(proj *Project, dep *Deployment) []SharedPathRule {
	return deploystore.EffectiveSharedPaths(proj, dep)
}

// HashBasicAuthPass bcrypt-hashes a Caddy basic-auth password in place (no-op when already hashed).
func HashBasicAuthPass(cfg *CaddyConfig) error { return deploystore.HashBasicAuthPass(cfg) }

// DeployStore returns the deploy records store bound to this database.
func (s *Store) DeployStore() *deploystore.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("DeployStore: " + err.Error())
	}
	return deploystore.NewStore(wb, deploystore.Hooks{
		GetProject:        s.GetProject,
		LocalSudoPassword: s.LocalSudoPassword,
		OnHostDeleted:     s.DeleteFrpByHost,
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := s.GetSSHKey(id)
			if err != nil || k == nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
}

func (s *Store) CreateArtifact(a Artifact) (*Artifact, error) {
	return s.DeployStore().CreateArtifact(a)
}

func (s *Store) GetArtifact(id string) (*Artifact, error) { return s.DeployStore().GetArtifact(id) }

func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	return s.DeployStore().ListArtifacts(projectID)
}

func (s *Store) UpdateArtifactMeta(id string, pinned bool, notes string) (*Artifact, error) {
	return s.DeployStore().UpdateArtifactMeta(id, pinned, notes)
}

func (s *Store) DeleteArtifact(id string) (*Artifact, error) {
	return s.DeployStore().DeleteArtifact(id)
}

func (s *Store) ListDeploymentsForSync() ([]DeploymentSyncRow, error) {
	return s.DeployStore().ListDeploymentsForSync()
}

func (s *Store) GetDeploymentForSync(id string) (*DeploymentSyncRow, error) {
	return s.DeployStore().GetDeploymentForSync(id)
}

func (s *Store) SyncUpsertDeployment(r DeploymentSyncRow, includeSecrets bool) error {
	return s.DeployStore().SyncUpsertDeployment(r, includeSecrets)
}

func (s *Store) SyncDeleteDeployment(id string) error {
	return s.DeployStore().SyncDeleteDeployment(id)
}

func (s *Store) CreateDeployment(d Deployment) (*Deployment, error) {
	return s.DeployStore().CreateDeployment(d)
}

func (s *Store) UpdateDeployment(id string, d Deployment) (*Deployment, error) {
	return s.DeployStore().UpdateDeployment(id, d)
}

func (s *Store) SetDeploymentLocalServiceID(id, localServiceID string) error {
	return s.DeployStore().SetDeploymentLocalServiceID(id, localServiceID)
}

func (s *Store) SetDeploymentAutoStart(id string, autoStart bool) error {
	return s.DeployStore().SetDeploymentAutoStart(id, autoStart)
}

func (s *Store) UpdateDeploymentRuntime(id, currentRelease, status, statusMsg string, deployedNow bool) error {
	return s.DeployStore().UpdateDeploymentRuntime(id, currentRelease, status, statusMsg, deployedNow)
}

func (s *Store) DeleteDeployment(id string) error { return s.DeployStore().DeleteDeployment(id) }

func (s *Store) GetDeployment(id string) (*Deployment, error) {
	return s.DeployStore().GetDeployment(id)
}

func (s *Store) ListDeployments(projectID, hostID string) ([]Deployment, error) {
	return s.DeployStore().ListDeployments(projectID, hostID)
}

func (s *Store) CreateRelease(r Release) (*Release, error) { return s.DeployStore().CreateRelease(r) }

func (s *Store) FinishRelease(id, status, logOutput string) error {
	return s.DeployStore().FinishRelease(id, status, logOutput)
}

func (s *Store) ListReleases(deploymentID string, limit int) ([]Release, error) {
	return s.DeployStore().ListReleases(deploymentID, limit)
}

func (s *Store) CreateHost(in HostInput) (*Host, error) { return s.DeployStore().CreateHost(in) }

func (s *Store) UpdateHost(id string, in HostInput) (*Host, error) {
	return s.DeployStore().UpdateHost(id, in)
}

func (s *Store) UpdateHostProbe(id string, osInfo, arch, bootTime, uptimeText string, cpu, mem, disk float64, tools InstalledTools, status, lastErr string) (*Host, error) {
	return s.DeployStore().UpdateHostProbe(id, osInfo, arch, bootTime, uptimeText, cpu, mem, disk, tools, status, lastErr)
}

func (s *Store) SetHostOSFamily(id, family string) error {
	return s.DeployStore().SetHostOSFamily(id, family)
}

func (s *Store) SetHostTailscaleIPs(id string, ips []string) error {
	return s.DeployStore().SetHostTailscaleIPs(id, ips)
}

func (s *Store) SetHostComponents(id string, c HostComponents) error {
	return s.DeployStore().SetHostComponents(id, c)
}

func (s *Store) SetHostAddress(id, addr string) error {
	return s.DeployStore().SetHostAddress(id, addr)
}

func (s *Store) AckHostReboot(id string) error { return s.DeployStore().AckHostReboot(id) }

func (s *Store) SetHostKeyFP(id, fp string) error { return s.DeployStore().SetHostKeyFP(id, fp) }

func (s *Store) ResetHostKeyFP(id string) (*Host, error) { return s.DeployStore().ResetHostKeyFP(id) }

func (s *Store) DeleteHost(id string) error { return s.DeployStore().DeleteHost(id) }

func (s *Store) SyncUpsertHost(r HostSyncRow, includeSecrets bool) error {
	return s.DeployStore().SyncUpsertHost(r, includeSecrets)
}

func (s *Store) SyncDeleteHost(id string) error { return s.DeployStore().SyncDeleteHost(id) }

func (s *Store) GetHost(id string) (*Host, error) { return s.DeployStore().GetHost(id) }

func (s *Store) ListHosts() ([]Host, error) { return s.DeployStore().ListHosts() }

func (s *Store) SetHostLocalKeyPath(hostID, localPath string) error {
	return s.DeployStore().SetHostLocalKeyPath(hostID, localPath)
}

func (s *Store) GetHostLocalKeyPath(hostID string) string {
	return s.DeployStore().GetHostLocalKeyPath(hostID)
}

func (s *Store) SeedBuiltinInitScripts() error { return s.DeployStore().SeedBuiltinInitScripts() }

func (s *Store) ListInitScripts() ([]InitScript, error) { return s.DeployStore().ListInitScripts() }

func (s *Store) GetInitScript(id string) (*InitScript, error) {
	return s.DeployStore().GetInitScript(id)
}

func (s *Store) SaveInitScript(sc InitScript) (*InitScript, error) {
	return s.DeployStore().SaveInitScript(sc)
}

func (s *Store) UpdateInitScriptQuickMeta(id string, pinned bool, execMode string, sortOrder *int) (*InitScript, error) {
	return s.DeployStore().UpdateInitScriptQuickMeta(id, pinned, execMode, sortOrder)
}

func (s *Store) DeleteInitScript(id string) error { return s.DeployStore().DeleteInitScript(id) }

func (s *Store) SyncUpsertInitScript(sc InitScript) error {
	return s.DeployStore().SyncUpsertInitScript(sc)
}

func (s *Store) SyncDeleteInitScript(id string) error {
	return s.DeployStore().SyncDeleteInitScript(id)
}
