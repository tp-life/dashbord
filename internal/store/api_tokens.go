package store

// API tokens (接入令牌) let external programs — inbound pushes today, the browser extension later —
// call a narrow slice of the API without the panel password. Each token carries scopes such as
// "inbound:<push feed slug>" or "inbound:*"; only a SHA-256 hash is stored, the plaintext is shown once.
//
// Sync: explicitly excluded (AGENTS.md 1.1 #3). Tokens are machine-bound credentials: every device
// issues its own, so a token leaked from one machine never opens another and revocation is local.

import (
	"regexp"
	"sync"

	"github.com/tp-life/workbench/apitokens"

	modrss "dashbord/modules/rss"
)

// APITokenPrefix starts every token so it is recognisable in configs and secret scanners.
const APITokenPrefix = "dbt_"

// The api_tokens CREATE text stays here: the flagship schema fingerprint covers it. The kernel
// apitokens.Service reads and writes the same columns.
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
	// ScopeMCPRead: read-only access to curated MCP tools and resources (/api/mcp).
	ScopeMCPRead = "mcp:read"
	// ScopeMCPWrite: controlled additive/state-change MCP write tools (no delete/privileged).
	ScopeMCPWrite = "mcp:write"
)

var validMCPSubScopeRe = regexp.MustCompile(`^[a-z0-9_-]{2,24}:(read|write)$`)

// ValidMCPSubScope validates per-module MCP scopes such as "notes:read" or "schedule:write".
func ValidMCPSubScope(sub string) bool { return validMCPSubScopeRe.MatchString(sub) }

// ExtensionScopes are the scopes the browser extension may hold.
var ExtensionScopes = []string{ScopeCollectWrite, ScopeRSSSubscribe, ScopeAICompanion, ScopeNotesAppend, ScopePracticeWrite, ScopeAssetsWrite, ScopeBooksWrite}

// flagshipScopes are the grantable scopes ("inbound:*" also accepts "inbound:<push feed slug>").
func flagshipScopes() []apitokens.ScopeSpec {
	ext := func(id, title string) apitokens.ScopeSpec {
		return apitokens.ScopeSpec{ID: id, Title: title, ExtensionDefault: true}
	}
	return []apitokens.ScopeSpec{
		{ID: "inbound:*", Title: "推送源（全部）", Valid: modrss.ValidPushSlug},
		{ID: ScopeMCPRead, Title: "MCP 全局只读"},
		{ID: ScopeMCPWrite, Title: "MCP 全局受控写"},
		{ID: "mcp:*", Title: "MCP 按模块作用域", Valid: ValidMCPSubScope},
		ext(ScopeCollectWrite, "收藏"),
		ext(ScopeRSSSubscribe, "订阅与视频学习"),
		ext(ScopeAICompanion, "AI 伴读"),
		ext(ScopeNotesAppend, "追加到今日笔记"),
		ext(ScopePracticeWrite, "学习卡片"),
		ext(ScopeAssetsWrite, "导入素材"),
		ext(ScopeBooksWrite, "发送到书架"),
	}
}

var tokensMu sync.Mutex

// Tokens returns the kernel token service over this database (prefix dbt_, flagship scopes).
func (s *Store) Tokens() *apitokens.Service {
	tokensMu.Lock()
	defer tokensMu.Unlock()
	if s.tokens == nil {
		t := apitokens.New(s.db)
		t.Prefix = APITokenPrefix
		t.AddScopes(flagshipScopes()...)
		s.tokens = t
	}
	return s.tokens
}
