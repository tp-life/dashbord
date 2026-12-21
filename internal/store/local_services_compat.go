package store

import (
	"errors"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modlocal "github.com/tp-life/dashbord/modules/localsvc"
)

// Local services (本机服务) live in modules/localsvc; these aliases and forwarders keep flagship
// callers (frp local client, deployer tests, the local host descriptor) source-compatible.

const (
	LocalKindSystemd          = modlocal.LocalKindSystemd
	LocalKindLaunchd          = modlocal.LocalKindLaunchd
	LocalKindBrew             = modlocal.LocalKindBrew
	LocalKindDocker           = modlocal.LocalKindDocker
	LocalKindProcess          = modlocal.LocalKindProcess
	LocalKindAttach           = modlocal.LocalKindAttach
	DefaultLocalSampleSeconds = modlocal.DefaultLocalSampleSeconds
)

var ErrDuplicateLocalService = modlocal.ErrDuplicateLocalService

type (
	LocalMatchRule     = modlocal.LocalMatchRule
	LocalServiceSpec   = modlocal.LocalServiceSpec
	LocalService       = modlocal.LocalService
	LocalSettings      = modlocal.LocalSettings
	LocalSettingsInput = modlocal.LocalSettingsInput
)

// migrateLocalServices preserves the exact legacy flagship SQLite DDL (project_id is added by the
// ensureColumn step in migrate) so the schema fingerprint is unchanged.
func (s *Store) migrateLocalServices() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS local_services (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	ref TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT '',
	spec_json TEXT NOT NULL DEFAULT '{}',
	env_enc TEXT NOT NULL DEFAULT '',
	config_paths_json TEXT NOT NULL DEFAULT '[]',
	notes TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_local_services_ref
	ON local_services(kind, scope, ref) WHERE ref <> '';
`)
	return err
}

// LocalServicesStore returns modules/localsvc's store bound to this database.
func (s *Store) LocalServicesStore() *modlocal.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("LocalServicesStore: " + err.Error())
	}
	return modlocal.NewStore(wb)
}

// ProjectRef implements localsvc.DeploymentLinks: the project defaults a local process deployment
// starts with.
func (s *Store) ProjectRef(projectID string) (*hostmodel.ProjectRef, error) {
	p, err := s.GetProject(projectID)
	if err != nil {
		return nil, err
	}
	return &hostmodel.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, nil
}

// ---------- Thin compatibility forwarders to modules/localsvc ----------

func mapLocalErr(err error) error {
	if errors.Is(err, modlocal.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// LocalSudoPassword returns the decrypted local sudo password ("" when not configured).
func (s *Store) LocalSudoPassword() string { return s.LocalServicesStore().LocalSudoPassword() }

func (s *Store) ListLocalServices() ([]LocalService, error) {
	return s.LocalServicesStore().ListLocalServices()
}

func (s *Store) GetLocalService(id string) (*LocalService, error) {
	ls, err := s.LocalServicesStore().GetLocalService(id)
	return ls, mapLocalErr(err)
}

func (s *Store) CreateLocalService(in LocalService) (*LocalService, error) {
	return s.LocalServicesStore().CreateLocalService(in)
}

func (s *Store) DeleteLocalService(id string) error {
	return mapLocalErr(s.LocalServicesStore().DeleteLocalService(id))
}

func (s *Store) UpdateLocalService(id string, in LocalService) (*LocalService, error) {
	ls, err := s.LocalServicesStore().UpdateLocalService(id, in)
	return ls, mapLocalErr(err)
}

func (s *Store) GetLocalSettings() (*LocalSettings, error) {
	return s.LocalServicesStore().GetLocalSettings()
}

func (s *Store) SaveLocalSettings(in LocalSettingsInput) (*LocalSettings, error) {
	return s.LocalServicesStore().SaveLocalSettings(in)
}
