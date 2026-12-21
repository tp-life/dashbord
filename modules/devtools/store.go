package devtools

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	wbmodule "github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// ErrNotFound is returned when a requested devtools entity does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModDevtools     = "devtools"
	TypeDevtoolsChanged = "devtools.changed"

	// DevtoolsKindWS marks a WebSocket request; HTTP requests have an empty kind.
	DevtoolsKindWS = "ws"
)

type rowScanner interface {
	Scan(dest ...any) error
}

type DevtoolsKV struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
}

type DevtoolsAuth struct {
	Type      string `json:"type"` // none | inherit | bearer | basic | apikey
	Username  string `json:"username,omitempty"`
	KeyName   string `json:"key_name,omitempty"`
	KeyIn     string `json:"key_in,omitempty"` // header | query
	HasSecret bool   `json:"has_secret,omitempty"`
	// Plaintext secret populated at runtime from devtools_http_secrets (never persisted in main table JSON!):
	Secret string `json:"secret,omitempty"`
}

type DevtoolsRequestBody struct {
	Mode string       `json:"mode"` // none | json | raw | urlencoded | multipart
	Raw  string       `json:"raw,omitempty"`
	Form []DevtoolsKV `json:"form,omitempty"`
}

type DevtoolsRequestOptions struct {
	TimeoutSec      int  `json:"timeout_sec"`
	FollowRedirects bool `json:"follow_redirects"`
	InsecureTLS     bool `json:"insecure_tls"`
	UseProxy        bool `json:"use_proxy"`
}

type DevtoolsCollection struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	DefaultHeaders []DevtoolsKV `json:"default_headers"`
	Auth           DevtoolsAuth `json:"auth"`
	Sort           int          `json:"sort"`
	CreatedAt      int64        `json:"created_at"`
	UpdatedAt      int64        `json:"updated_at"`
}

type DevtoolsFolder struct {
	ID           string `json:"id"`
	CollectionID string `json:"collection_id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Sort         int    `json:"sort"`
}

// DevtoolsWS holds what a WebSocket request has beyond URL, params, headers, auth and options.
type DevtoolsWS struct {
	Subprotocols []string            `json:"subprotocols"`
	PingSec      int                 `json:"ping_sec"` // 0 = no automatic ping
	Messages     []DevtoolsWSMessage `json:"messages"` // saved message templates
}

type DevtoolsWSMessage struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Format string `json:"format"` // text | json | hex | base64
	Data   string `json:"data"`
}

// DevtoolsRequest is a saved HTTP or WebSocket request. The kind never changes after creation.
type DevtoolsRequest struct {
	ID           string                 `json:"id"`
	Kind         string                 `json:"kind,omitempty"`
	CollectionID string                 `json:"collection_id"`
	FolderID     string                 `json:"folder_id"`
	Name         string                 `json:"name"`
	Method       string                 `json:"method"`
	URL          string                 `json:"url"`
	Params       []DevtoolsKV           `json:"params"`
	Headers      []DevtoolsKV           `json:"headers"`
	Body         DevtoolsRequestBody    `json:"body"`
	Auth         DevtoolsAuth           `json:"auth"`
	Options      DevtoolsRequestOptions `json:"options"`
	WS           *DevtoolsWS            `json:"ws,omitempty"`
	Sort         int                    `json:"sort"`
	FieldTS      map[string]int64       `json:"field_ts,omitempty"`
	CreatedAt    int64                  `json:"created_at"`
	UpdatedAt    int64                  `json:"updated_at"`
}

// SyncEntity is the sync entity type of the request. WebSocket requests have their own type: older
// versions ignore it, whereas an unknown field inside "request" would be dropped and pushed back.
func (r DevtoolsRequest) SyncEntity() string {
	if r.Kind == DevtoolsKindWS {
		return "ws_request"
	}
	return "request"
}

type DevtoolsEnv struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type DevtoolsVar struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"` // global | env | collection
	ScopeID   string `json:"scope_id"`
	Key       string `json:"key"`
	Value     string `json:"value"` // empty in DB when Secret == true (stored encrypted in devtools_http_secrets)
	Secret    bool   `json:"secret"`
	HasSecret bool   `json:"has_secret,omitempty"`
	Enabled   bool   `json:"enabled"`
}

// DevtoolsHistoryEntry is machine-local only (NEVER synced, capped at 200 rows).
type DevtoolsHistoryEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	RequestJSON string `json:"request_json"`
	StatusCode  int    `json:"status_code"`
	DurationMs  int64  `json:"duration_ms"`
	SizeBytes   int    `json:"size_bytes"`
	Error       string `json:"error,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

// Migrations returns the module-scoped SQLite schema migrations for standalone modules/devtools.
// Every table lives strictly in the `devtools_*` namespace.
func Migrations() []wbmodule.Migration {
	return []wbmodule.Migration{
		{
			Version: 1,
			UpSQL: `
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
	updated_at    INTEGER NOT NULL,
	kind          TEXT NOT NULL DEFAULT '',
	ws_json       TEXT NOT NULL DEFAULT ''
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
	created_at   INTEGER NOT NULL,
	kind         TEXT NOT NULL DEFAULT ''
);
`,
			UpFunc: func(tx *sql.Tx) error {
				for _, c := range [][2]string{
					{"devtools_http_requests", "kind"},
					{"devtools_http_requests", "ws_json"},
					{"devtools_http_history", "kind"},
				} {
					if err := ensureColumnTx(tx, c[0], c[1], "TEXT NOT NULL DEFAULT ''"); err != nil {
						return err
					}
				}
				return nil
			},
		},
	}
}

func ensureColumnTx(tx *sql.Tx, table, col, decl string) error {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == col {
			found = true
		}
	}
	_ = rows.Close()
	if found {
		return nil
	}
	_, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, decl))
	return err
}

// Store encapsulates all persistence for the standalone devtools module on top of wbstore.Store.
type Store struct {
	wb *wbstore.Store
}

func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

func (s *Store) DB() *sql.DB { return s.wb.DB() }

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if s != nil && s.wb != nil {
		s.wb.RecordSyncChange(module, entityType, entityID, deleted)
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// ---------------------------------------------------------------- Encrypted Secrets Helper

func (s *Store) SetDevtoolsSecret(entityID, field, plain string) error {
	if plain == "" {
		_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_secrets WHERE entity_id=? AND field_name=?`, entityID, field)
		return err
	}
	stored := plain
	if cip := s.wb.Cipher(); cip != nil {
		enc, err := cip.Encrypt(plain)
		if err != nil {
			return err
		}
		stored = enc
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_secrets (entity_id, field_name, value_enc) VALUES (?, ?, ?)
		ON CONFLICT(entity_id, field_name) DO UPDATE SET value_enc=excluded.value_enc
	`, entityID, field, stored)
	return err
}

func (s *Store) GetDevtoolsSecret(entityID, field string) string {
	var stored string
	if err := s.wb.DB().QueryRow(`SELECT value_enc FROM devtools_http_secrets WHERE entity_id=? AND field_name=?`, entityID, field).Scan(&stored); err != nil {
		return ""
	}
	if cip := s.wb.Cipher(); cip != nil && stored != "" {
		if plain, err := cip.Decrypt(stored); err == nil {
			return plain
		}
	}
	return stored
}

func (s *Store) DeleteDevtoolsSecrets(entityID string) {
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_secrets WHERE entity_id=?`, entityID)
}

// ---------------------------------------------------------------- Collections

func (s *Store) SaveDevtoolsCollection(c DevtoolsCollection) (*DevtoolsCollection, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return nil, errors.New("集合名称不能为空")
	}
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	now := time.Now().UTC().Unix()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	if err := s.SyncUpsertDevtoolsCollection(c, true); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModDevtools, "collection", c.ID, false)
	return &c, nil
}

func (s *Store) DeleteDevtoolsCollection(id string) error {
	folders, _ := s.ListDevtoolsFolders(id)
	reqs, _ := s.ListDevtoolsRequests(id)
	vars, _ := s.ListDevtoolsVars("collection", id, false)
	if err := s.SyncDeleteDevtoolsCollection(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModDevtools, "collection", id, true)
	for _, f := range folders {
		s.RecordSyncChange(SyncModDevtools, "folder", f.ID, true)
	}
	for _, r := range reqs {
		s.RecordSyncChange(SyncModDevtools, r.SyncEntity(), r.ID, true)
	}
	for _, v := range vars {
		s.RecordSyncChange(SyncModDevtools, "var", v.ID, true)
	}
	return nil
}

func (s *Store) SyncUpsertDevtoolsCollection(c DevtoolsCollection, updateSecret bool) error {
	if c.DefaultHeaders == nil {
		c.DefaultHeaders = []DevtoolsKV{}
	}
	hdrRaw, _ := json.Marshal(c.DefaultHeaders)
	authSafe := c.Auth
	secretPlain := authSafe.Secret
	if secretPlain != "" {
		authSafe.HasSecret = true
	}
	authSafe.Secret = "" // NEVER store plaintext secret in main table JSON!
	authRaw, _ := json.Marshal(authSafe)
	now := time.Now().UTC().Unix()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = now
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_collections (id, name, default_headers, auth_json, sort, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, default_headers=excluded.default_headers, auth_json=excluded.auth_json, sort=excluded.sort, updated_at=excluded.updated_at
	`, c.ID, c.Name, string(hdrRaw), string(authRaw), c.Sort, c.CreatedAt, c.UpdatedAt)
	if err != nil {
		return err
	}
	if updateSecret {
		_ = s.SetDevtoolsSecret(c.ID, "auth_secret", secretPlain)
	}
	return nil
}

func (s *Store) SyncDeleteDevtoolsCollection(id string) error {
	if reqs, err := s.ListDevtoolsRequests(id); err == nil {
		for _, r := range reqs {
			s.DeleteDevtoolsSecrets(r.ID)
		}
	}
	if vars, err := s.ListDevtoolsVars("collection", id, false); err == nil {
		for _, v := range vars {
			s.DeleteDevtoolsSecrets(v.ID)
		}
	}
	s.DeleteDevtoolsSecrets(id)
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_vars WHERE scope='collection' AND scope_id=?`, id)
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_requests WHERE collection_id=?`, id)
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_folders WHERE collection_id=?`, id)
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_collections WHERE id=?`, id)
	return err
}

func (s *Store) ListDevtoolsCollections(includeSecrets bool) ([]DevtoolsCollection, error) {
	rows, err := s.wb.DB().Query(`SELECT id, name, default_headers, auth_json, sort, created_at, updated_at FROM devtools_http_collections ORDER BY sort ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	out := []DevtoolsCollection{}
	for rows.Next() {
		var c DevtoolsCollection
		var hdrStr, authStr string
		if rows.Scan(&c.ID, &c.Name, &hdrStr, &authStr, &c.Sort, &c.CreatedAt, &c.UpdatedAt) == nil {
			_ = json.Unmarshal([]byte(hdrStr), &c.DefaultHeaders)
			_ = json.Unmarshal([]byte(authStr), &c.Auth)
			if c.DefaultHeaders == nil {
				c.DefaultHeaders = []DevtoolsKV{}
			}
			out = append(out, c)
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return nil, rerr
	}
	for i := range out {
		sec := s.GetDevtoolsSecret(out[i].ID, "auth_secret")
		if sec != "" {
			out[i].Auth.HasSecret = true
			if includeSecrets {
				out[i].Auth.Secret = sec
			}
		}
	}
	return out, nil
}

func (s *Store) GetDevtoolsCollection(id string, includeSecrets bool) (*DevtoolsCollection, error) {
	var c DevtoolsCollection
	var hdrStr, authStr string
	err := s.wb.DB().QueryRow(`SELECT id, name, default_headers, auth_json, sort, created_at, updated_at FROM devtools_http_collections WHERE id=?`, id).
		Scan(&c.ID, &c.Name, &hdrStr, &authStr, &c.Sort, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(hdrStr), &c.DefaultHeaders)
	_ = json.Unmarshal([]byte(authStr), &c.Auth)
	if c.DefaultHeaders == nil {
		c.DefaultHeaders = []DevtoolsKV{}
	}
	sec := s.GetDevtoolsSecret(c.ID, "auth_secret")
	if sec != "" {
		c.Auth.HasSecret = true
		if includeSecrets {
			c.Auth.Secret = sec
		}
	}
	return &c, nil
}

// ---------------------------------------------------------------- Folders

func (s *Store) SaveDevtoolsFolder(f DevtoolsFolder) (*DevtoolsFolder, error) {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" || f.CollectionID == "" {
		return nil, errors.New("文件夹名称和所属集合不能为空")
	}
	if f.ID == "" {
		f.ID = uuid.NewString()
	}
	if err := s.SyncUpsertDevtoolsFolder(f); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModDevtools, "folder", f.ID, false)
	return &f, nil
}

func (s *Store) DeleteDevtoolsFolder(id string) error {
	reqs, err := s.ListDevtoolsRequests("")
	if err != nil {
		return err
	}
	if err := s.SyncDeleteDevtoolsFolder(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModDevtools, "folder", id, true)
	// The requests moved to the collection root; save them as user edits so the move is merged.
	for _, r := range reqs {
		if r.FolderID != id {
			continue
		}
		full, err := s.GetDevtoolsRequest(r.ID, true)
		if err != nil {
			return err
		}
		if full.FieldTS == nil {
			full.FieldTS = map[string]int64{}
		}
		full.FieldTS["meta"] = maxInt64(full.FieldTS["meta"]+1, time.Now().UTC().UnixMicro())
		if err := s.SyncUpsertDevtoolsRequest(*full, true); err != nil {
			return err
		}
		s.RecordSyncChange(SyncModDevtools, r.SyncEntity(), r.ID, false)
	}
	return nil
}

func (s *Store) SyncUpsertDevtoolsFolder(f DevtoolsFolder) error {
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_folders (id, collection_id, parent_id, name, sort) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET collection_id=excluded.collection_id, parent_id=excluded.parent_id, name=excluded.name, sort=excluded.sort
	`, f.ID, f.CollectionID, f.ParentID, f.Name, f.Sort)
	return err
}

func (s *Store) SyncDeleteDevtoolsFolder(id string) error {
	_, _ = s.wb.DB().Exec(`UPDATE devtools_http_requests SET folder_id='' WHERE folder_id=?`, id)
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_folders WHERE id=?`, id)
	return err
}

func (s *Store) ListDevtoolsFolders(collectionID string) ([]DevtoolsFolder, error) {
	q := `SELECT id, collection_id, parent_id, name, sort FROM devtools_http_folders`
	var args []any
	if collectionID != "" {
		q += ` WHERE collection_id=?`
		args = append(args, collectionID)
	}
	q += ` ORDER BY sort ASC, id ASC`
	rows, err := s.wb.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DevtoolsFolder{}
	for rows.Next() {
		var f DevtoolsFolder
		if rows.Scan(&f.ID, &f.CollectionID, &f.ParentID, &f.Name, &f.Sort) == nil {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetDevtoolsFolder(id string) (*DevtoolsFolder, error) {
	var f DevtoolsFolder
	err := s.wb.DB().QueryRow(`SELECT id, collection_id, parent_id, name, sort FROM devtools_http_folders WHERE id=?`, id).
		Scan(&f.ID, &f.CollectionID, &f.ParentID, &f.Name, &f.Sort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &f, err
}

// ---------------------------------------------------------------- Requests (with per-group FieldTS for offline merge)

func (s *Store) SaveDevtoolsRequest(r DevtoolsRequest) (*DevtoolsRequest, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		r.Name = r.URL
	}
	if r.Name == "" {
		r.Name = "未命名请求"
	}
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.Method == "" {
		r.Method = "GET"
	}
	r.Method = strings.ToUpper(r.Method)
	now := time.Now().UTC().Unix()
	nowMicro := time.Now().UTC().UnixMicro()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now

	fts := map[string]int64{}
	if prev, err := s.GetDevtoolsRequest(r.ID, true); err == nil && prev != nil {
		r.Kind = prev.Kind
		for k, v := range prev.FieldTS {
			fts[k] = v
		}
		if prev.Name != r.Name || prev.Method != r.Method || prev.URL != r.URL || prev.FolderID != r.FolderID || prev.CollectionID != r.CollectionID {
			fts["meta"] = maxInt64(fts["meta"]+1, nowMicro)
		}
		if !jsonEq(prev.Params, r.Params) {
			fts["params"] = maxInt64(fts["params"]+1, nowMicro)
		}
		if !jsonEq(prev.Headers, r.Headers) {
			fts["headers"] = maxInt64(fts["headers"]+1, nowMicro)
		}
		if !jsonEq(prev.Body, r.Body) {
			fts["body"] = maxInt64(fts["body"]+1, nowMicro)
		}
		if !jsonEq(prev.Auth, r.Auth) {
			fts["auth"] = maxInt64(fts["auth"]+1, nowMicro)
		}
		if !jsonEq(prev.Options, r.Options) {
			fts["options"] = maxInt64(fts["options"]+1, nowMicro)
		}
		if r.Kind == DevtoolsKindWS && !jsonEq(prev.WS, r.WS) {
			fts["ws"] = maxInt64(fts["ws"]+1, nowMicro)
		}
	} else {
		for _, k := range []string{"meta", "params", "headers", "body", "auth", "options"} {
			fts[k] = nowMicro
		}
		if r.Kind == DevtoolsKindWS {
			fts["ws"] = nowMicro
		}
	}
	r.FieldTS = fts
	if err := s.SyncUpsertDevtoolsRequest(r, true); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModDevtools, r.SyncEntity(), r.ID, false)
	return &r, nil
}

func (w *DevtoolsWS) normalized() *DevtoolsWS {
	out := DevtoolsWS{Subprotocols: []string{}, Messages: []DevtoolsWSMessage{}}
	if w != nil {
		out.Subprotocols = append(out.Subprotocols, w.Subprotocols...)
		out.Messages = append(out.Messages, w.Messages...)
		out.PingSec = min(max(w.PingSec, 0), 3600)
	}
	return &out
}

// DuplicateDevtoolsRequest copies a saved request, including its stored secret, next to the original.
func (s *Store) DuplicateDevtoolsRequest(id string) (*DevtoolsRequest, error) {
	r, err := s.GetDevtoolsRequest(id, true)
	if err != nil {
		return nil, err
	}
	r.ID, r.CreatedAt, r.FieldTS = "", 0, nil
	r.Name += " 副本"
	return s.SaveDevtoolsRequest(*r)
}

func jsonEq(a, b any) bool {
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ba) == string(bb)
}

func (s *Store) DeleteDevtoolsRequest(id string) error {
	prev, err := s.GetDevtoolsRequest(id, false)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.SyncDeleteDevtoolsRequest(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModDevtools, prev.SyncEntity(), id, true)
	return nil
}

func (s *Store) SyncUpsertDevtoolsRequest(r DevtoolsRequest, updateSecret bool) error {
	if r.Params == nil {
		r.Params = []DevtoolsKV{}
	}
	if r.Headers == nil {
		r.Headers = []DevtoolsKV{}
	}
	if r.FieldTS == nil {
		r.FieldTS = map[string]int64{}
	}
	wsRaw := ""
	if r.Kind == DevtoolsKindWS {
		raw, _ := json.Marshal(r.WS.normalized())
		wsRaw = string(raw)
	} else {
		r.Kind = ""
	}
	authSafe := r.Auth
	secretPlain := authSafe.Secret
	if secretPlain != "" {
		authSafe.HasSecret = true
	}
	authSafe.Secret = ""

	pRaw, _ := json.Marshal(r.Params)
	hRaw, _ := json.Marshal(r.Headers)
	bRaw, _ := json.Marshal(r.Body)
	aRaw, _ := json.Marshal(authSafe)
	oRaw, _ := json.Marshal(r.Options)
	fRaw, _ := json.Marshal(r.FieldTS)
	now := time.Now().UTC().Unix()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = now
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_requests (id, collection_id, folder_id, name, method, url, params_json, headers_json, body_json, auth_json, options_json, sort, field_ts, created_at, updated_at, kind, ws_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			collection_id=excluded.collection_id, folder_id=excluded.folder_id, name=excluded.name,
			method=excluded.method, url=excluded.url, params_json=excluded.params_json, headers_json=excluded.headers_json,
			body_json=excluded.body_json, auth_json=excluded.auth_json, options_json=excluded.options_json,
			sort=excluded.sort, field_ts=excluded.field_ts, updated_at=excluded.updated_at,
			kind=excluded.kind, ws_json=excluded.ws_json
	`, r.ID, r.CollectionID, r.FolderID, r.Name, r.Method, r.URL, string(pRaw), string(hRaw), string(bRaw), string(aRaw), string(oRaw), r.Sort, string(fRaw), r.CreatedAt, r.UpdatedAt, r.Kind, wsRaw)
	if err != nil {
		return err
	}
	if updateSecret {
		_ = s.SetDevtoolsSecret(r.ID, "auth_secret", secretPlain)
	}
	return nil
}

func (s *Store) SyncDeleteDevtoolsRequest(id string) error {
	s.DeleteDevtoolsSecrets(id)
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_requests WHERE id=?`, id)
	return err
}

func (s *Store) ListDevtoolsRequests(collectionID string) ([]DevtoolsRequest, error) {
	q := `SELECT id, collection_id, folder_id, name, method, url, params_json, headers_json, body_json, auth_json, options_json, sort, field_ts, created_at, updated_at, kind, ws_json FROM devtools_http_requests`
	var args []any
	if collectionID != "" {
		q += ` WHERE collection_id=?`
		args = append(args, collectionID)
	}
	q += ` ORDER BY sort ASC, id ASC`
	rows, err := s.wb.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	out := []DevtoolsRequest{}
	for rows.Next() {
		if req, err := s.scanDevtoolsRequestRow(rows); err == nil {
			out = append(out, req)
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return nil, rerr
	}
	for i := range out {
		if sec := s.GetDevtoolsSecret(out[i].ID, "auth_secret"); sec != "" {
			out[i].Auth.HasSecret = true
		}
	}
	return out, nil
}

func (s *Store) GetDevtoolsRequest(id string, includeSecrets bool) (*DevtoolsRequest, error) {
	row := s.wb.DB().QueryRow(`SELECT id, collection_id, folder_id, name, method, url, params_json, headers_json, body_json, auth_json, options_json, sort, field_ts, created_at, updated_at, kind, ws_json FROM devtools_http_requests WHERE id=?`, id)
	req, err := s.scanDevtoolsRequestRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if sec := s.GetDevtoolsSecret(req.ID, "auth_secret"); sec != "" {
		req.Auth.HasSecret = true
		if includeSecrets {
			req.Auth.Secret = sec
		}
	}
	return &req, nil
}

func (s *Store) scanDevtoolsRequestRow(r rowScanner) (DevtoolsRequest, error) {
	var req DevtoolsRequest
	var pStr, hStr, bStr, aStr, oStr, fStr, wsStr string
	if err := r.Scan(&req.ID, &req.CollectionID, &req.FolderID, &req.Name, &req.Method, &req.URL, &pStr, &hStr, &bStr, &aStr, &oStr, &req.Sort, &fStr, &req.CreatedAt, &req.UpdatedAt, &req.Kind, &wsStr); err != nil {
		return req, err
	}
	_ = json.Unmarshal([]byte(pStr), &req.Params)
	_ = json.Unmarshal([]byte(hStr), &req.Headers)
	_ = json.Unmarshal([]byte(bStr), &req.Body)
	_ = json.Unmarshal([]byte(aStr), &req.Auth)
	_ = json.Unmarshal([]byte(oStr), &req.Options)
	_ = json.Unmarshal([]byte(fStr), &req.FieldTS)
	if req.Kind == DevtoolsKindWS {
		req.WS = &DevtoolsWS{}
		_ = json.Unmarshal([]byte(wsStr), req.WS)
		req.WS = req.WS.normalized()
	}
	if req.Params == nil {
		req.Params = []DevtoolsKV{}
	}
	if req.Headers == nil {
		req.Headers = []DevtoolsKV{}
	}
	return req, nil
}

// ---------------------------------------------------------------- Envs & Vars

func (s *Store) SaveDevtoolsEnv(e DevtoolsEnv) (*DevtoolsEnv, error) {
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" {
		return nil, errors.New("环境名称不能为空")
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	now := time.Now().UTC().Unix()
	if e.CreatedAt == 0 {
		e.CreatedAt = now
	}
	e.UpdatedAt = now
	if err := s.SyncUpsertDevtoolsEnv(e); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModDevtools, "env", e.ID, false)
	return &e, nil
}

func (s *Store) DeleteDevtoolsEnv(id string) error {
	vars, _ := s.ListDevtoolsVars("env", id, false)
	if err := s.SyncDeleteDevtoolsEnv(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModDevtools, "env", id, true)
	for _, v := range vars {
		s.RecordSyncChange(SyncModDevtools, "var", v.ID, true)
	}
	return nil
}

func (s *Store) SyncUpsertDevtoolsEnv(e DevtoolsEnv) error {
	now := time.Now().UTC().Unix()
	if e.CreatedAt == 0 {
		e.CreatedAt = now
	}
	if e.UpdatedAt == 0 {
		e.UpdatedAt = now
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_envs (id, name, sort, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, sort=excluded.sort, updated_at=excluded.updated_at
	`, e.ID, e.Name, e.Sort, e.CreatedAt, e.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteDevtoolsEnv(id string) error {
	if vars, err := s.ListDevtoolsVars("env", id, false); err == nil {
		for _, v := range vars {
			s.DeleteDevtoolsSecrets(v.ID)
		}
	}
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_vars WHERE scope='env' AND scope_id=?`, id)
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_envs WHERE id=?`, id)
	return err
}

func (s *Store) ListDevtoolsEnvs() ([]DevtoolsEnv, error) {
	rows, err := s.wb.DB().Query(`SELECT id, name, sort, created_at, updated_at FROM devtools_http_envs ORDER BY sort ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DevtoolsEnv{}
	for rows.Next() {
		var e DevtoolsEnv
		if rows.Scan(&e.ID, &e.Name, &e.Sort, &e.CreatedAt, &e.UpdatedAt) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetDevtoolsEnv(id string) (*DevtoolsEnv, error) {
	var e DevtoolsEnv
	err := s.wb.DB().QueryRow(`SELECT id, name, sort, created_at, updated_at FROM devtools_http_envs WHERE id=?`, id).
		Scan(&e.ID, &e.Name, &e.Sort, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

func (s *Store) SaveDevtoolsVar(v DevtoolsVar) (*DevtoolsVar, error) {
	v.Key = strings.TrimSpace(v.Key)
	if v.Key == "" {
		return nil, errors.New("变量名不能为空")
	}
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	if v.Scope == "" {
		v.Scope = "global"
	}
	if err := s.SyncUpsertDevtoolsVar(v, true); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModDevtools, "var", v.ID, false)
	return &v, nil
}

func (s *Store) DeleteDevtoolsVar(id string) error {
	if err := s.SyncDeleteDevtoolsVar(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModDevtools, "var", id, true)
	return nil
}

func (s *Store) SyncUpsertDevtoolsVar(v DevtoolsVar, updateSecret bool) error {
	secFlag, hasSec, en := 0, 0, 0
	storedVal := v.Value
	secretVal := ""
	if v.Secret {
		secFlag = 1
		storedVal = "" // Never write plaintext secret to main table!
		if v.Value != "" {
			secretVal = v.Value
			hasSec = 1
		} else if v.HasSecret {
			hasSec = 1
		}
	}
	if v.Enabled {
		en = 1
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_vars (id, scope, scope_id, key_name, value_text, secret, has_secret, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET scope=excluded.scope, scope_id=excluded.scope_id, key_name=excluded.key_name,
			value_text=excluded.value_text, secret=excluded.secret, has_secret=excluded.has_secret, enabled=excluded.enabled
	`, v.ID, v.Scope, v.ScopeID, v.Key, storedVal, secFlag, hasSec, en)
	if err != nil {
		return err
	}
	if updateSecret {
		if v.Secret {
			_ = s.SetDevtoolsSecret(v.ID, "var_value", secretVal)
		} else {
			s.DeleteDevtoolsSecrets(v.ID)
		}
	}
	return nil
}

func (s *Store) SyncDeleteDevtoolsVar(id string) error {
	s.DeleteDevtoolsSecrets(id)
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_vars WHERE id=?`, id)
	return err
}

func (s *Store) ListDevtoolsVars(scope, scopeID string, includeSecrets bool) ([]DevtoolsVar, error) {
	q := `SELECT id, scope, scope_id, key_name, value_text, secret, has_secret, enabled FROM devtools_http_vars WHERE 1=1`
	var args []any
	if scope != "" {
		q += ` AND scope=?`
		args = append(args, scope)
	}
	if scopeID != "" {
		q += ` AND scope_id=?`
		args = append(args, scopeID)
	}
	q += ` ORDER BY key_name ASC, id ASC`
	rows, err := s.wb.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	out := []DevtoolsVar{}
	for rows.Next() {
		var v DevtoolsVar
		var sec, hasSec, en int
		if rows.Scan(&v.ID, &v.Scope, &v.ScopeID, &v.Key, &v.Value, &sec, &hasSec, &en) == nil {
			v.Secret = sec != 0
			v.HasSecret = hasSec != 0
			v.Enabled = en != 0
			out = append(out, v)
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return nil, rerr
	}
	for i := range out {
		if out[i].Secret {
			plain := s.GetDevtoolsSecret(out[i].ID, "var_value")
			if plain != "" {
				out[i].HasSecret = true
				if includeSecrets {
					out[i].Value = plain
				}
			}
		}
	}
	return out, nil
}

func (s *Store) GetDevtoolsVar(id string, includeSecrets bool) (*DevtoolsVar, error) {
	var v DevtoolsVar
	var sec, hasSec, en int
	err := s.wb.DB().QueryRow(`SELECT id, scope, scope_id, key_name, value_text, secret, has_secret, enabled FROM devtools_http_vars WHERE id=?`, id).
		Scan(&v.ID, &v.Scope, &v.ScopeID, &v.Key, &v.Value, &sec, &hasSec, &en)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Secret = sec != 0
	v.HasSecret = hasSec != 0
	v.Enabled = en != 0
	if v.Secret {
		plain := s.GetDevtoolsSecret(v.ID, "var_value")
		if plain != "" {
			v.HasSecret = true
			if includeSecrets {
				v.Value = plain
			}
		}
	}
	return &v, nil
}

// ---------------------------------------------------------------- Local History (NOT synced, capped at 200)

func (s *Store) AddDevtoolsHistory(e DevtoolsHistoryEntry) error {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO devtools_http_history (id, method, url, request_json, status_code, duration_ms, size_bytes, error_msg, created_at, kind)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, e.ID, e.Method, e.URL, e.RequestJSON, e.StatusCode, e.DurationMs, e.SizeBytes, e.Error, e.CreatedAt, e.Kind)
	if err != nil {
		return err
	}
	_, _ = s.wb.DB().Exec(`DELETE FROM devtools_http_history WHERE id NOT IN (SELECT id FROM devtools_http_history ORDER BY created_at DESC LIMIT 200)`)
	return nil
}

func (s *Store) ListDevtoolsHistory(limit int) ([]DevtoolsHistoryEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.wb.DB().Query(`SELECT id, method, url, request_json, status_code, duration_ms, size_bytes, error_msg, created_at, kind FROM devtools_http_history ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DevtoolsHistoryEntry{}
	for rows.Next() {
		var e DevtoolsHistoryEntry
		if rows.Scan(&e.ID, &e.Method, &e.URL, &e.RequestJSON, &e.StatusCode, &e.DurationMs, &e.SizeBytes, &e.Error, &e.CreatedAt, &e.Kind) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (s *Store) ClearDevtoolsHistory() error {
	_, err := s.wb.DB().Exec(`DELETE FROM devtools_http_history`)
	return err
}
