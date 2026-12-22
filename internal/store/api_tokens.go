package store

// API tokens (接入令牌) let external programs — inbound pushes today, the browser extension later —
// call a narrow slice of the API without the panel password. Each token carries scopes such as
// "inbound:<push feed slug>" or "inbound:*"; only a SHA-256 hash is stored, the plaintext is shown once.
//
// Sync: explicitly excluded (AGENTS.md 1.1 #3). Tokens are machine-bound credentials: every device
// issues its own, so a token leaked from one machine never opens another and revocation is local.

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	modrss "github.com/tp-life/dashbord/modules/rss"
)

// APITokenPrefix starts every token so it is recognisable in configs and secret scanners.
const APITokenPrefix = "dbt_"

// APIToken is a stored token (never the plaintext).
type APIToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"` // first characters, to tell tokens apart
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func (s *Store) migrateAPITokens() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS api_tokens (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	hint TEXT NOT NULL DEFAULT '',
	token_hash TEXT NOT NULL UNIQUE,
	scopes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	last_used_at DATETIME
);`)
	return err
}

// Token scopes besides inbound:<slug> / inbound:*.
const (
	// ScopeCollectWrite: save to 收藏, look up / edit saved items, read tags (browser extension).
	ScopeCollectWrite = "collect:write"
	// ScopeRSSSubscribe: subscribe to a feed found on a page (browser extension).
	ScopeRSSSubscribe = "rss:subscribe"
	// ScopeAICompanion: page / selection / image AI chat from the browser extension's side panel.
	ScopeAICompanion = "ai:companion"
	// ScopeNotesAppend: append to today's daily note and derive notes from collect items. It never
	// grants reading or listing existing notes.
	ScopeNotesAppend = "notes:append"
	// ScopePracticeWrite: list decks, generate candidate cards and add cards.
	ScopePracticeWrite = "practice:write"
	// ScopeAssetsWrite: list asset sources / tags / collections and import a collected file.
	ScopeAssetsWrite = "assets:write"
	// ScopeBooksWrite: send an EPUB / PDF (by URL or upload) to the 书架 in 阅读. It never grants
	// reading the shelf, annotations or book files.
	ScopeBooksWrite = "books:write"
)

// ExtensionScopes are the scopes the browser extension may hold.
var ExtensionScopes = []string{ScopeCollectWrite, ScopeRSSSubscribe, ScopeAICompanion, ScopeNotesAppend, ScopePracticeWrite, ScopeAssetsWrite, ScopeBooksWrite}

// ValidAPITokenScope reports whether scope is one the server understands.
func ValidAPITokenScope(scope string) bool {
	switch scope {
	case "inbound:*", ScopeCollectWrite, ScopeRSSSubscribe, ScopeAICompanion, ScopeNotesAppend, ScopePracticeWrite, ScopeAssetsWrite, ScopeBooksWrite:
		return true
	}
	if slug, ok := strings.CutPrefix(scope, "inbound:"); ok {
		return modrss.ValidPushSlug(slug)
	}
	return false
}

func hashAPIToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

func normalizeScopes(scopes []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if sc == "" || seen[sc] {
			continue
		}
		if !ValidAPITokenScope(sc) {
			return nil, fmt.Errorf("未知的权限范围 %q", sc)
		}
		seen[sc] = true
		out = append(out, sc)
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要一个权限范围")
	}
	sort.Strings(out)
	return out, nil
}

// CreateAPIToken issues a token and returns it with its plaintext (shown to the user once).
func (s *Store) CreateAPIToken(name string, scopes []string) (*APIToken, string, error) {
	scopes, err := normalizeScopes(scopes)
	if err != nil {
		return nil, "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, "", err
	}
	plain := APITokenPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf))
	t := APIToken{
		ID:        uuid.NewString(),
		Name:      clipRunes(name, 80),
		Hint:      plain[:len(APITokenPrefix)+4],
		Scopes:    scopes,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	if t.Name == "" {
		t.Name = "未命名令牌"
	}
	if _, err := s.db.Exec(`INSERT INTO api_tokens (id, name, hint, token_hash, scopes, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, t.Hint, hashAPIToken(plain), strings.Join(scopes, " "), t.CreatedAt); err != nil {
		return nil, "", err
	}
	return &t, plain, nil
}

func scanAPIToken(r rowScanner) (APIToken, error) {
	var t APIToken
	var scopes string
	var used sql.NullTime
	if err := r.Scan(&t.ID, &t.Name, &t.Hint, &scopes, &t.CreatedAt, &used); err != nil {
		return t, err
	}
	t.Scopes = strings.Fields(scopes)
	if used.Valid {
		v := used.Time.UTC()
		t.LastUsedAt = &v
	}
	return t, nil
}

// ListAPITokens returns every token, newest first.
func (s *Store) ListAPITokens() ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT id, name, hint, scopes, created_at, last_used_at FROM api_tokens ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteAPIToken revokes a token.
func (s *Store) DeleteAPIToken(id string) error {
	res, err := s.db.Exec(`DELETE FROM api_tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrTokenScope is returned for a valid token that lacks the required scope.
var ErrTokenScope = errors.New("令牌没有这个操作的权限")

// VerifyAPIToken checks plain against the stored hashes and that it grants scope ("inbound:<slug>"
// is also granted by "inbound:*"); an empty scope only checks the token. It returns ErrNotFound for
// unknown tokens.
func (s *Store) VerifyAPIToken(plain, scope string) (*APIToken, error) {
	plain = strings.TrimSpace(plain)
	if !strings.HasPrefix(plain, APITokenPrefix) {
		return nil, ErrNotFound
	}
	// Looking up by the SHA-256 of a 192-bit random token leaks nothing useful through timing.
	t, err := scanAPIToken(s.db.QueryRow(`SELECT id, name, hint, scopes, created_at, last_used_at FROM api_tokens WHERE token_hash=?`, hashAPIToken(plain)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if scope != "" && !tokenGrants(t.Scopes, scope) {
		return nil, ErrTokenScope
	}
	now := time.Now().UTC().Truncate(time.Second)
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_, _ = s.db.Exec(`UPDATE api_tokens SET last_used_at=? WHERE id=?`, now, t.ID)
		t.LastUsedAt = &now
	}
	return &t, nil
}

func tokenGrants(have []string, want string) bool {
	for _, sc := range have {
		if sc == want {
			return true
		}
		if strings.HasSuffix(sc, ":*") && strings.HasPrefix(want, strings.TrimSuffix(sc, "*")) {
			return true
		}
	}
	return false
}
