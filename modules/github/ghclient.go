package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAPI     = "https://api.github.com"
	TokenTTL       = 5 * time.Minute
	DefaultTimeout = 20 * time.Second
	APIVersion     = "2022-11-28"
	SourceGH       = "gh"
	SourcePAT      = "token"
)

var ErrNoAuth = errors.New("没有可用的 GitHub 凭据：请在终端执行 gh auth login，或在设置中填写 Personal Access Token")

type APIError struct {
	Status  int
	Message string
	Source  string
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		srcLabel := ""
		switch e.Source {
		case SourceGH:
			srcLabel = "（当前使用 gh CLI，请执行 gh auth login 或在设置中填写 Token）"
		case SourcePAT:
			srcLabel = "（当前使用 Personal Access Token）"
		}
		if e.Message != "" && !strings.EqualFold(e.Message, "Bad credentials") {
			return fmt.Sprintf("GitHub 凭据无效或已过期%s：%s", srcLabel, e.Message)
		}
		return "GitHub 凭据无效或已过期" + srcLabel
	case http.StatusForbidden:
		if strings.Contains(strings.ToLower(e.Message), "rate limit") {
			return "GitHub API 调用次数已达上限，请稍后再试"
		}
		return "没有权限：" + e.Message
	case http.StatusNotFound:
		return "找不到仓库或资源"
	}
	return fmt.Sprintf("GitHub API %d：%s", e.Status, e.Message)
}

// TokenSettingsProvider reads the saved PAT token & preference from the host store.
type TokenSettingsProvider interface {
	GetGitHubTokenSettings() (GitHubTokenSettings, error)
}

const ghMissTTL = 30 * time.Second

// Auth resolves a GitHub token from settings PAT or `gh auth token` CLI with 5-minute caching.
type Auth struct {
	settings TokenSettingsProvider
	GHToken  func(ctx context.Context) (string, error)
	Fixed    string

	mu       sync.Mutex
	cached   string
	cachedAt time.Time
	ghMissAt time.Time // negative cache so missing/logged-out gh CLI is not spawned repeatedly
	badGH    string    // gh CLI token rejected with 401; skipped while a saved PAT exists
}

func NewAuth(settings TokenSettingsProvider) *Auth {
	return &Auth{settings: settings, GHToken: defaultGHAuthToken}
}

func defaultGHAuthToken(ctx context.Context) (string, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", err
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(tctx, "gh", "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (a *Auth) Token(ctx context.Context) (string, string, error) {
	if a.Fixed != "" {
		return a.Fixed, SourcePAT, nil
	}
	var cfg GitHubTokenSettings
	if a.settings != nil {
		var err error
		cfg, err = a.settings.GetGitHubTokenSettings()
		if err != nil {
			return "", "", err
		}
	}
	pat := strings.TrimSpace(cfg.Token)
	if cfg.PreferToken && pat != "" {
		return pat, SourcePAT, nil
	}
	a.mu.Lock()
	if a.cached != "" && time.Since(a.cachedAt) < TokenTTL && (a.cached != a.badGH || pat == "") {
		t := a.cached
		a.mu.Unlock()
		return t, SourceGH, nil
	}
	bad := a.badGH
	skipGH := !a.ghMissAt.IsZero() && time.Since(a.ghMissAt) < ghMissTTL
	a.mu.Unlock()
	if a.GHToken != nil && !skipGH {
		if t, err := a.GHToken(ctx); err == nil && t != "" {
			if t == bad && pat != "" {
				return pat, SourcePAT, nil
			}
			a.mu.Lock()
			if t != a.badGH {
				a.badGH = ""
			}
			a.cached, a.cachedAt = t, time.Now()
			a.ghMissAt = time.Time{}
			a.mu.Unlock()
			return t, SourceGH, nil
		}
		if ctx.Err() == nil {
			a.mu.Lock()
			a.ghMissAt = time.Now()
			a.mu.Unlock()
		}
	}
	if pat != "" {
		return pat, SourcePAT, nil
	}
	return "", "", ErrNoAuth
}

func (a *Auth) Forget() {
	a.mu.Lock()
	a.cached = ""
	a.cachedAt = time.Time{}
	a.ghMissAt = time.Time{}
	a.mu.Unlock()
}

func (a *Auth) markGHUnauthorized(tok string) {
	a.mu.Lock()
	a.cached = ""
	a.cachedAt = time.Time{}
	if tok != "" {
		a.badGH = tok
	}
	a.mu.Unlock()
}

func (a *Auth) fallbackPAT(failedTok string) (string, bool) {
	if a.Fixed != "" || a.settings == nil {
		return "", false
	}
	cfg, err := a.settings.GetGitHubTokenSettings()
	if err != nil {
		return "", false
	}
	pat := strings.TrimSpace(cfg.Token)
	if pat == "" || pat == failedTok {
		return "", false
	}
	return pat, true
}

// ResponseMeta captures conditional-polling & rate-limit headers from GitHub REST responses.
type ResponseMeta struct {
	Status       int
	NotModified  bool
	LastModified string
	ETag         string
	PollInterval int // X-Poll-Interval in seconds (0 if absent)
}

type Client struct {
	Auth *Auth
	Base string
	HTTP *http.Client
}

func NewClient(auth *Auth) *Client {
	return &Client{
		Auth: auth,
		Base: DefaultAPI,
		HTTP: &http.Client{Timeout: DefaultTimeout},
	}
}

// DoJSON executes a GitHub REST API call with optional conditional headers (If-Modified-Since / If-None-Match).
func (c *Client) DoJSON(ctx context.Context, method, path string, body any, headers map[string]string, out any) (ResponseMeta, error) {
	tok, src, err := c.Auth.Token(ctx)
	if err != nil {
		return ResponseMeta{}, err
	}
	var rawBody []byte
	if body != nil {
		rawBody, _ = json.Marshal(body)
	}
	fullURL := strings.TrimRight(c.Base, "/") + path
	for attempt := 0; attempt < 2; attempt++ {
		var rdr io.Reader
		if rawBody != nil {
			rdr = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
		if err != nil {
			return ResponseMeta{}, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", APIVersion)
		req.Header.Set("User-Agent", "dashbord-ghkit/1.0")
		if rawBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			if v != "" {
				req.Header.Set(k, v)
			}
		}

		resp, err := c.HTTP.Do(req)
		if err != nil {
			return ResponseMeta{}, err
		}
		meta := ResponseMeta{
			Status:       resp.StatusCode,
			NotModified:  resp.StatusCode == http.StatusNotModified,
			LastModified: resp.Header.Get("Last-Modified"),
			ETag:         resp.Header.Get("ETag"),
		}
		if pi := resp.Header.Get("X-Poll-Interval"); pi != "" {
			meta.PollInterval, _ = strconv.Atoi(pi)
		}
		if resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusResetContent {
			_ = resp.Body.Close()
			return meta, nil
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			if resp.StatusCode == http.StatusUnauthorized && src == SourceGH {
				c.Auth.markGHUnauthorized(tok)
				if attempt == 0 {
					if pat, ok := c.Auth.fallbackPAT(tok); ok {
						tok, src = pat, SourcePAT
						continue
					}
				}
			}
			var eDoc struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(raw, &eDoc)
			return meta, &APIError{Status: resp.StatusCode, Message: eDoc.Message, Source: src}
		}
		if out != nil && len(raw) > 0 {
			if err := json.Unmarshal(raw, out); err != nil {
				return meta, err
			}
		}
		return meta, nil
	}
	return ResponseMeta{}, ErrNoAuth
}

// GraphQL runs a GitHub GraphQL query and decodes "data" into out. GitHub can answer with data and
// errors at once (e.g. one organization requires SSO): then out is filled and partial carries the
// message, while err is reserved for answers without data.
func (c *Client) GraphQL(ctx context.Context, query string, vars map[string]any, out any) (partial string, err error) {
	var doc struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	body := map[string]any{"query": query}
	if len(vars) > 0 {
		body["variables"] = vars
	}
	if _, err := c.DoJSON(ctx, http.MethodPost, "/graphql", body, nil, &doc); err != nil {
		return "", err
	}
	if len(doc.Errors) > 0 {
		partial = doc.Errors[0].Message
	}
	if len(doc.Data) == 0 || string(doc.Data) == "null" {
		if partial == "" {
			partial = "空响应"
		}
		return "", fmt.Errorf("GitHub GraphQL：%s", partial)
	}
	return partial, json.Unmarshal(doc.Data, out)
}
