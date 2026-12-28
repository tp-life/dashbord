package apphost

import (
	"net/http"

	"dashbord/extension"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/apitokens"
)

// Scoped API tokens (dbt_…) reach only the routes listed here (plus the kernel's GET /api/token/self).
// Everything else — settings, token management, shell-like capabilities — stays behind the panel
// session. Inbound pushes are not listed: /api/inbound/ checks its token in its own handler.
// Matching, verification and extension CORS are the kernel's (github.com/tp-life/workbench/apitokens).
var scopedRoutes = []apitokens.ScopeRoute{
	// 收藏: items, excerpts / highlights, snapshots, files (browser extension).
	{Method: http.MethodPost, Path: `^/api/collect/items$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodPatch, Path: `^/api/collect/items/[^/]+$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodDelete, Path: `^/api/collect/items/[^/]+$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodPost, Path: `^/api/collect/items/[^/]+/snapshot$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodGet, Path: `^/api/collect/lookup$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodGet, Path: `^/api/collect/tags$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodPost, Path: `^/api/collect/blobs$`, Scope: store.ScopeCollectWrite},
	{Method: http.MethodGet, Path: `^/api/collect/extension\.zip$`, Scope: store.ScopeCollectWrite},

	// 阅读: subscribe to a feed found on a page.
	{Method: http.MethodPost, Path: `^/api/rss/feeds$`, Scope: store.ScopeRSSSubscribe},
	// Video study: send the page's video (with subtitles read on the page) to the workbench.
	{Method: http.MethodPost, Path: `^/api/rss/video/paste$`, Scope: store.ScopeRSSSubscribe},
	{Method: http.MethodGet, Path: `^/api/rss/articles/[^/]+/video/subtitles$`, Scope: store.ScopeRSSSubscribe},
	{Method: http.MethodPost, Path: `^/api/rss/articles/[^/]+/video/subtitles$`, Scope: store.ScopeRSSSubscribe},
	// 转写学习 by link (the handler refuses article / 收藏 IDs from tokens); 转写 itself is panel only.
	{Method: http.MethodPost, Path: `^/api/rss/media/study$`, Scope: store.ScopeRSSSubscribe},

	// 笔记: append to today's daily note, derive notes from collect items (never read notes).
	{Method: http.MethodGet, Path: `^/api/notes/daily/status$`, Scope: store.ScopeNotesAppend},
	{Method: http.MethodPost, Path: `^/api/notes/daily/append$`, Scope: store.ScopeNotesAppend},
	{Method: http.MethodPost, Path: `^/api/collect/items/[^/]+/to-note$`, Scope: store.ScopeNotesAppend},
	{Method: http.MethodPost, Path: `^/api/collect/synthesize-note$`, Scope: store.ScopeNotesAppend},

	// AI 伴读: ask about the open page (uses the panel's model). Summaries / translations of saved
	// items stay panel-only.
	{Method: http.MethodGet, Path: `^/api/collect/ai/status$`, Scope: store.ScopeAICompanion},
	{Method: http.MethodPost, Path: `^/api/collect/ai/chat$`, Scope: store.ScopeAICompanion},

	// 学习: candidate cards from a page.
	{Method: http.MethodGet, Path: `^/api/practice/decks$`, Scope: store.ScopePracticeWrite},
	{Method: http.MethodPost, Path: `^/api/practice/cards/generate$`, Scope: store.ScopePracticeWrite},
	{Method: http.MethodPost, Path: `^/api/practice/cards$`, Scope: store.ScopePracticeWrite},

	// 素材中心: import a collected image into the first writable source. Source / tag listings stay
	// behind the panel session (they carry storage endpoints and access keys).
	{Method: http.MethodPost, Path: `^/api/assets/from-collect/[^/]+$`, Scope: store.ScopeAssetsWrite},

	// 书架: send a book found in the browser (PDF tab / EPUB link). Shelf listings stay private.
	{Method: http.MethodPost, Path: `^/api/books/import-url$`, Scope: store.ScopeBooksWrite},
	{Method: http.MethodPost, Path: `^/api/books/import$`, Scope: store.ScopeBooksWrite},

	// MCP Server (/api/mcp): accepts any valid dbt_ token here; internal/mcp strictly enforces
	// mcp.enabled + mcp:read / mcp:write / mcp:<module>:read|write scopes per tool and resource.
	{Method: http.MethodPost, Path: `^/api/mcp$`, Scope: "*"},
	{Method: http.MethodGet, Path: `^/api/mcp$`, Scope: "*"},
	{Method: http.MethodDelete, Path: `^/api/mcp$`, Scope: "*"},
}

// tokenSelfInfo adds extension_version to /api/token/self, so the extension can tell its user a
// newer build is bundled with this panel.
func tokenSelfInfo(*apitokens.Token) map[string]any {
	return map[string]any{"extension_version": extension.Version()}
}
