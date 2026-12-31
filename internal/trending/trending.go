// Package trending is the flagship GitHub Trending home widget (block "github-trending"): a cached,
// coalesced scraper of github.com/trending served at GET /api/workspace/github-trending.
// Sync: excluded — the feed is a regenerable in-memory cache with no user data.
package trending

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
	"golang.org/x/net/html"

	"dashbord/internal/httpx"
)

// BlockID is the home block this module contributes (must match web/src/workbench/HomeModule.tsx).
const BlockID = "github-trending"

// Module serves the GitHub Trending feed (kind "system", no own feature switch).
type Module struct {
	// Optional overrides for GitHub Trending fetching (proxy fallback and test injection).
	TrendingURL    string
	TrendingClient *http.Client
	ProxyResolver  func(ctx context.Context) (string, error)
	trending       trendingFetcher
}

// New creates the module.
func New() *Module { return &Module{} }

func (w *Module) ID() string { return "trending" }

// Register implements host.Registrar: GitHub Trending is fetched through the host proxy routing.
func (w *Module) Register(h host.Context) error {
	w.ProxyResolver = h.ProxyResolver()
	return nil
}
func (w *Module) Close() error { return nil }

func (w *Module) Manifest() module.Manifest {
	return module.Manifest{ID: w.ID(), Title: "GitHub Trending", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

// HomeBlocks keeps the block's historical priority/span so saved and default layouts are unchanged.
// FeatureID "-" opts out of feature gating (the block is always available).
func (w *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{{ID: BlockID, Title: "GitHub Trending", Priority: 80, DefaultSpan: 6, FeatureID: "-"}}
}

func (w *Module) Mount(r chi.Router) {
	r.Get("/workspace/github-trending", w.handleGitHubTrending)
}

func (w *Module) handleGitHubTrending(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := w.Trending(r.Context(), q.Get("since"), q.Get("language"), q.Get("fresh") == "1")
	if err != nil {
		var bad errInvalidTrendingQuery
		if errors.As(err, &bad) {
			httpx.WriteJSON(rw, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		httpx.WriteJSON(rw, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(rw, http.StatusOK, resp)
}

const (
	defaultTrendingURL = "https://github.com/trending"
	trendingTimeout    = 8 * time.Second
	trendingCacheTTL   = 20 * time.Minute
	maxTrendingBytes   = 4 << 20
	trendingUserAgent  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// TrendingRepo represents one repository on GitHub Trending.
type TrendingRepo struct {
	Author        string `json:"author"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	URL           string `json:"url"`
	Description   string `json:"description"`
	Language      string `json:"language,omitempty"`
	LanguageColor string `json:"language_color,omitempty"`
	Stars         int    `json:"stars"`
	Forks         int    `json:"forks"`
	PeriodStars   int    `json:"period_stars"`
}

// TrendingResponse is GET /api/workspace/github-trending.
type TrendingResponse struct {
	Since     string         `json:"since"`
	Language  string         `json:"language,omitempty"`
	Items     []TrendingRepo `json:"items"`
	FetchedAt time.Time      `json:"fetched_at"`
	Stale     bool           `json:"stale,omitempty"`
	Warning   string         `json:"warning,omitempty"`
}

type trendingEntry struct {
	items     []TrendingRepo
	fetchedAt time.Time
}

type trendingFetcher struct {
	mu       sync.Mutex
	inflight map[string]*trendingCall
	cache    map[string]trendingEntry
}

type trendingCall struct {
	done chan struct{}
	resp *TrendingResponse
	err  error
}

func validSince(s string) bool {
	return s == "daily" || s == "weekly" || s == "monthly"
}

var validLangSlug = regexp.MustCompile(`^[a-zA-Z0-9+#._-]{1,40}$`)

func normalizeLanguage(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if strings.Contains(s, "..") || !validLangSlug.MatchString(s) {
		return "", errors.New("无效的编程语言筛选参数")
	}
	return strings.ToLower(s), nil
}

// Trending returns GitHub Trending repositories for the requested period ("daily", "weekly", "monthly").
func (w *Module) Trending(ctx context.Context, since, language string, fresh bool) (*TrendingResponse, error) {
	if since == "" {
		since = "daily"
	}
	if !validSince(since) {
		return nil, errInvalidTrendingQuery("无效的时间范围，仅支持 daily、weekly、monthly")
	}
	lang, err := normalizeLanguage(language)
	if err != nil {
		return nil, errInvalidTrendingQuery(err.Error())
	}
	key := since + "|" + lang

	w.trending.mu.Lock()
	if w.trending.cache == nil {
		w.trending.cache = map[string]trendingEntry{}
	}
	if w.trending.inflight == nil {
		w.trending.inflight = map[string]*trendingCall{}
	}
	if !fresh {
		if ent, ok := w.trending.cache[key]; ok {
			if time.Since(ent.fetchedAt) < trendingCacheTTL {
				w.trending.mu.Unlock()
				return &TrendingResponse{
					Since:     since,
					Language:  lang,
					Items:     ent.items,
					FetchedAt: ent.fetchedAt,
				}, nil
			}
			// Stale-while-revalidate: serve cached items immediately and refresh in background
			// so Home loads never block on external GitHub scraping.
			if len(ent.items) > 0 {
				if _, busy := w.trending.inflight[key]; !busy {
					call := &trendingCall{done: make(chan struct{})}
					w.trending.inflight[key] = call
					go w.runTrendingCall(key, since, lang, ent, true, call)
				}
				w.trending.mu.Unlock()
				return &TrendingResponse{
					Since:     since,
					Language:  lang,
					Items:     ent.items,
					FetchedAt: ent.fetchedAt,
				}, nil
			}
		}
	}
	if call, ok := w.trending.inflight[key]; ok {
		w.trending.mu.Unlock()
		select {
		case <-call.done:
			return call.resp, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &trendingCall{done: make(chan struct{})}
	w.trending.inflight[key] = call
	stale, hasStale := w.trending.cache[key]
	w.trending.mu.Unlock()

	go w.runTrendingCall(key, since, lang, stale, hasStale, call)

	select {
	case <-call.done:
		return call.resp, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *Module) runTrendingCall(key, since, lang string, stale trendingEntry, hasStale bool, call *trendingCall) {
	defer func() {
		w.trending.mu.Lock()
		delete(w.trending.inflight, key)
		w.trending.mu.Unlock()
		close(call.done)
	}()

	fctx, cancel := context.WithTimeout(context.Background(), trendingTimeout*2+2*time.Second)
	defer cancel()

	items, fetchErr := w.fetchTrending(fctx, since, lang)
	if fetchErr != nil {
		if hasStale && len(stale.items) > 0 {
			call.resp = &TrendingResponse{
				Since:     since,
				Language:  lang,
				Items:     stale.items,
				FetchedAt: stale.fetchedAt,
				Stale:     true,
				Warning:   simplifyTrendingErr(fetchErr),
			}
			return
		}
		call.err = fmt.Errorf("获取 GitHub Trending 失败：%s", simplifyTrendingErr(fetchErr))
		return
	}

	now := time.Now()
	w.trending.mu.Lock()
	w.trending.cache[key] = trendingEntry{items: items, fetchedAt: now}
	w.trending.mu.Unlock()

	call.resp = &TrendingResponse{
		Since:     since,
		Language:  lang,
		Items:     items,
		FetchedAt: now,
	}
}

type errInvalidTrendingQuery string

func (e errInvalidTrendingQuery) Error() string { return string(e) }

func (w *Module) fetchTrending(ctx context.Context, since, lang string) ([]TrendingRepo, error) {
	base := strings.TrimRight(w.TrendingURL, "/")
	if base == "" {
		base = defaultTrendingURL
	}
	target := base
	if lang != "" {
		target += "/" + url.PathEscape(lang)
	}
	target += "?since=" + url.QueryEscape(since)

	client := w.TrendingClient
	if client == nil {
		client = &http.Client{
			Timeout:   trendingTimeout,
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
		}
	}

	body, err := doTrendingGet(ctx, client, target)
	if err != nil && w.TrendingClient == nil && w.ProxyResolver != nil {
		if addr, perr := w.ProxyResolver(ctx); perr == nil && addr != "" {
			if pu, uerr := url.Parse("http://" + addr); uerr == nil {
				pclient := &http.Client{
					Timeout:   trendingTimeout,
					Transport: &http.Transport{Proxy: http.ProxyURL(pu)},
				}
				if pbody, gerr := doTrendingGet(ctx, pclient, target); gerr == nil {
					body, err = pbody, nil
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return parseTrendingHTML(bytes.NewReader(body))
}

func doTrendingGet(ctx context.Context, c *http.Client, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", trendingUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errors.New("请求过于频繁（HTTP 429），请稍后再试")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("GitHub 返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTrendingBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxTrendingBytes {
		return nil, errors.New("响应页面过大")
	}
	return raw, nil
}

func simplifyTrendingErr(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Client.Timeout") || strings.Contains(msg, "deadline exceeded"):
		return "连接 GitHub 超时"
	case strings.Contains(msg, "no such host"):
		return "无法解析 github.com 域名"
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "connection reset"):
		return "连接 GitHub 被重置或拒绝"
	case strings.Contains(msg, "TLS handshake timeout"):
		return "TLS 握手超时，请检查网络或代理"
	}
	return msg
}

// ---------- HTML parser ----------

var (
	bgColorRe      = regexp.MustCompile(`background-color\s*:\s*([^;"]+)`)
	periodStarsRe  = regexp.MustCompile(`([\d,]+)\s+stars?\s+(?:today|this week|this month)`)
	reservedOwners = map[string]bool{
		"sponsors": true, "login": true, "signup": true, "orgs": true,
		"trending": true, "topics": true, "collections": true, "events": true,
		"features": true, "enterprise": true, "pricing": true, "about": true,
		"settings": true, "notifications": true, "marketplace": true, "explore": true,
	}
)

// parseTrendingHTML extracts trending repositories from a github.com/trending HTML document.
// ParseTrendingHTML parses GitHub's /trending HTML page into TrendingRepo entries.
// Shared with the hot radar module so both use the same parser.
func ParseTrendingHTML(r io.Reader) ([]TrendingRepo, error) {
	return parseTrendingHTML(r)
}

func parseTrendingHTML(r io.Reader) ([]TrendingRepo, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, fmt.Errorf("解析页面失败: %w", err)
	}
	out := []TrendingRepo{}
	seen := map[string]bool{}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "article" {
			if repo, ok := parseArticleNode(n); ok && !seen[repo.FullName] {
				seen[repo.FullName] = true
				out = append(out, repo)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out, nil
}

func parseArticleNode(art *html.Node) (TrendingRepo, bool) {
	var repo TrendingRepo

	// 1. Repository owner/name from heading link (<h2><a href="/owner/repo">).
	h2 := findElement(art, func(n *html.Node) bool {
		return n.Data == "h2" || n.Data == "h1" || n.Data == "h3"
	})
	if h2 == nil {
		return repo, false
	}
	link := findElement(h2, func(n *html.Node) bool {
		return n.Data == "a" && attrVal(n, "href") != ""
	})
	if link == nil {
		return repo, false
	}
	author, name, ok := parseRepoHref(attrVal(link, "href"))
	if !ok {
		return repo, false
	}
	repo.Author = author
	repo.Name = name
	repo.FullName = author + "/" + name
	repo.URL = "https://github.com/" + repo.FullName

	// 2. Description (<p>).
	if p := findElement(art, func(n *html.Node) bool { return n.Data == "p" }); p != nil {
		repo.Description = collapseSpace(nodeText(p))
	}

	// 3. Language & color.
	if langNode := findElement(art, func(n *html.Node) bool {
		return attrVal(n, "itemprop") == "programmingLanguage"
	}); langNode != nil {
		repo.Language = collapseSpace(nodeText(langNode))
	}
	if colorNode := findElement(art, func(n *html.Node) bool {
		return hasClass(n, "repo-language-color")
	}); colorNode != nil {
		if m := bgColorRe.FindStringSubmatch(attrVal(colorNode, "style")); len(m) == 2 {
			repo.LanguageColor = strings.TrimSpace(m[1])
		}
	}

	// 4. Stars, forks & period stars.
	prefix := "/" + strings.ToLower(repo.FullName) + "/"
	var scanMeta func(n *html.Node)
	scanMeta = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				href := strings.ToLower(strings.TrimSpace(attrVal(n, "href")))
				if i := strings.IndexAny(href, "?#"); i >= 0 {
					href = href[:i]
				}
				switch {
				case href == prefix+"stargazers" || strings.HasSuffix(href, "/stargazers"):
					if v := parseCount(nodeText(n)); v > 0 || repo.Stars == 0 {
						repo.Stars = v
					}
				case href == prefix+"forks" || strings.HasSuffix(href, "/forks"):
					if v := parseCount(nodeText(n)); v > 0 || repo.Forks == 0 {
						repo.Forks = v
					}
				}
			case "span":
				txt := strings.ToLower(collapseSpace(nodeText(n)))
				if m := periodStarsRe.FindStringSubmatch(txt); len(m) == 2 {
					repo.PeriodStars = parseCount(m[1])
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			scanMeta(c)
		}
	}
	scanMeta(art)

	return repo, true
}

func parseRepoHref(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil {
		if u.Host != "" && !strings.EqualFold(u.Host, "github.com") {
			return "", "", false
		}
		raw = u.Path
	}
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if reservedOwners[strings.ToLower(parts[0])] {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func parseCount(s string) int {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(lower, "k"):
		mult = 1000
		lower = strings.TrimSuffix(lower, "k")
	case strings.HasSuffix(lower, "m"):
		mult = 1_000_000
		lower = strings.TrimSuffix(lower, "m")
	}
	if mult > 1 {
		f, err := strconv.ParseFloat(strings.TrimSpace(lower), 64)
		if err != nil {
			return 0
		}
		return int(f * mult)
	}
	n, err := strconv.Atoi(lower)
	if err != nil {
		return 0
	}
	return n
}

func findElement(root *html.Node, pred func(*html.Node) bool) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n != root && n.Type == html.ElementNode && pred(n) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, cls string) bool {
	for _, f := range strings.Fields(attrVal(n, "class")) {
		if f == cls {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
