// 宿主连接器仓储管理本机启用状态与受保护配置，按调用场景提供最小查询。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

// TailscaleControlProfile describes one portable Tailscale/Headscale control server entry.
// Profiles are keyed deterministically by normalized ServerURL so multiple devices can add their
// own Headscale/control servers without overwriting each other's active local selection.
//
// Machine-local fields (connector enabled/binary/privilege/target, headscale_host="local",
// active daemon login state, exit node, advertised routes, hostname) are strictly excluded.
type TailscaleControlProfile struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ServerURL       string `json:"server_url"`
	HeadscaleHostID string `json:"headscale_host_id,omitempty"` // managed host ID only; NEVER "local"
	DefaultUser     string `json:"default_user,omitempty"`
	APIKey          string `json:"-"` // stored encrypted in connector Secrets["hs_api_key:<id>"]
	HasAPIKey       bool   `json:"has_api_key,omitempty"`
}

// NormalizeTailscaleControlURL normalizes a control server URL for deduplication and sync keys.
func NormalizeTailscaleControlURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.Fragment = ""
	return u.String()
}

// TailscaleControlProfileID returns the deterministic sync EntityID for a control server URL.
func TailscaleControlProfileID(serverURL string) string {
	norm := NormalizeTailscaleControlURL(serverURL)
	if norm == "" {
		return ""
	}
	return SyncDeterministicUUID5("ts-control-profile", norm)
}

// ParseTailscaleLoginServers splits login_servers accepting comma, Chinese comma, whitespace, or newline.
func ParseTailscaleLoginServers(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	}) {
		p = NormalizeTailscaleControlURL(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// SanitizeSyncHeadscaleHost strips machine-local semantics ("local") so one device's local
// Headscale never leaks to another device over multi-device sync.
func SanitizeSyncHeadscaleHost(host string) string {
	h := strings.TrimSpace(host)
	if h == "" || strings.EqualFold(h, "local") {
		return ""
	}
	if id, ok := strings.CutPrefix(h, "host:"); ok {
		return strings.TrimSpace(id)
	}
	return h
}

func profileAPIKeySecretKey(profileID string) string { return "hs_api_key:" + profileID }

// Connector is the saved configuration of one external-tool integration.
//
// Settings holds non-secret values (URL, username, binary path, execution target ...). Secrets holds
// credentials; both are stored encrypted, and Secrets is never serialized to API responses — handlers
// report only which secret keys are set.
type Connector struct {
	ID        string            `json:"id"`
	Enabled   bool              `json:"enabled"`
	Settings  map[string]string `json:"settings"`
	Secrets   map[string]string `json:"-"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// ConnectorInput replaces a connector's configuration.
//
// Secrets with an empty value keep the stored secret (so the UI never needs to round-trip it);
// keys listed in ClearSecrets are removed.
type ConnectorInput struct {
	Enabled      bool              `json:"enabled"`
	Settings     map[string]string `json:"settings"`
	Secrets      map[string]string `json:"secrets"`
	ClearSecrets []string          `json:"clear_secrets"`
}

type connectorPayload struct {
	Settings map[string]string `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
}

func (s *Store) migrateConnectors() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS connectors (
	id TEXT PRIMARY KEY,
	enabled INTEGER NOT NULL DEFAULT 0,
	config_enc TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);`)
	return err
}

// HasSavedConnector 接收 ctx（请求上下文）和 id（连接器标识字符串），返回是否存在已保存配置或查询错误。
// 备份选择只需区分从未配置与已配置，不读取密文。单次主键查询使用语句快照，不持锁等待后续网络导出。
func (s *Store) HasSavedConnector(ctx context.Context, id string) (bool, error) {
	var saved bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM connectors WHERE id=?)", id).Scan(&saved)
	return saved, err
}

// GetConnector returns the saved connector, or a disabled empty one when it was never configured.
func (s *Store) GetConnector(id string) (*Connector, error) {
	var enabled int
	var enc string
	var updated time.Time
	err := s.db.QueryRow(`SELECT enabled, config_enc, updated_at FROM connectors WHERE id=?`, id).Scan(&enabled, &enc, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return &Connector{ID: id, Settings: map[string]string{}, Secrets: map[string]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var p connectorPayload
	s.unmarshalProtectedJSON(enc, &p)
	c := &Connector{ID: id, Enabled: enabled == 1, Settings: p.Settings, Secrets: p.Secrets, UpdatedAt: updated}
	if c.Settings == nil {
		c.Settings = map[string]string{}
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	return c, nil
}

// SaveConnector replaces the connector's settings and merges secrets (see ConnectorInput).
func (s *Store) SaveConnector(id string, in ConnectorInput) (*Connector, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("connector id 不能为空")
	}
	cur, err := s.GetConnector(id)
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	for k, v := range in.Settings {
		if k = strings.TrimSpace(k); k != "" {
			settings[k] = strings.TrimSpace(v)
		}
	}
	// Preserve structured control_profiles when saving via the generic connector form (which only
	// submits declared Spec fields like binary/privilege/target).
	if id == "tailscale" {
		if _, hasProfiles := settings["control_profiles"]; !hasProfiles {
			if prev, ok := cur.Settings["control_profiles"]; ok && prev != "" {
				settings["control_profiles"] = prev
			}
		}
	}
	secrets := map[string]string{}
	for k, v := range cur.Secrets {
		secrets[k] = v
	}
	for k, v := range in.Secrets {
		if k = strings.TrimSpace(k); k != "" && v != "" {
			secrets[k] = v
		}
	}
	for _, k := range in.ClearSecrets {
		delete(secrets, k)
	}
	enc, err := s.marshalEncryptedJSON(connectorPayload{Settings: settings, Secrets: secrets})
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`
		INSERT INTO connectors (id, enabled, config_enc, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, config_enc=excluded.config_enc, updated_at=excluded.updated_at
	`, id, boolToInt(in.Enabled), enc, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if id == "tailscale" {
		s.emitTailscaleProfileChanges(cur, settings, secrets)
	}
	return s.GetConnector(id)
}

func (s *Store) emitTailscaleProfileChanges(prev *Connector, nextSettings, nextSecrets map[string]string) {
	oldProfiles := extractTailscaleProfiles(prev.Settings, prev.Secrets)
	newProfiles := extractTailscaleProfiles(nextSettings, nextSecrets)
	oldMap := map[string]TailscaleControlProfile{}
	for _, p := range oldProfiles {
		oldMap[p.ID] = p
	}
	newMap := map[string]TailscaleControlProfile{}
	for _, p := range newProfiles {
		newMap[p.ID] = p
	}
	for id, np := range newMap {
		op, ok := oldMap[id]
		if !ok || op != np {
			s.RecordSyncChange(SyncModTailscale, "control_profile", id, false)
		}
	}
	for id := range oldMap {
		if _, ok := newMap[id]; !ok {
			s.RecordSyncChange(SyncModTailscale, "control_profile", id, true)
		}
	}
}

func extractTailscaleProfiles(settings, secrets map[string]string) []TailscaleControlProfile {
	byID := map[string]TailscaleControlProfile{}
	if raw := strings.TrimSpace(settings["control_profiles"]); raw != "" {
		var list []TailscaleControlProfile
		if json.Unmarshal([]byte(raw), &list) == nil {
			for _, p := range list {
				norm := NormalizeTailscaleControlURL(p.ServerURL)
				if norm == "" {
					continue
				}
				id := TailscaleControlProfileID(norm)
				p.ID = id
				p.ServerURL = norm
				p.Name = strings.TrimSpace(p.Name)
				p.HeadscaleHostID = SanitizeSyncHeadscaleHost(p.HeadscaleHostID)
				p.DefaultUser = strings.TrimSpace(p.DefaultUser)
				if secrets != nil {
					p.APIKey = strings.TrimSpace(secrets[profileAPIKeySecretKey(id)])
				}
				p.HasAPIKey = p.APIKey != ""
				byID[id] = p
			}
		}
	}
	// Back-fill legacy login_servers / headscale_user / headscale_host so existing setups work
	// seamlessly without requiring manual migration.
	legacyServers := ParseTailscaleLoginServers(settings["login_servers"])
	legacyHost := SanitizeSyncHeadscaleHost(settings["headscale_host"])
	legacyUser := strings.TrimSpace(settings["headscale_user"])
	for i, srv := range legacyServers {
		id := TailscaleControlProfileID(srv)
		if _, exists := byID[id]; exists {
			continue
		}
		p := TailscaleControlProfile{
			ID:        id,
			ServerURL: srv,
		}
		if i == 0 {
			p.HeadscaleHostID = legacyHost
			p.DefaultUser = legacyUser
		}
		if secrets != nil {
			p.APIKey = strings.TrimSpace(secrets[profileAPIKeySecretKey(id)])
		}
		p.HasAPIKey = p.APIKey != ""
		byID[id] = p
	}
	out := make([]TailscaleControlProfile, 0, len(byID))
	for _, p := range byID {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ServerURL < out[j].ServerURL })
	return out
}

// ListTailscaleControlProfiles returns all configured portable Tailscale/Headscale control profiles.
func (s *Store) ListTailscaleControlProfiles() ([]TailscaleControlProfile, error) {
	c, err := s.GetConnector("tailscale")
	if err != nil {
		return nil, err
	}
	return extractTailscaleProfiles(c.Settings, c.Secrets), nil
}

// UpsertTailscaleControlProfile saves a single control profile locally and emits to sync_outbox.
// If preserveAPIKey is true and p.APIKey is empty, any existing encrypted API key is preserved.
func (s *Store) UpsertTailscaleControlProfile(p TailscaleControlProfile, preserveAPIKey bool) (*TailscaleControlProfile, error) {
	saved, err := s.upsertTailscaleControlProfile(p, preserveAPIKey, true)
	return saved, err
}

// SyncUpsertTailscaleControlProfile applies a remote control profile without emitting to sync_outbox.
func (s *Store) SyncUpsertTailscaleControlProfile(p TailscaleControlProfile, preserveAPIKey bool) error {
	_, err := s.upsertTailscaleControlProfile(p, preserveAPIKey, false)
	return err
}

func (s *Store) upsertTailscaleControlProfile(p TailscaleControlProfile, preserveAPIKey, emitSync bool) (*TailscaleControlProfile, error) {
	norm := NormalizeTailscaleControlURL(p.ServerURL)
	if norm == "" {
		return nil, errors.New("控制服务器地址不能为空")
	}
	p.ID = TailscaleControlProfileID(norm)
	p.ServerURL = norm
	p.Name = strings.TrimSpace(p.Name)
	p.HeadscaleHostID = SanitizeSyncHeadscaleHost(p.HeadscaleHostID)
	p.DefaultUser = strings.TrimSpace(p.DefaultUser)
	p.APIKey = strings.TrimSpace(p.APIKey)

	cur, err := s.GetConnector("tailscale")
	if err != nil {
		return nil, err
	}
	profiles := extractTailscaleProfiles(cur.Settings, cur.Secrets)
	replaced := false
	for i := range profiles {
		if profiles[i].ID == p.ID {
			if preserveAPIKey && p.APIKey == "" {
				p.APIKey = profiles[i].APIKey
			}
			profiles[i] = p
			replaced = true
			break
		}
	}
	if !replaced {
		profiles = append(profiles, p)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].ServerURL < profiles[j].ServerURL })
	if err := s.writeTailscaleProfiles(cur, profiles); err != nil {
		return nil, err
	}
	p.HasAPIKey = p.APIKey != ""
	if emitSync {
		s.RecordSyncChange(SyncModTailscale, "control_profile", p.ID, false)
	}
	return &p, nil
}

// DeleteTailscaleControlProfile removes a control profile locally and emits a tombstone.
func (s *Store) DeleteTailscaleControlProfile(id string) error {
	_, err := s.deleteTailscaleControlProfile(id, true)
	return err
}

// SyncDeleteTailscaleControlProfile removes a control profile without emitting to sync_outbox.
func (s *Store) SyncDeleteTailscaleControlProfile(id string) (bool, error) {
	return s.deleteTailscaleControlProfile(id, false)
}

func (s *Store) deleteTailscaleControlProfile(id string, emitSync bool) (bool, error) {
	cur, err := s.GetConnector("tailscale")
	if err != nil {
		return false, err
	}
	profiles := extractTailscaleProfiles(cur.Settings, cur.Secrets)
	next := make([]TailscaleControlProfile, 0, len(profiles))
	removed := false
	for _, p := range profiles {
		if p.ID == id {
			removed = true
			continue
		}
		next = append(next, p)
	}
	if !removed {
		return false, nil
	}
	if err := s.writeTailscaleProfiles(cur, next); err != nil {
		return false, err
	}
	if emitSync {
		s.RecordSyncChange(SyncModTailscale, "control_profile", id, true)
	}
	return true, nil
}

func (s *Store) writeTailscaleProfiles(cur *Connector, profiles []TailscaleControlProfile) error {
	settings := map[string]string{}
	for k, v := range cur.Settings {
		settings[k] = v
	}
	secrets := map[string]string{}
	for k, v := range cur.Secrets {
		if !strings.HasPrefix(k, "hs_api_key:") {
			secrets[k] = v
		}
	}
	urls := make([]string, 0, len(profiles))
	for _, p := range profiles {
		urls = append(urls, p.ServerURL)
		if p.APIKey != "" {
			secrets[profileAPIKeySecretKey(p.ID)] = p.APIKey
		}
	}
	if len(profiles) == 0 {
		delete(settings, "control_profiles")
		delete(settings, "login_servers")
	} else {
		raw, err := json.Marshal(profiles)
		if err != nil {
			return err
		}
		settings["control_profiles"] = string(raw)
		settings["login_servers"] = strings.Join(urls, ", ")
		// Fill legacy headscale_user / headscale_host hints only when locally unset (never overwrite
		// an existing local override or "local" host).
		if strings.TrimSpace(settings["headscale_user"]) == "" {
			for _, p := range profiles {
				if p.DefaultUser != "" {
					settings["headscale_user"] = p.DefaultUser
					break
				}
			}
		}
		if strings.TrimSpace(settings["headscale_host"]) == "" {
			for _, p := range profiles {
				if p.HeadscaleHostID != "" {
					settings["headscale_host"] = p.HeadscaleHostID
					break
				}
			}
		}
	}
	enc, err := s.marshalEncryptedJSON(connectorPayload{Settings: settings, Secrets: secrets})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO connectors (id, enabled, config_enc, updated_at) VALUES ('tailscale', ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET config_enc=excluded.config_enc, updated_at=excluded.updated_at
	`, boolToInt(cur.Enabled), enc, time.Now().UTC())
	return err
}

// SyncSaveTailscalePortableSettings updates legacy portable Tailscale fields (used for backward-
// compatible import of old v1 sync records) while preserving local binary/privilege/target/enabled
// and local headscale_host="local" overrides, and NEVER emitting to sync_outbox.
func (s *Store) SyncSaveTailscalePortableSettings(loginServers, headscaleUser, headscaleHost string) error {
	cur, err := s.GetConnector("tailscale")
	if err != nil {
		return err
	}
	settings := map[string]string{}
	for k, v := range cur.Settings {
		settings[k] = v
	}
	servers := ParseTailscaleLoginServers(loginServers)
	if len(servers) > 0 {
		settings["login_servers"] = strings.Join(servers, ", ")
	} else {
		delete(settings, "login_servers")
	}
	if u := strings.TrimSpace(headscaleUser); u != "" {
		settings["headscale_user"] = u
	} else {
		delete(settings, "headscale_user")
	}
	// Never overwrite a local headscale_host="local" override with remote portable settings, and
	// never import a remote "local" value.
	if !strings.EqualFold(strings.TrimSpace(settings["headscale_host"]), "local") {
		if h := SanitizeSyncHeadscaleHost(headscaleHost); h != "" {
			settings["headscale_host"] = h
		} else {
			delete(settings, "headscale_host")
		}
	}
	enc, err := s.marshalEncryptedJSON(connectorPayload{Settings: settings, Secrets: cur.Secrets})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO connectors (id, enabled, config_enc, updated_at) VALUES ('tailscale', ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET config_enc=excluded.config_enc, updated_at=excluded.updated_at
	`, boolToInt(cur.Enabled), enc, time.Now().UTC())
	return err
}

// connectorEnabled 接收 id（string，连接器标识），返回当前设备的启用状态。
// 单键只读查询不需要事务或锁。菜单不需要配置或凭据，缺少记录或读取失败时按未启用处理。
func (s *Store) connectorEnabled(id string) bool {
	var enabled int
	return s.db.QueryRow("SELECT enabled FROM connectors WHERE id=?", id).Scan(&enabled) == nil && enabled == 1
}
