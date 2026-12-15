package core

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"dashbord/extension"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// Scoped API tokens (dbt_…) reach only the routes listed here. Everything else — settings, token
// management, shell-like capabilities — stays behind the panel session. Inbound pushes are not
// listed: /api/inbound/ checks its token in its own handler.
type scopedRoute struct {
	method string
	path   *regexp.Regexp
	scope  string
}

var scopedRoutes = []scopedRoute{
	{http.MethodGet, regexp.MustCompile(`^/api/token/self$`), "*"},

	// 收藏: items, excerpts / highlights, snapshots, files (browser extension).
	{http.MethodPost, regexp.MustCompile(`^/api/collect/items$`), store.ScopeCollectWrite},
	{http.MethodPatch, regexp.MustCompile(`^/api/collect/items/[^/]+$`), store.ScopeCollectWrite},
	{http.MethodDelete, regexp.MustCompile(`^/api/collect/items/[^/]+$`), store.ScopeCollectWrite},
	{http.MethodPost, regexp.MustCompile(`^/api/collect/items/[^/]+/snapshot$`), store.ScopeCollectWrite},
	{http.MethodGet, regexp.MustCompile(`^/api/collect/lookup$`), store.ScopeCollectWrite},
	{http.MethodGet, regexp.MustCompile(`^/api/collect/tags$`), store.ScopeCollectWrite},
	{http.MethodPost, regexp.MustCompile(`^/api/collect/blobs$`), store.ScopeCollectWrite},

	// 阅读: subscribe to a feed found on a page.
	{http.MethodPost, regexp.MustCompile(`^/api/rss/feeds$`), store.ScopeRSSSubscribe},
	// Video study: send the page's video (with subtitles read on the page) to the workbench.
	{http.MethodPost, regexp.MustCompile(`^/api/rss/video/paste$`), store.ScopeRSSSubscribe},
	{http.MethodGet, regexp.MustCompile(`^/api/rss/articles/[^/]+/video/subtitles$`), store.ScopeRSSSubscribe},
	{http.MethodPost, regexp.MustCompile(`^/api/rss/articles/[^/]+/video/subtitles$`), store.ScopeRSSSubscribe},
	// 转写学习 by link (the handler refuses article / 收藏 IDs from tokens); 转写 itself is panel only.
	{http.MethodPost, regexp.MustCompile(`^/api/rss/media/study$`), store.ScopeRSSSubscribe},

	// 笔记: append to today's daily note, derive notes from collect items (never read notes).
	{http.MethodGet, regexp.MustCompile(`^/api/notes/daily/status$`), store.ScopeNotesAppend},
	{http.MethodPost, regexp.MustCompile(`^/api/notes/daily/append$`), store.ScopeNotesAppend},
	{http.MethodPost, regexp.MustCompile(`^/api/collect/items/[^/]+/to-note$`), store.ScopeNotesAppend},
	{http.MethodPost, regexp.MustCompile(`^/api/collect/synthesize-note$`), store.ScopeNotesAppend},

	// AI 伴读: ask about the open page (uses the panel's model). Summaries / translations of saved
	// items stay panel-only.
	{http.MethodGet, regexp.MustCompile(`^/api/collect/ai/status$`), store.ScopeAICompanion},
	{http.MethodPost, regexp.MustCompile(`^/api/collect/ai/chat$`), store.ScopeAICompanion},

	// 学习: candidate cards from a page.
	{http.MethodGet, regexp.MustCompile(`^/api/practice/decks$`), store.ScopePracticeWrite},
	{http.MethodPost, regexp.MustCompile(`^/api/practice/cards/generate$`), store.ScopePracticeWrite},
	{http.MethodPost, regexp.MustCompile(`^/api/practice/cards$`), store.ScopePracticeWrite},

	// 素材中心: import a collected image into the first writable source. Source / tag listings stay
	// behind the panel session (they carry storage endpoints and access keys).
	{http.MethodPost, regexp.MustCompile(`^/api/assets/from-collect/[^/]+$`), store.ScopeAssetsWrite},

	// 书架: send a book found in the browser (PDF tab / EPUB link). Shelf listings stay private.
	{http.MethodPost, regexp.MustCompile(`^/api/books/import-url$`), store.ScopeBooksWrite},
	{http.MethodPost, regexp.MustCompile(`^/api/books/import$`), store.ScopeBooksWrite},
}

func scopeForRoute(method, path string) string {
	for _, rt := range scopedRoutes {
		if rt.method == method && rt.path.MatchString(path) {
			return rt.scope
		}
	}
	return ""
}

// apiTokenFromRequest returns a dbt_ bearer token ("" when the request uses something else).
func apiTokenFromRequest(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		if tok := strings.TrimSpace(h[7:]); strings.HasPrefix(tok, store.APITokenPrefix) {
			return tok
		}
	}
	return ""
}

// isExtensionOrigin reports whether origin is a browser extension page / service worker.
func isExtensionOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "chrome-extension", "moz-extension", "safari-web-extension":
		return u.Host != ""
	}
	return false
}

type apiTokenCtxKey struct{}

// authorizeAPIToken validates a scoped token for this request. It writes the error response and
// returns nil when the request must stop.
func (s *Server) authorizeAPIToken(w http.ResponseWriter, r *http.Request, tok string) *http.Request {
	scope := scopeForRoute(r.Method, r.URL.Path)
	if scope == "" {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("接入令牌不能访问这个接口"))
		return nil
	}
	if scope == "*" {
		scope = "" // any valid token
	}
	t, err := s.Store.VerifyAPIToken(tok, scope)
	switch {
	case errors.Is(err, store.ErrTokenScope):
		httpx.WriteErr(w, http.StatusForbidden, errors.New("令牌没有这个操作的权限"))
		return nil
	case err != nil:
		httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{"error": "接入令牌无效或已撤销", "token_invalid": true})
		return nil
	}
	return r.WithContext(httpx.MarkViaToken(context.WithValue(r.Context(), apiTokenCtxKey{}, t)))
}

// handleTokenSelf lets a token holder (the browser extension's settings page) check its token.
func (s *Server) handleTokenSelf(w http.ResponseWriter, r *http.Request) {
	t, _ := r.Context().Value(apiTokenCtxKey{}).(*store.APIToken)
	if t == nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("这个接口只接受接入令牌"))
		return
	}
	// extension_version lets the extension tell its user a newer build is bundled with this panel.
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"name": t.Name, "scopes": t.Scopes, "extension_version": extension.Version()})
}
