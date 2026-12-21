package store

import (
	"encoding/json"
	"errors"

	moddevtools "github.com/tp-life/dashbord/modules/devtools"
)

func jsonEq(a, b any) bool {
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ba) == string(bb)
}

// All Devtools domain types are aliased directly from standalone modules/devtools so flagship
// callers and sync tests share one canonical definition.
type (
	DevtoolsKV             = moddevtools.DevtoolsKV
	DevtoolsAuth           = moddevtools.DevtoolsAuth
	DevtoolsRequestBody    = moddevtools.DevtoolsRequestBody
	DevtoolsRequestOptions = moddevtools.DevtoolsRequestOptions
	DevtoolsCollection     = moddevtools.DevtoolsCollection
	DevtoolsFolder         = moddevtools.DevtoolsFolder
	DevtoolsWS             = moddevtools.DevtoolsWS
	DevtoolsWSMessage      = moddevtools.DevtoolsWSMessage
	DevtoolsRequest        = moddevtools.DevtoolsRequest
	DevtoolsEnv            = moddevtools.DevtoolsEnv
	DevtoolsVar            = moddevtools.DevtoolsVar
	DevtoolsHistoryEntry   = moddevtools.DevtoolsHistoryEntry
)

const DevtoolsKindWS = moddevtools.DevtoolsKindWS

func mapDevtoolsErr(err error) error {
	if errors.Is(err, moddevtools.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateDevtools keeps flagship SQLite table creation identical to historical schema_fingerprint.txt
// while newly bootstrapped workbench instances use modules/devtools.Migrations().
func (s *Store) migrateDevtools() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS devtools_http_collections (
	id              TEXT PRIMARY KEY,
	name            TEXT NOT NULL,
	default_headers TEXT NOT NULL DEFAULT '[]',
	auth_json       TEXT NOT NULL DEFAULT '{}',
	sort            INTEGER NOT NULL DEFAULT 0,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_folders (
	id            TEXT PRIMARY KEY,
	collection_id TEXT NOT NULL,
	parent_id     TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL,
	sort          INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS devtools_http_requests (
	id            TEXT PRIMARY KEY,
	collection_id TEXT NOT NULL,
	folder_id     TEXT NOT NULL DEFAULT '',
	name          TEXT NOT NULL,
	method        TEXT NOT NULL DEFAULT 'GET',
	url           TEXT NOT NULL DEFAULT '',
	params_json   TEXT NOT NULL DEFAULT '[]',
	headers_json  TEXT NOT NULL DEFAULT '[]',
	body_json     TEXT NOT NULL DEFAULT '{}',
	auth_json     TEXT NOT NULL DEFAULT '{}',
	options_json  TEXT NOT NULL DEFAULT '{}',
	sort          INTEGER NOT NULL DEFAULT 0,
	field_ts      TEXT NOT NULL DEFAULT '{}',
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_envs (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	sort       INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devtools_http_vars (
	id         TEXT PRIMARY KEY,
	scope      TEXT NOT NULL DEFAULT 'global',
	scope_id   TEXT NOT NULL DEFAULT '',
	key_name   TEXT NOT NULL,
	value_text TEXT NOT NULL DEFAULT '',
	secret     INTEGER NOT NULL DEFAULT 0,
	has_secret INTEGER NOT NULL DEFAULT 0,
	enabled    INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS devtools_http_secrets (
	entity_id  TEXT NOT NULL,
	field_name TEXT NOT NULL,
	value_enc  TEXT NOT NULL,
	PRIMARY KEY(entity_id, field_name)
);
CREATE TABLE IF NOT EXISTS devtools_http_history (
	id           TEXT PRIMARY KEY,
	method       TEXT NOT NULL,
	url          TEXT NOT NULL,
	request_json TEXT NOT NULL DEFAULT '{}',
	status_code  INTEGER NOT NULL DEFAULT 0,
	duration_ms  INTEGER NOT NULL DEFAULT 0,
	size_bytes   INTEGER NOT NULL DEFAULT 0,
	error_msg    TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	for _, c := range [][2]string{{"devtools_http_requests", "kind"}, {"devtools_http_requests", "ws_json"}, {"devtools_http_history", "kind"}} {
		if err := s.ensureColumn(c[0], c[1], "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DevtoolsStore() *moddevtools.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("DevtoolsStore: " + err.Error())
	}
	return moddevtools.NewStore(wb)
}

// ---------- Thin compatibility forwarders to modules/devtools ----------

func (s *Store) SetDevtoolsSecret(entityID, field, plain string) error {
	return s.DevtoolsStore().SetDevtoolsSecret(entityID, field, plain)
}

func (s *Store) GetDevtoolsSecret(entityID, field string) string {
	return s.DevtoolsStore().GetDevtoolsSecret(entityID, field)
}

func (s *Store) DeleteDevtoolsSecrets(entityID string) {
	s.DevtoolsStore().DeleteDevtoolsSecrets(entityID)
}

func (s *Store) SaveDevtoolsCollection(c DevtoolsCollection) (*DevtoolsCollection, error) {
	return s.DevtoolsStore().SaveDevtoolsCollection(c)
}

func (s *Store) DeleteDevtoolsCollection(id string) error {
	return s.DevtoolsStore().DeleteDevtoolsCollection(id)
}

func (s *Store) SyncUpsertDevtoolsCollection(c DevtoolsCollection, updateSecret bool) error {
	return s.DevtoolsStore().SyncUpsertDevtoolsCollection(c, updateSecret)
}

func (s *Store) SyncDeleteDevtoolsCollection(id string) error {
	return s.DevtoolsStore().SyncDeleteDevtoolsCollection(id)
}

func (s *Store) ListDevtoolsCollections(includeSecrets bool) ([]DevtoolsCollection, error) {
	return s.DevtoolsStore().ListDevtoolsCollections(includeSecrets)
}

func (s *Store) GetDevtoolsCollection(id string, includeSecrets bool) (*DevtoolsCollection, error) {
	c, err := s.DevtoolsStore().GetDevtoolsCollection(id, includeSecrets)
	return c, mapDevtoolsErr(err)
}

func (s *Store) SaveDevtoolsFolder(f DevtoolsFolder) (*DevtoolsFolder, error) {
	return s.DevtoolsStore().SaveDevtoolsFolder(f)
}

func (s *Store) DeleteDevtoolsFolder(id string) error {
	return s.DevtoolsStore().DeleteDevtoolsFolder(id)
}

func (s *Store) SyncUpsertDevtoolsFolder(f DevtoolsFolder) error {
	return s.DevtoolsStore().SyncUpsertDevtoolsFolder(f)
}

func (s *Store) SyncDeleteDevtoolsFolder(id string) error {
	return s.DevtoolsStore().SyncDeleteDevtoolsFolder(id)
}

func (s *Store) ListDevtoolsFolders(collectionID string) ([]DevtoolsFolder, error) {
	return s.DevtoolsStore().ListDevtoolsFolders(collectionID)
}

func (s *Store) GetDevtoolsFolder(id string) (*DevtoolsFolder, error) {
	f, err := s.DevtoolsStore().GetDevtoolsFolder(id)
	return f, mapDevtoolsErr(err)
}

func (s *Store) SaveDevtoolsRequest(r DevtoolsRequest) (*DevtoolsRequest, error) {
	return s.DevtoolsStore().SaveDevtoolsRequest(r)
}

func (s *Store) DuplicateDevtoolsRequest(id string) (*DevtoolsRequest, error) {
	r, err := s.DevtoolsStore().DuplicateDevtoolsRequest(id)
	return r, mapDevtoolsErr(err)
}

func (s *Store) DeleteDevtoolsRequest(id string) error {
	return mapDevtoolsErr(s.DevtoolsStore().DeleteDevtoolsRequest(id))
}

func (s *Store) SyncUpsertDevtoolsRequest(r DevtoolsRequest, updateSecret bool) error {
	return s.DevtoolsStore().SyncUpsertDevtoolsRequest(r, updateSecret)
}

func (s *Store) SyncDeleteDevtoolsRequest(id string) error {
	return s.DevtoolsStore().SyncDeleteDevtoolsRequest(id)
}

func (s *Store) ListDevtoolsRequests(collectionID string) ([]DevtoolsRequest, error) {
	return s.DevtoolsStore().ListDevtoolsRequests(collectionID)
}

func (s *Store) GetDevtoolsRequest(id string, includeSecrets bool) (*DevtoolsRequest, error) {
	r, err := s.DevtoolsStore().GetDevtoolsRequest(id, includeSecrets)
	return r, mapDevtoolsErr(err)
}

func (s *Store) SaveDevtoolsEnv(e DevtoolsEnv) (*DevtoolsEnv, error) {
	return s.DevtoolsStore().SaveDevtoolsEnv(e)
}

func (s *Store) DeleteDevtoolsEnv(id string) error {
	return s.DevtoolsStore().DeleteDevtoolsEnv(id)
}

func (s *Store) SyncUpsertDevtoolsEnv(e DevtoolsEnv) error {
	return s.DevtoolsStore().SyncUpsertDevtoolsEnv(e)
}

func (s *Store) SyncDeleteDevtoolsEnv(id string) error {
	return s.DevtoolsStore().SyncDeleteDevtoolsEnv(id)
}

func (s *Store) ListDevtoolsEnvs() ([]DevtoolsEnv, error) {
	return s.DevtoolsStore().ListDevtoolsEnvs()
}

func (s *Store) GetDevtoolsEnv(id string) (*DevtoolsEnv, error) {
	e, err := s.DevtoolsStore().GetDevtoolsEnv(id)
	return e, mapDevtoolsErr(err)
}

func (s *Store) SaveDevtoolsVar(v DevtoolsVar) (*DevtoolsVar, error) {
	return s.DevtoolsStore().SaveDevtoolsVar(v)
}

func (s *Store) DeleteDevtoolsVar(id string) error {
	return s.DevtoolsStore().DeleteDevtoolsVar(id)
}

func (s *Store) SyncUpsertDevtoolsVar(v DevtoolsVar, updateSecret bool) error {
	return s.DevtoolsStore().SyncUpsertDevtoolsVar(v, updateSecret)
}

func (s *Store) SyncDeleteDevtoolsVar(id string) error {
	return s.DevtoolsStore().SyncDeleteDevtoolsVar(id)
}

func (s *Store) ListDevtoolsVars(scope, scopeID string, includeSecrets bool) ([]DevtoolsVar, error) {
	return s.DevtoolsStore().ListDevtoolsVars(scope, scopeID, includeSecrets)
}

func (s *Store) GetDevtoolsVar(id string, includeSecrets bool) (*DevtoolsVar, error) {
	v, err := s.DevtoolsStore().GetDevtoolsVar(id, includeSecrets)
	return v, mapDevtoolsErr(err)
}

func (s *Store) AddDevtoolsHistory(e DevtoolsHistoryEntry) error {
	return s.DevtoolsStore().AddDevtoolsHistory(e)
}

func (s *Store) ListDevtoolsHistory(limit int) ([]DevtoolsHistoryEntry, error) {
	return s.DevtoolsStore().ListDevtoolsHistory(limit)
}

func (s *Store) ClearDevtoolsHistory() error {
	return s.DevtoolsStore().ClearDevtoolsHistory()
}
