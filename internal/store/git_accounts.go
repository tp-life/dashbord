package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	GitProviderGitHub = "github"
	GitProviderGitLab = "gitlab"
	GitProviderGitea  = "gitea"
)

// GitAccount stores credentials and defaults for a remote Git hosting account
// (GitHub, self-hosted GitLab, Gitea / Forgejo). Tokens are encrypted at rest via AES-256-GCM.
type GitAccount struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Provider        string    `json:"provider"`         // github | gitlab | gitea
	BaseURL         string    `json:"base_url"`         // e.g. https://github.com, https://git.example.com
	Username        string    `json:"username"`         // auto-filled after connectivity check
	HasToken        bool      `json:"has_token"`        // never expose raw token to browser
	DefaultProtocol string    `json:"default_protocol"` // https | ssh
	SSHKeyID        string    `json:"ssh_key_id"`       // optional managed ssh_keys.id
	ViaProxy        bool      `json:"via_proxy"`        // clone through proxyd by default
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	// Decrypted PAT (never serialized to API JSON).
	Token string `json:"-"`
}

// GitAccountInput is the create/update payload for a GitAccount.
type GitAccountInput struct {
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	BaseURL         string `json:"base_url"`
	Username        string `json:"username"`
	Token           string `json:"token"`
	ClearToken      bool   `json:"clear_token,omitempty"`
	DefaultProtocol string `json:"default_protocol"`
	SSHKeyID        string `json:"ssh_key_id"`
	ViaProxy        bool   `json:"via_proxy"`
}

func (s *Store) migrateGitAccounts() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS git_accounts (
	id               TEXT PRIMARY KEY,
	name             TEXT NOT NULL,
	provider         TEXT NOT NULL,
	base_url         TEXT NOT NULL,
	username         TEXT NOT NULL DEFAULT '',
	token_enc        TEXT NOT NULL DEFAULT '',
	default_protocol TEXT NOT NULL DEFAULT 'https',
	ssh_key_id       TEXT NOT NULL DEFAULT '',
	via_proxy        INTEGER NOT NULL DEFAULT 0,
	created_at       DATETIME NOT NULL,
	updated_at       DATETIME NOT NULL
);
`)
	if err != nil {
		return err
	}
	return s.ensureColumn("projects_items", "git_account_id", "TEXT NOT NULL DEFAULT ''")
}

// NormalizeGitAccountInput validates and normalizes provider, base_url and default_protocol.
func NormalizeGitAccountInput(in GitAccountInput) (GitAccountInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Username = strings.TrimSpace(in.Username)
	in.Token = strings.TrimSpace(in.Token)
	in.DefaultProtocol = strings.ToLower(strings.TrimSpace(in.DefaultProtocol))
	in.SSHKeyID = strings.TrimSpace(in.SSHKeyID)

	if in.Name == "" {
		return in, errors.New("请填写账号名称")
	}
	switch in.Provider {
	case GitProviderGitHub, GitProviderGitLab, GitProviderGitea:
	default:
		return in, fmt.Errorf("不支持的平台类型：%s（仅支持 github / gitlab / gitea）", in.Provider)
	}
	if in.BaseURL == "" {
		if in.Provider == GitProviderGitHub {
			in.BaseURL = "https://github.com"
		} else {
			return in, errors.New("请填写服务器地址（如 https://git.example.com）")
		}
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return in, fmt.Errorf("无效的服务器地址：%s（需以 http:// 或 https:// 开头）", in.BaseURL)
	}
	if in.DefaultProtocol != "ssh" {
		in.DefaultProtocol = "https"
	}
	return in, nil
}

func (s *Store) scanGitAccount(r rowScanner) (*GitAccount, error) {
	var a GitAccount
	var tokenEnc string
	var viaProxy int
	err := r.Scan(
		&a.ID, &a.Name, &a.Provider, &a.BaseURL, &a.Username,
		&tokenEnc, &a.DefaultProtocol, &a.SSHKeyID, &viaProxy,
		&a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.ViaProxy = viaProxy != 0
	if tokenEnc != "" {
		if plain, err := s.cipher.Decrypt(tokenEnc); err == nil {
			a.Token = plain
			a.HasToken = plain != ""
		}
	}
	return &a, nil
}

// ListGitAccounts returns all saved Git accounts ordered by name.
func (s *Store) ListGitAccounts() ([]GitAccount, error) {
	rows, err := s.db.Query(`
		SELECT id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at
		FROM git_accounts ORDER BY name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitAccount{}
	for rows.Next() {
		a, err := s.scanGitAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// GetGitAccount returns a single Git account with decrypted token in memory.
func (s *Store) GetGitAccount(id string) (*GitAccount, error) {
	return s.scanGitAccount(s.db.QueryRow(`
		SELECT id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at
		FROM git_accounts WHERE id=?
	`, id))
}

// CreateGitAccount validates and stores a new Git account.
func (s *Store) CreateGitAccount(in GitAccountInput) (*GitAccount, error) {
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		return nil, err
	}
	tokenEnc, err := s.cipher.Encrypt(norm.Token)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		INSERT INTO git_accounts (id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, norm.Name, norm.Provider, norm.BaseURL, norm.Username, tokenEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), now, now)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPreferences, "git_account", id, false)
	return s.GetGitAccount(id)
}

// UpdateGitAccount updates an existing Git account. An empty Token preserves the saved token unless ClearToken is set.
func (s *Store) UpdateGitAccount(id string, in GitAccountInput) (*GitAccount, error) {
	cur, err := s.GetGitAccount(id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Provider) == "" {
		in.Provider = cur.Provider
	}
	if strings.TrimSpace(in.BaseURL) == "" {
		in.BaseURL = cur.BaseURL
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = cur.Name
	}
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		return nil, err
	}
	tok := cur.Token
	if norm.Token != "" {
		tok = norm.Token
	} else if norm.ClearToken {
		tok = ""
	}
	tokenEnc, err := s.cipher.Encrypt(tok)
	if err != nil {
		return nil, err
	}
	username := norm.Username
	if username == "" && !norm.ClearToken && norm.Token == "" {
		username = cur.Username
	}
	_, err = s.db.Exec(`
		UPDATE git_accounts
		SET name=?, provider=?, base_url=?, username=?, token_enc=?, default_protocol=?, ssh_key_id=?, via_proxy=?, updated_at=?
		WHERE id=?
	`, norm.Name, norm.Provider, norm.BaseURL, username, tokenEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPreferences, "git_account", id, false)
	return s.GetGitAccount(id)
}

// DeleteGitAccount removes a Git account and unlinks any projects referencing it.
func (s *Store) DeleteGitAccount(id string) error {
	var affectedProjects []string
	if rows, err := s.db.Query(`SELECT id FROM projects_items WHERE git_account_id=?`, id); err == nil {
		for rows.Next() {
			var pid string
			if rows.Scan(&pid) == nil {
				affectedProjects = append(affectedProjects, pid)
			}
		}
		_ = rows.Close()
	}
	res, err := s.db.Exec(`DELETE FROM git_accounts WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE projects_items SET git_account_id='' WHERE git_account_id=?`, id)
	s.RecordSyncChange(SyncModPreferences, "git_account", id, true)
	for _, pid := range affectedProjects {
		s.RecordSyncChange(SyncModProjects, "project", pid, false)
	}
	return nil
}

// SyncUpsertGitAccount inserts or updates a Git account from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local PAT token is preserved untouched.
func (s *Store) SyncUpsertGitAccount(a GitAccount, includeSecrets bool) error {
	cur, _ := s.GetGitAccount(a.ID)
	tok := ""
	if includeSecrets {
		tok = a.Token
	} else if cur != nil {
		tok = cur.Token
	}
	tokenEnc, err := s.cipher.Encrypt(tok)
	if err != nil {
		return err
	}
	proto := strings.ToLower(strings.TrimSpace(a.DefaultProtocol))
	if proto != "ssh" {
		proto = "https"
	}
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	_, err = s.db.Exec(`
		INSERT INTO git_accounts (id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, provider=excluded.provider, base_url=excluded.base_url,
			username=excluded.username, token_enc=excluded.token_enc,
			default_protocol=excluded.default_protocol, ssh_key_id=excluded.ssh_key_id,
			via_proxy=excluded.via_proxy, updated_at=excluded.updated_at
	`, a.ID, strings.TrimSpace(a.Name), strings.ToLower(strings.TrimSpace(a.Provider)),
		strings.TrimRight(strings.TrimSpace(a.BaseURL), "/"), strings.TrimSpace(a.Username),
		tokenEnc, proto, strings.TrimSpace(a.SSHKeyID), boolToInt(a.ViaProxy), a.CreatedAt.UTC(), now)
	return err
}

// SyncDeleteGitAccount removes a Git account from sync without emitting to outbox.
func (s *Store) SyncDeleteGitAccount(id string) error {
	_, _ = s.db.Exec(`UPDATE projects_items SET git_account_id='' WHERE git_account_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM git_accounts WHERE id=?`, id)
	return err
}
