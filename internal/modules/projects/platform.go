package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// ResolvedRemote describes the concrete remote Git platform, repository path, and credentials for a project.
type ResolvedRemote struct {
	Provider    string // github | gitlab | gitea | ""
	BaseURL     string // https://github.com | https://gitlab.example.com | ...
	RepoPath    string // owner/repo or group/sub/repo
	WebURL      string
	AccountID   string
	AccountName string
	Username    string
	Token       string
	ViaProxy    bool
	Authed      bool
}

func providerLabel(p string) string {
	switch p {
	case store.GitProviderGitHub:
		return "GitHub"
	case store.GitProviderGitLab:
		return "GitLab"
	case store.GitProviderGitea:
		return "Gitea"
	default:
		return ""
	}
}

// PlatformCapabilities is returned to the UI so Release / Collab / CI adapt gracefully per platform.
type PlatformCapabilities struct {
	Provider      string `json:"provider"`
	ProviderLabel string `json:"provider_label"`
	RepoPath      string `json:"repo_path"`
	WebURL        string `json:"web_url"`
	Authed        bool   `json:"authed"`
	AccountName   string `json:"account_name,omitempty"`
	Releases      bool   `json:"releases"`
	PullRequests  bool   `json:"pull_requests"`
	Issues        bool   `json:"issues"`
	CI            bool   `json:"ci"`
	CIDispatch    bool   `json:"ci_dispatch"`
	CIWorkflowGen bool   `json:"ci_workflow_gen"`
}

func (rr ResolvedRemote) Capabilities() PlatformCapabilities {
	hasRepo := rr.Provider != "" && rr.RepoPath != ""
	return PlatformCapabilities{
		Provider:      rr.Provider,
		ProviderLabel: providerLabel(rr.Provider),
		RepoPath:      rr.RepoPath,
		WebURL:        rr.WebURL,
		Authed:        rr.Authed,
		AccountName:   rr.AccountName,
		Releases:      hasRepo && rr.Authed,
		PullRequests:  hasRepo,
		Issues:        hasRepo,
		CI:            hasRepo,
		CIDispatch:    hasRepo && rr.Authed && (rr.Provider == store.GitProviderGitHub || rr.Provider == store.GitProviderGitLab),
		CIWorkflowGen: rr.Provider == store.GitProviderGitHub,
	}
}

func hostFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return strings.ToLower(u.Hostname())
	}
	h, _, _ := splitRemoteURL(raw)
	return strings.ToLower(strings.Split(h, ":")[0])
}

func cleanRepoPath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	p = strings.TrimSuffix(p, ".git")
	return strings.Trim(p, "/")
}

// resolveProjectRemote resolves which platform (GitHub / GitLab / Gitea) a project belongs to and its auth.
func (m *Module) resolveProjectRemote(ctx context.Context, p *store.Project) ResolvedRemote {
	var rr ResolvedRemote
	remoteHost, remotePath, _ := splitRemoteURL(p.RepoRemote)
	remoteHostLower := strings.ToLower(strings.Split(remoteHost, ":")[0])
	cleanPath := cleanRepoPath(remotePath)

	// 1. Explicit non-builtin git account bound on the project.
	if p.GitAccountID != "" && p.GitAccountID != BuiltinGitHubAccountID {
		if acct, err := m.st.GetGitAccount(p.GitAccountID); err == nil {
			rr.Provider = acct.Provider
			rr.BaseURL = strings.TrimRight(acct.BaseURL, "/")
			rr.AccountID = acct.ID
			rr.AccountName = acct.Name
			rr.Username = acct.Username
			rr.Token = acct.Token
			rr.ViaProxy = acct.ViaProxy
			rr.Authed = strings.TrimSpace(acct.Token) != ""
			rr.RepoPath = cleanPath
			if rr.RepoPath == "" && p.GithubRepo != "" {
				rr.RepoPath = cleanRepoPath(p.GithubRepo)
			}
			if rr.BaseURL != "" && rr.RepoPath != "" {
				rr.WebURL = rr.BaseURL + "/" + rr.RepoPath
			}
			return rr
		}
	}

	// 2. Match repo_remote host against configured Git accounts (GitLab / Gitea / custom GitHub).
	if remoteHostLower != "" && remoteHostLower != "github.com" {
		if accts, err := m.st.ListGitAccounts(); err == nil {
			for _, acct := range accts {
				if hostFromURL(acct.BaseURL) == remoteHostLower {
					rr.Provider = acct.Provider
					rr.BaseURL = strings.TrimRight(acct.BaseURL, "/")
					rr.AccountID = acct.ID
					rr.AccountName = acct.Name
					rr.Username = acct.Username
					rr.Token = acct.Token
					rr.ViaProxy = acct.ViaProxy
					rr.Authed = strings.TrimSpace(acct.Token) != ""
					rr.RepoPath = cleanPath
					if rr.BaseURL != "" && rr.RepoPath != "" {
						rr.WebURL = rr.BaseURL + "/" + rr.RepoPath
					}
					return rr
				}
			}
		}
	}

	// 3. GitHub (via p.GithubRepo or github.com remote).
	ghRepo := cleanRepoPath(p.GithubRepo)
	if ghRepo == "" && remoteHostLower == "github.com" && cleanPath != "" {
		ghRepo = ownerRepo(cleanPath)
	}
	if ghRepo != "" {
		rr.Provider = store.GitProviderGitHub
		rr.BaseURL = "https://github.com"
		rr.RepoPath = ghRepo
		rr.WebURL = "https://github.com/" + ghRepo
		rr.AccountID = BuiltinGitHubAccountID
		rr.AccountName = "GitHub"
		if tok, _, err := m.gh.auth.token(ctx); err == nil && tok != "" {
			rr.Token = tok
			rr.Authed = true
		}
		return rr
	}
	return rr
}

func (m *Module) platformAPIRequest(ctx context.Context, rr ResolvedRemote, method, fullURL string, body any) ([]byte, int, error) {
	hc, err := m.providerHTTPClient(ctx, rr.ViaProxy)
	if err != nil {
		return nil, 0, err
	}
	var reader io.Reader
	if body != nil {
		b, merr := json.Marshal(body)
		if merr != nil {
			return nil, 0, merr
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "dashbord")
	switch rr.Provider {
	case store.GitProviderGitHub:
		req.Header.Set("Accept", "application/vnd.github+json")
		if rr.Token != "" {
			req.Header.Set("Authorization", "Bearer "+rr.Token)
		}
	case store.GitProviderGitLab:
		req.Header.Set("Accept", "application/json")
		if rr.Token != "" {
			req.Header.Set("PRIVATE-TOKEN", rr.Token)
		}
	case store.GitProviderGitea:
		req.Header.Set("Accept", "application/json")
		if rr.Token != "" {
			req.Header.Set("Authorization", "token "+rr.Token)
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(data))
		var eobj struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal(data, &eobj) == nil {
			if eobj.Message != "" {
				msg = eobj.Message
			} else if eobj.Error != "" {
				msg = eobj.Error
			}
		}
		if len(msg) > 260 {
			msg = msg[:260] + "…"
		}
		return data, resp.StatusCode, fmt.Errorf("%s API 错误 (%d): %s", providerLabel(rr.Provider), resp.StatusCode, msg)
	}
	return data, resp.StatusCode, nil
}

func (m *Module) githubAPIBase(rr ResolvedRemote) string {
	if rr.AccountID == BuiltinGitHubAccountID && m.gh != nil && m.gh.base != "" {
		return strings.TrimRight(m.gh.base, "/")
	}
	if rr.BaseURL == "" || strings.EqualFold(rr.BaseURL, "https://github.com") {
		return "https://api.github.com"
	}
	return strings.TrimRight(rr.BaseURL, "/") + "/api/v3"
}

// ---------------------------------------------------------------- unified Release

func (m *Module) createPlatformRelease(ctx context.Context, rr ResolvedRemote, tag, notes string, draft, prerelease bool) (string, error) {
	if rr.Provider == "" || rr.RepoPath == "" {
		return "", errors.New("未识别到远程仓库平台")
	}
	if !rr.Authed {
		return "", fmt.Errorf("未配置 %s 访问凭据", providerLabel(rr.Provider))
	}
	switch rr.Provider {
	case store.GitProviderGitHub:
		if rr.AccountID == BuiltinGitHubAccountID && m.gh != nil {
			return m.gh.createRelease(ctx, rr.RepoPath, tag, notes, draft, prerelease)
		}
		u := fmt.Sprintf("%s/repos/%s/releases", m.githubAPIBase(rr), rr.RepoPath)
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodPost, u, map[string]any{
			"tag_name": tag, "name": tag, "body": notes, "draft": draft, "prerelease": prerelease,
		})
		if err != nil {
			return "", err
		}
		var out struct {
			HTMLURL string `json:"html_url"`
		}
		_ = json.Unmarshal(data, &out)
		return out.HTMLURL, nil

	case store.GitProviderGitLab:
		u := fmt.Sprintf("%s/api/v4/projects/%s/releases", rr.BaseURL, url.PathEscape(rr.RepoPath))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodPost, u, map[string]any{
			"tag_name": tag, "name": tag, "description": notes,
		})
		if err != nil {
			return "", err
		}
		var out struct {
			Links struct {
				Self string `json:"self"`
			} `json:"_links"`
		}
		_ = json.Unmarshal(data, &out)
		if out.Links.Self != "" {
			return out.Links.Self, nil
		}
		return rr.WebURL + "/-/releases/" + url.PathEscape(tag), nil

	case store.GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/releases", rr.BaseURL, rr.RepoPath)
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodPost, u, map[string]any{
			"tag_name": tag, "name": tag, "body": notes, "draft": draft, "prerelease": prerelease,
		})
		if err != nil {
			return "", err
		}
		var out struct {
			HTMLURL string `json:"html_url"`
		}
		_ = json.Unmarshal(data, &out)
		return out.HTMLURL, nil

	default:
		return "", fmt.Errorf("不支持的平台：%s", rr.Provider)
	}
}

// ---------------------------------------------------------------- unified Collab (PR/MR & Issues)

// RemotePR is a normalized Pull Request / Merge Request across GitHub, GitLab, and Gitea.
type RemotePR struct {
	Number       int       `json:"number"`
	Title        string    `json:"title"`
	State        string    `json:"state"` // open | closed | merged
	Draft        bool      `json:"draft,omitempty"`
	SourceBranch string    `json:"source_branch"`
	TargetBranch string    `json:"target_branch"`
	Author       string    `json:"author"`
	Comments     int       `json:"comments"`
	WebURL       string    `json:"web_url"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// RemoteIssue is a normalized Issue across GitHub, GitLab, and Gitea.
type RemoteIssue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	State     string    `json:"state"` // open | closed
	Labels    []string  `json:"labels"`
	Author    string    `json:"author"`
	Comments  int       `json:"comments"`
	WebURL    string    `json:"web_url"`
	UpdatedAt time.Time `json:"updated_at"`
	Imported  bool      `json:"imported,omitempty"`
}

func (m *Module) listPlatformPRs(ctx context.Context, rr ResolvedRemote, state string) ([]RemotePR, error) {
	if state == "" {
		state = "open"
	}
	switch rr.Provider {
	case store.GitProviderGitHub:
		u := fmt.Sprintf("%s/repos/%s/pulls?state=%s&per_page=30", m.githubAPIBase(rr), rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			Number    int                    `json:"number"`
			Title     string                 `json:"title"`
			State     string                 `json:"state"`
			Draft     bool                   `json:"draft"`
			HTMLURL   string                 `json:"html_url"`
			Comments  int                    `json:"comments"`
			MergedAt  *string                `json:"merged_at"`
			Head      struct{ Ref string }   `json:"head"`
			Base      struct{ Ref string }   `json:"base"`
			User      struct{ Login string } `json:"user"`
			UpdatedAt time.Time              `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemotePR, 0, len(raw))
		for _, r := range raw {
			st := r.State
			if r.MergedAt != nil && *r.MergedAt != "" {
				st = "merged"
			}
			out = append(out, RemotePR{
				Number: r.Number, Title: r.Title, State: st, Draft: r.Draft,
				SourceBranch: r.Head.Ref, TargetBranch: r.Base.Ref,
				Author: r.User.Login, Comments: r.Comments, WebURL: r.HTMLURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case store.GitProviderGitLab:
		glState := "opened"
		if state == "closed" {
			glState = "closed"
		} else if state == "all" {
			glState = "all"
		}
		u := fmt.Sprintf("%s/api/v4/projects/%s/merge_requests?state=%s&per_page=30", rr.BaseURL, url.PathEscape(rr.RepoPath), glState)
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			IID          int                       `json:"iid"`
			Title        string                    `json:"title"`
			State        string                    `json:"state"`
			Draft        bool                      `json:"draft"`
			SourceBranch string                    `json:"source_branch"`
			TargetBranch string                    `json:"target_branch"`
			Author       struct{ Username string } `json:"author"`
			UserNotes    int                       `json:"user_notes_count"`
			WebURL       string                    `json:"web_url"`
			UpdatedAt    time.Time                 `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemotePR, 0, len(raw))
		for _, r := range raw {
			st := r.State
			if st == "opened" {
				st = "open"
			}
			out = append(out, RemotePR{
				Number: r.IID, Title: r.Title, State: st, Draft: r.Draft,
				SourceBranch: r.SourceBranch, TargetBranch: r.TargetBranch,
				Author: r.Author.Username, Comments: r.UserNotes, WebURL: r.WebURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case store.GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/pulls?state=%s&limit=30", rr.BaseURL, rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			Number    int                    `json:"number"`
			Title     string                 `json:"title"`
			State     string                 `json:"state"`
			Draft     bool                   `json:"draft"`
			Merged    bool                   `json:"merged"`
			HTMLURL   string                 `json:"html_url"`
			Comments  int                    `json:"comments"`
			Head      struct{ Ref string }   `json:"head"`
			Base      struct{ Ref string }   `json:"base"`
			User      struct{ Login string } `json:"user"`
			UpdatedAt time.Time              `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemotePR, 0, len(raw))
		for _, r := range raw {
			st := r.State
			if r.Merged {
				st = "merged"
			}
			out = append(out, RemotePR{
				Number: r.Number, Title: r.Title, State: st, Draft: r.Draft,
				SourceBranch: r.Head.Ref, TargetBranch: r.Base.Ref,
				Author: r.User.Login, Comments: r.Comments, WebURL: r.HTMLURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil
	}
	return nil, errors.New("未识别到支持的远端平台")
}

func (m *Module) closePlatformPR(ctx context.Context, rr ResolvedRemote, num int) error {
	switch rr.Provider {
	case store.GitProviderGitHub:
		u := fmt.Sprintf("%s/repos/%s/pulls/%d", m.githubAPIBase(rr), rr.RepoPath, num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPatch, u, map[string]any{"state": "closed"})
		return err
	case store.GitProviderGitLab:
		u := fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d", rr.BaseURL, url.PathEscape(rr.RepoPath), num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPut, u, map[string]any{"state_event": "close"})
		return err
	case store.GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/pulls/%d", rr.BaseURL, rr.RepoPath, num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPatch, u, map[string]any{"state": "closed"})
		return err
	}
	return errors.New("未识别到支持的远端平台")
}

func (m *Module) listPlatformIssues(ctx context.Context, rr ResolvedRemote, state string) ([]RemoteIssue, error) {
	if state == "" {
		state = "open"
	}
	switch rr.Provider {
	case store.GitProviderGitHub:
		u := fmt.Sprintf("%s/repos/%s/issues?state=%s&per_page=30", m.githubAPIBase(rr), rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			Number      int                     `json:"number"`
			Title       string                  `json:"title"`
			Body        string                  `json:"body"`
			State       string                  `json:"state"`
			HTMLURL     string                  `json:"html_url"`
			Comments    int                     `json:"comments"`
			PullRequest json.RawMessage         `json:"pull_request"`
			User        struct{ Login string }  `json:"user"`
			Labels      []struct{ Name string } `json:"labels"`
			UpdatedAt   time.Time               `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemoteIssue, 0, len(raw))
		for _, r := range raw {
			if len(r.PullRequest) > 0 && string(r.PullRequest) != "null" {
				continue
			}
			labels := make([]string, 0, len(r.Labels))
			for _, l := range r.Labels {
				labels = append(labels, l.Name)
			}
			out = append(out, RemoteIssue{
				Number: r.Number, Title: r.Title, Body: r.Body, State: r.State,
				Labels: labels, Author: r.User.Login, Comments: r.Comments, WebURL: r.HTMLURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case store.GitProviderGitLab:
		glState := "opened"
		if state == "closed" {
			glState = "closed"
		} else if state == "all" {
			glState = "all"
		}
		u := fmt.Sprintf("%s/api/v4/projects/%s/issues?state=%s&per_page=30", rr.BaseURL, url.PathEscape(rr.RepoPath), glState)
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			IID         int                       `json:"iid"`
			Title       string                    `json:"title"`
			Description string                    `json:"description"`
			State       string                    `json:"state"`
			Labels      []string                  `json:"labels"`
			Author      struct{ Username string } `json:"author"`
			UserNotes   int                       `json:"user_notes_count"`
			WebURL      string                    `json:"web_url"`
			UpdatedAt   time.Time                 `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemoteIssue, 0, len(raw))
		for _, r := range raw {
			st := r.State
			if st == "opened" {
				st = "open"
			}
			labels := r.Labels
			if labels == nil {
				labels = []string{}
			}
			out = append(out, RemoteIssue{
				Number: r.IID, Title: r.Title, Body: r.Description, State: st,
				Labels: labels, Author: r.Author.Username, Comments: r.UserNotes, WebURL: r.WebURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case store.GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/issues?type=issues&state=%s&limit=30", rr.BaseURL, rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			Number    int                     `json:"number"`
			Title     string                  `json:"title"`
			Body      string                  `json:"body"`
			State     string                  `json:"state"`
			HTMLURL   string                  `json:"html_url"`
			Comments  int                     `json:"comments"`
			User      struct{ Login string }  `json:"user"`
			Labels    []struct{ Name string } `json:"labels"`
			UpdatedAt time.Time               `json:"updated_at"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make([]RemoteIssue, 0, len(raw))
		for _, r := range raw {
			labels := make([]string, 0, len(r.Labels))
			for _, l := range r.Labels {
				labels = append(labels, l.Name)
			}
			out = append(out, RemoteIssue{
				Number: r.Number, Title: r.Title, Body: r.Body, State: r.State,
				Labels: labels, Author: r.User.Login, Comments: r.Comments, WebURL: r.HTMLURL, UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil
	}
	return nil, errors.New("未识别到支持的远端平台")
}

func (m *Module) closePlatformIssue(ctx context.Context, rr ResolvedRemote, num int) error {
	switch rr.Provider {
	case store.GitProviderGitHub:
		u := fmt.Sprintf("%s/repos/%s/issues/%d", m.githubAPIBase(rr), rr.RepoPath, num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPatch, u, map[string]any{"state": "closed"})
		return err
	case store.GitProviderGitLab:
		u := fmt.Sprintf("%s/api/v4/projects/%s/issues/%d", rr.BaseURL, url.PathEscape(rr.RepoPath), num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPut, u, map[string]any{"state_event": "close"})
		return err
	case store.GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/issues/%d", rr.BaseURL, rr.RepoPath, num)
		_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPatch, u, map[string]any{"state": "closed"})
		return err
	}
	return errors.New("未识别到支持的远端平台")
}

// ---------------------------------------------------------------- GitLab & Gitea CI adapters

func normalizeGitLabStatus(s string) (status, conclusion string) {
	switch strings.ToLower(s) {
	case "success":
		return "completed", "success"
	case "failed":
		return "completed", "failure"
	case "canceled", "cancelled":
		return "completed", "cancelled"
	case "skipped", "manual":
		return "completed", "skipped"
	case "running":
		return "in_progress", ""
	default:
		return "queued", ""
	}
}

func (m *Module) gitlabRuns(ctx context.Context, rr ResolvedRemote, branch string, page int) ([]WorkflowRun, error) {
	if page <= 0 {
		page = 1
	}
	q := url.Values{"per_page": {"20"}, "page": {strconv.Itoa(page)}}
	if branch != "" {
		q.Set("ref", branch)
	}
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines?%s", rr.BaseURL, url.PathEscape(rr.RepoPath), q.Encode())
	data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID        int64     `json:"id"`
		IID       int       `json:"iid"`
		Status    string    `json:"status"`
		Ref       string    `json:"ref"`
		SHA       string    `json:"sha"`
		Source    string    `json:"source"`
		WebURL    string    `json:"web_url"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]WorkflowRun, 0, len(raw))
	for _, r := range raw {
		st, conc := normalizeGitLabStatus(r.Status)
		num := r.IID
		if num == 0 {
			num = int(r.ID)
		}
		out = append(out, WorkflowRun{
			ID:           r.ID,
			Name:         "GitLab Pipeline",
			DisplayTitle: fmt.Sprintf("Pipeline #%d · %s", num, r.Ref),
			RunNumber:    num,
			Event:        r.Source,
			Status:       st,
			Conclusion:   conc,
			HeadBranch:   r.Ref,
			HeadSHA:      r.SHA,
			HTMLURL:      r.WebURL,
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
		})
	}
	return out, nil
}

func (m *Module) gitlabJobs(ctx context.Context, rr ResolvedRemote, pipelineID int64) ([]Job, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines/%d/jobs?per_page=100", rr.BaseURL, url.PathEscape(rr.RepoPath), pipelineID)
	data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		Stage      string     `json:"stage"`
		Status     string     `json:"status"`
		WebURL     string     `json:"web_url"`
		StartedAt  *time.Time `json:"started_at"`
		FinishedAt *time.Time `json:"finished_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(raw))
	for _, r := range raw {
		st, conc := normalizeGitLabStatus(r.Status)
		name := r.Name
		if r.Stage != "" {
			name = r.Stage + " / " + r.Name
		}
		out = append(out, Job{
			ID:          r.ID,
			Name:        name,
			Status:      st,
			Conclusion:  conc,
			StartedAt:   r.StartedAt,
			CompletedAt: r.FinishedAt,
			HTMLURL:     r.WebURL,
		})
	}
	return out, nil
}

func (m *Module) gitlabJobLog(ctx context.Context, rr ResolvedRemote, jobID int64) (string, bool, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/jobs/%d/trace", rr.BaseURL, url.PathEscape(rr.RepoPath), jobID)
	data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
	if err != nil {
		return "", false, err
	}
	const maxLogBytes = 2 << 20
	if len(data) > maxLogBytes {
		return string(data[len(data)-maxLogBytes:]), true, nil
	}
	return string(data), false, nil
}

func (m *Module) gitlabPipelineAction(ctx context.Context, rr ResolvedRemote, pipelineID int64, action string) error {
	ep := "retry"
	if action == "cancel" {
		ep = "cancel"
	}
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines/%d/%s", rr.BaseURL, url.PathEscape(rr.RepoPath), pipelineID, ep)
	_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPost, u, nil)
	return err
}

func (m *Module) gitlabTriggerPipeline(ctx context.Context, rr ResolvedRemote, ref string) error {
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipeline", rr.BaseURL, url.PathEscape(rr.RepoPath))
	_, _, err := m.platformAPIRequest(ctx, rr, http.MethodPost, u, map[string]any{"ref": ref})
	return err
}

func (m *Module) giteaRuns(ctx context.Context, rr ResolvedRemote) ([]WorkflowRun, bool, string, error) {
	u := fmt.Sprintf("%s/api/v1/repos/%s/actions/runs?limit=20", rr.BaseURL, rr.RepoPath)
	data, code, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
	if err != nil {
		if code == http.StatusNotFound || code == http.StatusMethodNotAllowed || code == http.StatusNotImplemented {
			return []WorkflowRun{}, true, "该 Gitea / Forgejo 实例未启用 Actions API，可前往远端仓库查看提交状态。", nil
		}
		return nil, false, "", err
	}
	var payload struct {
		WorkflowRuns []struct {
			ID           int64     `json:"id"`
			Name         string    `json:"name"`
			DisplayTitle string    `json:"display_title"`
			RunNumber    int       `json:"run_number"`
			Event        string    `json:"event"`
			Status       string    `json:"status"`
			Conclusion   string    `json:"conclusion"`
			HeadBranch   string    `json:"head_branch"`
			HeadSHA      string    `json:"head_sha"`
			HTMLURL      string    `json:"html_url"`
			CreatedAt    time.Time `json:"created_at"`
			UpdatedAt    time.Time `json:"updated_at"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return []WorkflowRun{}, true, "该 Gitea 实例的 Actions 响应格式暂不兼容。", nil
	}
	out := make([]WorkflowRun, 0, len(payload.WorkflowRuns))
	for _, r := range payload.WorkflowRuns {
		st, conc := r.Status, r.Conclusion
		if conc == "" && (st == "success" || st == "failure" || st == "cancelled" || st == "skipped") {
			conc = st
			st = "completed"
		}
		out = append(out, WorkflowRun{
			ID:           r.ID,
			Name:         r.Name,
			DisplayTitle: r.DisplayTitle,
			RunNumber:    r.RunNumber,
			Event:        r.Event,
			Status:       st,
			Conclusion:   conc,
			HeadBranch:   r.HeadBranch,
			HeadSHA:      r.HeadSHA,
			HTMLURL:      r.HTMLURL,
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
		})
	}
	return out, false, "", nil
}

func localGitLabWorkflow(dir string) []LocalWorkflow {
	if dir == "" {
		return []LocalWorkflow{}
	}
	p := filepath.Join(dir, ".gitlab-ci.yml")
	if _, err := os.Stat(p); err != nil {
		return []LocalWorkflow{}
	}
	return []LocalWorkflow{{
		Name:         "GitLab CI",
		File:         ".gitlab-ci.yml",
		Path:         ".gitlab-ci.yml",
		Triggers:     []string{"push"},
		Dispatchable: true,
		Jobs:         []string{},
	}}
}

// ---------------------------------------------------------------- HTTP endpoints

func (m *Module) mountPlatform(r chi.Router) {
	r.Get("/projects-hub/{id}/remote/capabilities", m.handleRemoteCapabilities)
	r.Get("/projects-hub/{id}/collab/prs", m.handleCollabPRs)
	r.Post("/projects-hub/{id}/collab/prs/{number}/checkout", m.handleCollabCheckoutPR)
	r.Post("/projects-hub/{id}/collab/prs/{number}/close", m.handleCollabClosePR)
	r.Get("/projects-hub/{id}/collab/issues", m.handleCollabIssues)
	r.Post("/projects-hub/{id}/collab/issues/{number}/close", m.handleCollabCloseIssue)
	r.Post("/projects-hub/{id}/collab/issues/{number}/import-task", m.handleCollabImportIssue)
}

func (m *Module) handleRemoteCapabilities(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir)
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	writeJSON(w, http.StatusOK, rr.Capabilities())
}

func (m *Module) handleCollabPRs(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == "" || rr.RepoPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("该项目未关联 GitHub / GitLab / Gitea 远程仓库"))
		return
	}
	prs, err := m.listPlatformPRs(r.Context(), rr, r.URL.Query().Get("state"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": rr.Provider, "provider_label": providerLabel(rr.Provider), "prs": prs})
}

func (m *Module) handleCollabCheckoutPR(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 PR/MR 编号"))
		return
	}
	var in struct {
		AutoStash bool `json:"auto_stash"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&in)

	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == "" {
		writeErr(w, http.StatusBadRequest, errors.New("未识别到远端平台"))
		return
	}
	release, ok := m.acquireProjectOp(w, p, "checkout-pr")
	if !ok {
		return
	}
	defer release()

	stashed := false
	if in.AutoStash {
		if st, serr := gitStatus(r.Context(), dir); serr == nil && st.Dirty() {
			if _, serr = runGit(r.Context(), dir, "stash", "push", "-u", "-m", fmt.Sprintf("dashbord auto-stash before checkout #%d", num)); serr != nil {
				gitHTTPErr(w, serr)
				return
			}
			stashed = true
		}
	}

	remoteName := "origin"
	if info, ierr := gitRepoInfo(r.Context(), dir); ierr == nil && info.RemoteName != "" {
		remoteName = info.RemoteName
	}
	localBranch := fmt.Sprintf("pr-%d", num)
	refSpec := fmt.Sprintf("pull/%d/head:%s", num, localBranch)
	if rr.Provider == store.GitProviderGitLab {
		localBranch = fmt.Sprintf("mr-%d", num)
		refSpec = fmt.Sprintf("merge-requests/%d/head:%s", num, localBranch)
	}

	var execCfg *gitExecConfig
	if p.GitAccountID != "" {
		execCfg, _ = m.prepareGitExec(r.Context(), p.RepoRemote, p.GitAccountID, "", rr.ViaProxy)
		if execCfg != nil {
			defer execCfg.cleanup()
		}
	}
	// Fetch the PR/MR ref (update existing local PR branch with +refspec) and switch to it.
	if _, fetchErr := runGitWithExec(r.Context(), dir, execCfg, "fetch", remoteName, "+"+refSpec); fetchErr != nil {
		gitHTTPErr(w, fetchErr)
		return
	}
	if _, err := runGit(r.Context(), dir, "switch", localBranch); err != nil {
		gitHTTPErr(w, err)
		return
	}
	st, _ := m.refreshStatusResponse(r.Context(), p, dir)
	m.changed(fmt.Sprintf("已检出 #%d 到分支 %s", num, localBranch))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": localBranch, "stashed": stashed, "status": st, "project": p})
}

func (m *Module) handleCollabClosePR(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 PR/MR 编号"))
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if !rr.Authed {
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("未配置 %s 访问凭据", providerLabel(rr.Provider)))
		return
	}
	if err := m.closePlatformPR(r.Context(), rr, num); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleCollabIssues(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if rr.Provider == "" || rr.RepoPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("该项目未关联 GitHub / GitLab / Gitea 远程仓库"))
		return
	}
	issues, err := m.listPlatformIssues(r.Context(), rr, r.URL.Query().Get("state"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	// Mark issues already imported into local plan tasks (matched by web_url).
	if tasks, terr := m.st.ListTasks(store.TaskFilter{ProjectID: p.ID}); terr == nil {
		for i := range issues {
			if issues[i].WebURL == "" {
				continue
			}
			for _, t := range tasks {
				if strings.Contains(t.Description, issues[i].WebURL) {
					issues[i].Imported = true
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": rr.Provider, "provider_label": providerLabel(rr.Provider), "issues": issues})
}

func (m *Module) handleCollabCloseIssue(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 Issue 编号"))
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	if !rr.Authed {
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("未配置 %s 访问凭据", providerLabel(rr.Provider)))
		return
	}
	if err := m.closePlatformIssue(r.Context(), rr, num); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleCollabImportIssue(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("无效的 Issue 编号"))
		return
	}
	var in struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		WebURL string `json:"web_url"`
	}
	if !decode(w, r, &in) {
		return
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		writeErr(w, http.StatusBadRequest, errors.New("Issue 标题不能为空"))
		return
	}
	// Avoid duplicate import by web_url.
	if in.WebURL != "" {
		if existing, terr := m.st.ListTasks(store.TaskFilter{ProjectID: p.ID}); terr == nil {
			for _, t := range existing {
				if strings.Contains(t.Description, in.WebURL) {
					writeJSON(w, http.StatusOK, map[string]any{"task": t, "existed": true})
					return
				}
			}
		}
	}
	var desc strings.Builder
	if in.WebURL != "" {
		fmt.Fprintf(&desc, "来源 Issue #%d：%s\n", num, in.WebURL)
	}
	if body := strings.TrimSpace(in.Body); body != "" {
		if desc.Len() > 0 {
			desc.WriteString("\n")
		}
		desc.WriteString(truncUTF8(body, 2000))
	}
	created, err := m.st.CreateTask(store.Task{
		ProjectID:     p.ID,
		Title:         title,
		Description:   desc.String(),
		Status:        store.TaskTodo,
		AllDay:        true,
		RemindMinutes: store.NoReminder,
	})
	if err != nil {
		storeErr(w, err)
		return
	}
	m.changed(fmt.Sprintf("从远端 Issue #%d 导入了任务 #%d", num, created.Number))
	writeJSON(w, http.StatusOK, map[string]any{"task": created, "existed": false})
}

func runGitWithExec(ctx context.Context, dir string, execCfg *gitExecConfig, args ...string) (string, error) {
	if execCfg == nil {
		out, err := runGit(ctx, dir, args...)
		return strings.TrimSpace(string(out)), err
	}
	fullArgs := append([]string{}, execCfg.globalFlags...)
	fullArgs = append(fullArgs, "-C", dir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	if len(execCfg.env) > 0 {
		cmd.Env = execCfg.env
	} else {
		cmd.Env = gitEnv()
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	for _, sec := range execCfg.secrets {
		if sec != "" {
			text = strings.ReplaceAll(text, sec, "***")
		}
	}
	if err != nil {
		return text, &gitError{args: args, stderr: text, err: err}
	}
	return text, nil
}
