// Git 账号属于宿主偏好。项目和密钥的关联通过稳定标识处理，不在账号查询中拼接业务表。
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

// migrateGitAccounts 无参数，仅初始化宿主账号表，返回单条幂等建表语句的执行错误。
// 启动时没有并发写入，无需额外事务。项目引用列已由旧库引导调用的项目 v1 迁移负责补齐。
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
	return err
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

// scanGitAccount 接收 r（账号查询行），返回解密后的账号、未找到或读取错误。
// 令牌解密失败时不能继续执行读取后覆盖，否则关闭凭据同步也可能清掉原令牌。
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
		plain, err := s.cipher.Decrypt(tokenEnc)
		if err != nil {
			return nil, errors.New("Git 账号凭据解密失败")
		}
		a.Token = plain
		a.HasToken = plain != ""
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

// CreateGitAccount 接收 in（账号输入），返回已保存账号及校验、加密、写入或出站错误。
// 主键由本机生成，账号与本机待办原子提交。账本失败只重放待办，不能重复创建账号。
func (s *Store) CreateGitAccount(in GitAccountInput) (*GitAccount, error) {
	norm, err := NormalizeGitAccountInput(in)
	if err != nil {
		return nil, err
	}
	tokenEnc, err := s.cipher.Encrypt(norm.Token)
	if err != nil {
		return nil, err
	}
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	if err = s.checkAccountKey("", norm.SSHKeyID); err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UTC()
	err = s.writeGitAccount(id, false, `
		INSERT INTO git_accounts (id, name, provider, base_url, username, token_enc, default_protocol, ssh_key_id, via_proxy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, norm.Name, norm.Provider, norm.BaseURL, norm.Username, tokenEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), now, now)
	if err != nil {
		return nil, err
	}
	return s.GetGitAccount(id)
}

// UpdateGitAccount 接收 id（账号标识）和 in（更新输入），返回更新后的账号或校验、写入、出站错误。
// 空令牌仅在显式清除时覆盖旧值。本机互斥覆盖读取旧凭据至提交待办，避免并发恢复覆盖令牌。
func (s *Store) UpdateGitAccount(id string, in GitAccountInput) (*GitAccount, error) {
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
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
	if err = s.checkAccountKey(cur.SSHKeyID, norm.SSHKeyID); err != nil {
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
	err = s.writeGitAccount(id, false, `
		UPDATE git_accounts
		SET name=?, provider=?, base_url=?, username=?, token_enc=?, default_protocol=?, ssh_key_id=?, via_proxy=?, updated_at=?
		WHERE id=?
	`, norm.Name, norm.Provider, norm.BaseURL, username, tokenEnc, norm.DefaultProtocol, norm.SSHKeyID, boolToInt(norm.ViaProxy), time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	return s.GetGitAccount(id)
}

// DeleteGitAccount 删除本机用户指定的账号（id 为稳定字符串），返回数据库、不存在或后续解绑错误。
// 账号删除和凭据无关的待办一起提交。通知在提交后发送，避免跨模块嵌套写事务。
func (s *Store) DeleteGitAccount(id string) error {
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	return s.writeGitAccount(id, true, "DELETE FROM git_accounts WHERE id=?", id)
}

// SyncUpsertGitAccount 接收 a（GitAccount，远端账号）和 includeSecrets（bool，是否接收凭据），返回读取、加密或保存错误。
// 禁用凭据时保留本机令牌，读取失败时拒绝覆盖。远端合入同时取消被取代的本机待办，不回写出站。
func (s *Store) SyncUpsertGitAccount(a GitAccount, includeSecrets bool) error {
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	cur, err := s.GetGitAccount(a.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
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
	return s.applyGitAccount(a.ID, false, `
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
}

// SyncDeleteGitAccount 接收 id（string，远端墓碑的账号标识），返回事务错误。未命中视作已删除。
// 偏好恢复没有项目写权限，不能把远端墓碑当作本机解绑命令。项目通过自己的同步记录收敛。
func (s *Store) SyncDeleteGitAccount(id string) error {
	s.gitChangeMu.Lock()
	defer s.gitChangeMu.Unlock()
	return s.applyGitAccount(id, true, "DELETE FROM git_accounts WHERE id=?", id)
}
