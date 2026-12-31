// 项目协作平台的接口适配和仓库身份解析。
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

	"dashbord/modules/projects/domain/repository"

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
	TokenSource string // gh | token | ""
	ViaProxy    bool
	Authed      bool
}

// collabConnectionCurrent 接收 ctx（context.Context）、p（*Project，请求开始时的项目）和 rr（ResolvedRemote，原连接）。
// 返回绑定是否一致。读取失败视为失效。项目和账号可独立更新，逐次重读，不在网络访问期间持有数据库事务或锁。
func (m *Module) collabConnectionCurrent(ctx context.Context, p *Project, rr ResolvedRemote) bool {
	current, err := m.st.GetProject(p.ID)
	return err == nil && current.UpdatedAt.Equal(p.UpdatedAt) && current.Archived == p.Archived &&
		current.LocalDir == p.LocalDir && current.RepoRemote == p.RepoRemote && current.GitAccountID == p.GitAccountID &&
		m.resolveProjectRemote(ctx, current) == rr && ctx.Err() == nil
}

func providerLabel(p string) string {
	switch p {
	case GitProviderGitHub:
		return "GitHub"
	case GitProviderGitLab:
		return "GitLab"
	case GitProviderGitea:
		return "Gitea"
	default:
		return ""
	}
}

// PlatformCapabilities 声明平台适配器提供的入口，账号实际权限和请求状态需要另行核对。
type PlatformCapabilities struct {
	ReviewChecks     bool     `json:"review_checks,omitempty"`
	ReviewProtection bool     `json:"review_protection,omitempty"`
	ReviewSource     string   `json:"review_source,omitempty"`
	ReviewCreate     bool     `json:"review_create,omitempty"`
	ReviewDraft      bool     `json:"review_draft,omitempty"`
	ReviewActions    []string `json:"review_actions,omitempty"`
	Provider         string   `json:"provider"`
	ProviderLabel    string   `json:"provider_label"`
	RepoPath         string   `json:"repo_path"`
	WebURL           string   `json:"web_url"`
	Authed           bool     `json:"authed"`
	AccountName      string   `json:"account_name,omitempty"`
	Releases         bool     `json:"releases"`
	PullRequests     bool     `json:"pull_requests"`
	Issues           bool     `json:"issues"`
	CI               bool     `json:"ci"`
	CIDispatch       bool     `json:"ci_dispatch"`
	CIWorkflowGen    bool     `json:"ci_workflow_gen"`
}

// Capabilities 依据 rr（平台配置）返回可用适配器入口，无额外参数或错误。实际写权限仍由平台逐次裁决。
func (rr ResolvedRemote) Capabilities() PlatformCapabilities {
	hasRepo := rr.Provider != "" && rr.RepoPath != ""
	var actions []string
	if hasRepo && rr.Authed {
		switch rr.Provider {
		case GitProviderGitHub, GitProviderGitLab, GitProviderGitea:
			actions = []string{"comment", "inline", "approve", "merge", "close"}
		}
	}
	return PlatformCapabilities{
		ReviewActions: actions,
		ReviewChecks:  len(actions) > 0, ReviewProtection: len(actions) > 0,
		ReviewCreate:  len(actions) > 0,
		ReviewDraft:   len(actions) > 0 && supportsReviewDraft(rr.Provider),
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
		CIDispatch:    hasRepo && rr.Authed && (rr.Provider == GitProviderGitHub || rr.Provider == GitProviderGitLab),
		CIWorkflowGen: rr.Provider == GitProviderGitHub,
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
	p = strings.TrimSpace(p)
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.Trim(p, "/")
	if len(p) > 4 && strings.EqualFold(p[len(p)-4:], ".git") {
		p = p[:len(p)-4]
	}
	return strings.Trim(p, "/")
}

func isGitHubHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "github.com", "www.github.com", "ssh.github.com", "api.github.com":
		return true
	}
	return false
}

func normalizeGitHubRepoPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if r := githubRepoFromURL(raw); r != "" {
		return r
	}
	return ownerRepo(cleanRepoPath(raw))
}

func (m *Module) matchGitHubAccount(repoPath string) *GitAccount {
	accts, err := m.st.ListGitAccounts()
	if err != nil || len(accts) == 0 {
		return nil
	}
	owner, _, _ := strings.Cut(repoPath, "/")
	var fallback *GitAccount
	for i := range accts {
		a := &accts[i]
		if a.Provider != GitProviderGitHub || strings.TrimSpace(a.Token) == "" {
			continue
		}
		if githubAPIBase(a.BaseURL) != githubAPI {
			continue
		}
		if owner != "" && a.Username != "" && strings.EqualFold(a.Username, owner) {
			return a
		}
		if fallback == nil {
			fallback = a
		}
	}
	return fallback
}

// resolveProjectRemote 接收请求上下文和项目指针，返回平台及授权信息。
// 显式账号不存在、无权访问或已删除时返回空结果，避免改用其他身份访问同一仓库。
func (m *Module) resolveProjectRemote(ctx context.Context, p *Project) ResolvedRemote {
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
			rr.Token = strings.TrimSpace(acct.Token)
			rr.ViaProxy = acct.ViaProxy
			rr.Authed = rr.Token != ""
			if rr.Authed {
				rr.TokenSource = tokenSourcePAT
			}
			rr.RepoPath = cleanPath
			if rr.RepoPath == "" && p.GithubRepo != "" {
				if acct.Provider == GitProviderGitHub {
					rr.RepoPath = normalizeGitHubRepoPath(p.GithubRepo)
				} else {
					rr.RepoPath = cleanRepoPath(p.GithubRepo)
				}
			}
			if acct.Provider == GitProviderGitHub {
				if norm := normalizeGitHubRepoPath(rr.RepoPath); norm != "" {
					rr.RepoPath = norm
				}
			}
			if rr.BaseURL != "" && rr.RepoPath != "" {
				rr.WebURL = rr.BaseURL + "/" + rr.RepoPath
			}
			return rr
		}
		// 偏好和项目可以独立同步，先到达的账号墓碑不能使悬空引用退化成自动匹配的账号。
		return ResolvedRemote{}
	}

	// 2. Match repo_remote host against configured Git accounts (GitLab / Gitea / GitHub Enterprise).
	if remoteHostLower != "" && !isGitHubHost(remoteHostLower) {
		if accts, err := m.st.ListGitAccounts(); err == nil {
			for _, acct := range accts {
				if hostFromURL(acct.BaseURL) == remoteHostLower {
					rr.Provider = acct.Provider
					rr.BaseURL = strings.TrimRight(acct.BaseURL, "/")
					rr.AccountID = acct.ID
					rr.AccountName = acct.Name
					rr.Username = acct.Username
					rr.Token = strings.TrimSpace(acct.Token)
					rr.ViaProxy = acct.ViaProxy
					rr.Authed = rr.Token != ""
					if rr.Authed {
						rr.TokenSource = tokenSourcePAT
					}
					rr.RepoPath = cleanPath
					if rr.BaseURL != "" && rr.RepoPath != "" {
						rr.WebURL = rr.BaseURL + "/" + rr.RepoPath
					}
					return rr
				}
			}
		}
	}

	// 3. GitHub (via p.GithubRepo or github.com / www.github.com / ssh.github.com remote).
	ghRepo := normalizeGitHubRepoPath(p.GithubRepo)
	if ghRepo == "" && isGitHubHost(remoteHostLower) && cleanPath != "" {
		ghRepo = ownerRepo(cleanPath)
	}
	if ghRepo != "" {
		rr.Provider = GitProviderGitHub
		rr.BaseURL = "https://github.com"
		rr.RepoPath = ghRepo
		rr.WebURL = "https://github.com/" + ghRepo
		rr.AccountID = BuiltinGitHubAccountID
		rr.AccountName = "GitHub"
		if tok, src, err := m.gh.auth.token(ctx); err == nil && tok != "" {
			rr.Token = tok
			rr.TokenSource = src
			rr.Authed = true
		} else if p.GitAccountID != BuiltinGitHubAccountID {
			// Fall back to a configured github.com account in git_accounts when builtin credentials are not set.
			if acct := m.matchGitHubAccount(ghRepo); acct != nil {
				rr.BaseURL = strings.TrimRight(acct.BaseURL, "/")
				rr.AccountID = acct.ID
				rr.AccountName = acct.Name
				rr.Username = acct.Username
				rr.Token = strings.TrimSpace(acct.Token)
				rr.TokenSource = tokenSourcePAT
				rr.ViaProxy = acct.ViaProxy
				rr.Authed = rr.Token != ""
			}
		}
		return rr
	}
	return rr
}

func hasGitHubScope(rawScopes, want string) bool {
	for _, s := range strings.Split(rawScopes, ",") {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

func formatPlatformAPIError(rr ResolvedRemote, status int, hdr http.Header, msg string) error {
	if rr.Provider != GitProviderGitHub {
		return fmt.Errorf("%s API 错误 (%d): %s", providerLabel(rr.Provider), status, msg)
	}
	switch status {
	case http.StatusUnauthorized:
		srcLabel := ""
		switch rr.TokenSource {
		case tokenSourceGH:
			srcLabel = "（当前使用 gh CLI，请执行 gh auth login 或在设置中填写 Token）"
		case tokenSourcePAT:
			srcLabel = "（当前使用 Personal Access Token）"
		}
		if msg != "" && !strings.EqualFold(msg, "Bad credentials") {
			return fmt.Errorf("GitHub 凭据无效或已过期%s：%s", srcLabel, msg)
		}
		return errors.New("GitHub 凭据无效或已过期" + srcLabel)
	case http.StatusForbidden:
		if strings.Contains(strings.ToLower(msg), "rate limit") {
			return errors.New("GitHub API 调用次数已达上限，请稍后再试")
		}
		if strings.HasPrefix(rr.Token, "github_pat_") || strings.Contains(strings.ToLower(msg), "resource not accessible") {
			return fmt.Errorf("GitHub 权限不足（403）：当前 Fine-grained Token 缺少访问 %s 所需权限（需开启 Pull requests / Issues 权限，或改用勾选 repo 的 Classic Token）：%s", rr.RepoPath, msg)
		}
		return fmt.Errorf("GitHub 权限不足（403）：%s", msg)
	case http.StatusNotFound:
		repo := rr.RepoPath
		if repo == "" {
			repo = "(未知仓库)"
		}
		if !rr.Authed || strings.TrimSpace(rr.Token) == "" {
			return fmt.Errorf("找不到 GitHub 仓库 %s 或无权访问（404）：当前未配置有效 GitHub 凭据，私有仓库请在「Git 平台账号」中配置 Token", repo)
		}
		if strings.HasPrefix(rr.Token, "github_pat_") {
			return fmt.Errorf("找不到 GitHub 仓库 %s 或当前 Fine-grained Token 无权访问（404）：请确认该仓库已在 Token 的 Repository access 授权范围内，并勾选 Pull requests 与 Issues 权限", repo)
		}
		if vals, ok := hdr["X-Oauth-Scopes"]; ok {
			rawScopes := strings.TrimSpace(strings.Join(vals, ","))
			if !hasGitHubScope(rawScopes, "repo") {
				scopeDesc := rawScopes
				if scopeDesc == "" {
					scopeDesc = "无"
				}
				return fmt.Errorf("找不到 GitHub 仓库 %s 或当前 Token 权限不足（404）：私有仓库需要 Classic Token 勾选 repo 权限（当前 scopes：%s）", repo, scopeDesc)
			}
		}
		return fmt.Errorf("找不到 GitHub 仓库 %s 或当前凭据无权访问（404）：请确认仓库地址正确、Token 所属账号有访问权限（组织仓库需完成 SSO 授权）", repo)
	}
	return fmt.Errorf("GitHub API 错误 (%d): %s", status, msg)
}

// platformAPIRequest 用 ctx（context.Context）和 rr（ResolvedRemote）调用 method、fullURL（string）与 body（any）指定的接口。
// 返回响应字节、状态码和传输或平台错误。一般查询保留原有凭据回退策略。
func (m *Module) platformAPIRequest(ctx context.Context, rr ResolvedRemote, method, fullURL string, body any) ([]byte, int, error) {
	return m.platformRequest(ctx, rr, method, fullURL, body, false)
}

// platformRequest 接受 ctx（context.Context）、rr（ResolvedRemote）、method、fullURL（string）、body（any）和 fixed（bool）。
// 返回响应字节、状态码和请求错误。发布时固定账号和目标，避免重定向、凭据切换导致重复外发或核对错误的草稿。
func (m *Module) platformRequest(ctx context.Context, rr ResolvedRemote, method, fullURL string, body any, fixed bool) ([]byte, int, error) {
	return m.platformRequestHeaders(ctx, rr, method, fullURL, body, fixed, nil)
}

// platformDispatchKey 标识本次请求携带的派发条件。仅供当前调用链使用，不写入共享客户端或传给远端。
type platformDispatchKey struct{}

// platformDispatchCheck 接收 rr（ResolvedRemote，实际选用的连接）和 method（string，请求方法）。
// 返回本次连接能否继续使用，不抛错。代理解析可能等待，调用方必须在真正发送前核对授权。
type platformDispatchCheck func(rr ResolvedRemote, method string) bool

// 只有在进入 HTTP 客户端之前才能确定操作没有外发，传输中断不能复用此错误。
var errPlatformDispatchDenied = errors.New("平台访问范围已变化，请重新核对")

// platformRequestHeaders 接收 ctx（时限）、rr（凭据）、method 和 fullURL（请求目标）、body（负载）、fixed（固定身份）和 headers（可选响应头接收器）。
// 返回响应字节、状态码及请求错误。分页核对只在服务端读取总数，响应头不传回客户端。
func (m *Module) platformRequestHeaders(ctx context.Context, rr ResolvedRemote, method, fullURL string, body any, fixed bool, headers *http.Header) ([]byte, int, error) {
	hc, err := m.providerHTTPClient(ctx, rr.ViaProxy)
	if err != nil {
		return nil, 0, err
	}
	if fixed {
		// 请求及其历史（*http.Request、[]*http.Request）仅用于客户端回调签名；返回原响应供调用方拒绝重定向。
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	var rawBody []byte
	if body != nil {
		rawBody, err = json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
	}
	tok := rr.Token
	src := rr.TokenSource
	for attempt := 0; attempt < 2; attempt++ {
		var reader io.Reader
		if rawBody != nil {
			reader = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
		if err != nil {
			return nil, 0, err
		}
		if rawBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("User-Agent", "dashbord")
		switch rr.Provider {
		case GitProviderGitHub:
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", githubAPIVer)
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
		case GitProviderGitLab:
			req.Header.Set("Accept", "application/json")
			if tok != "" {
				req.Header.Set("PRIVATE-TOKEN", tok)
			}
		case GitProviderGitea:
			req.Header.Set("Accept", "application/json")
			if tok != "" {
				req.Header.Set("Authorization", "token "+tok)
			}
		}
		// 取代理及准备请求期间可能发生账号切换。固定身份的操作不能借新账号续发，
		// 也不能用已经撤销的凭据补查平台。校验不持有数据库事务或批准锁。
		if check, ok := ctx.Value(platformDispatchKey{}).(platformDispatchCheck); ok && !check(rr, method) {
			return nil, 0, errPlatformDispatchDenied
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, 0, err
		}
		// 即使收到的前缀能独立解析为 JSON，也不能把断流或超限的写入回执认作完整成功。
		const maxResponse = 4 << 20
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		hdr := resp.Header.Clone()
		if headers != nil {
			*headers = hdr
		}
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil || len(data) > maxResponse {
			// 确认流程依靠完整的 404 排除已有版本，也会按明确拒绝解除写入占位。
			// 响应不完整时只传递读取错误，避免上层凭状态码断言版本不存在或允许再次创建。
			if fixed {
				status = 0
			}
			return nil, status, errors.New("平台响应中断或超出大小限制")
		}

		if status >= 400 {
			if !fixed && attempt == 0 && rr.Provider == GitProviderGitHub && rr.AccountID == BuiltinGitHubAccountID && src == tokenSourceGH && m.gh != nil && m.gh.auth != nil {
				if status == http.StatusUnauthorized {
					m.gh.auth.markGHUnauthorized(tok)
				}
				if status == http.StatusUnauthorized || status == http.StatusNotFound {
					if pat, ok := m.gh.auth.fallbackPAT(tok); ok {
						tok, src = pat, tokenSourcePAT
						rr.Token, rr.TokenSource, rr.Authed = tok, src, true
						continue
					}
				}
			}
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
			return data, status, formatPlatformAPIError(rr, status, hdr, msg)
		}
		return data, status, nil
	}
	return nil, 0, errNoGitHubAuth
}

func (m *Module) githubAPIBase(rr ResolvedRemote) string {
	base := githubAPIBase(rr.BaseURL)
	if base == githubAPI && m.gh != nil && m.gh.base != "" {
		return strings.TrimRight(m.gh.base, "/")
	}
	return base
}

// ---------------------------------------------------------------- unified Collab (PR/MR & Issues)

// RemotePR 统一三个平台的合并请求，在列表中固定提交与所属仓库。
type RemotePR struct {
	ObjectID     int64     `json:"object_id,string,omitempty"`
	HeadSHA      string    `json:"head_sha"`
	SourceKey    string    `json:"source_key"`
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

// RemoteIssue 仅将派生的任务键发送给界面，避免大整数议题 ID 在浏览器中损失精度。
// 关闭版本只在本机已授权的开放议题列表中生成，不进入任务和备份。
type RemoteIssue struct {
	CloseVersion string    `json:"close_version,omitempty"`
	ID           int64     `json:"-"`
	ImportID     string    `json:"import_id,omitempty"`
	Candidate    int       `json:"candidate,omitempty"`
	Number       int       `json:"number"`
	Title        string    `json:"title"`
	Body         string    `json:"body,omitempty"`
	State        string    `json:"state"` // 平台状态统一为开放或关闭。
	Labels       []string  `json:"labels"`
	Author       string    `json:"author"`
	Comments     int       `json:"comments"`
	WebURL       string    `json:"web_url"`
	UpdatedAt    time.Time `json:"updated_at"`
	Imported     bool      `json:"imported,omitempty"`
}

// listPlatformPRs 按 ctx（context.Context）、rr（ResolvedRemote）及 state（string）查询合并请求。
// 返回 []RemotePR 或平台与解析错误。缺少提交的行仍可查看，检出时拒绝缺失版本。
func (m *Module) listPlatformPRs(ctx context.Context, rr ResolvedRemote, state string) ([]RemotePR, error) {
	if state == "" {
		state = "open"
	}
	switch rr.Provider {
	case GitProviderGitHub:
		rp, err := ghRepoPath(rr.RepoPath)
		if err != nil {
			return nil, err
		}
		u := fmt.Sprintf("%s%s/pulls?state=%s&per_page=30", m.githubAPIBase(rr), rp, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			ObjectID  int64                     `json:"id"`
			Number    int                       `json:"number"`
			Title     string                    `json:"title"`
			State     string                    `json:"state"`
			Draft     bool                      `json:"draft"`
			HTMLURL   string                    `json:"html_url"`
			Comments  int                       `json:"comments"`
			MergedAt  *string                   `json:"merged_at"`
			Head      struct{ Ref, SHA string } `json:"head"`
			Base      struct{ Ref string }      `json:"base"`
			User      struct{ Login string }    `json:"user"`
			UpdatedAt time.Time                 `json:"updated_at"`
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
				ObjectID: r.ObjectID,
				Number:   r.Number, Title: r.Title, State: st, Draft: r.Draft,
				HeadSHA: r.Head.SHA, SourceBranch: r.Head.Ref, TargetBranch: r.Base.Ref,
				Author: r.User.Login, Comments: r.Comments, WebURL: collabWebURL(r.HTMLURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case GitProviderGitLab:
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
			ObjectID     int64                     `json:"id"`
			SHA          string                    `json:"sha"`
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
				ObjectID: r.ObjectID,
				Number:   r.IID, Title: r.Title, State: st, Draft: r.Draft,
				HeadSHA: r.SHA, SourceBranch: r.SourceBranch, TargetBranch: r.TargetBranch,
				Author: r.Author.Username, Comments: r.UserNotes, WebURL: collabWebURL(r.WebURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/pulls?state=%s&limit=30", rr.BaseURL, rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			ObjectID  int64                     `json:"id"`
			Number    int                       `json:"number"`
			Title     string                    `json:"title"`
			State     string                    `json:"state"`
			Draft     bool                      `json:"draft"`
			Merged    bool                      `json:"merged"`
			HTMLURL   string                    `json:"html_url"`
			Comments  int                       `json:"comments"`
			Head      struct{ Ref, SHA string } `json:"head"`
			Base      struct{ Ref string }      `json:"base"`
			User      struct{ Login string }    `json:"user"`
			UpdatedAt time.Time                 `json:"updated_at"`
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
				ObjectID: r.ObjectID,
				Number:   r.Number, Title: r.Title, State: st, Draft: r.Draft,
				HeadSHA: r.Head.SHA, SourceBranch: r.Head.Ref, TargetBranch: r.Base.Ref,
				Author: r.User.Login, Comments: r.Comments, WebURL: collabWebURL(r.HTMLURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil
	}
	return nil, errors.New("未识别到支持的远端平台")
}

// listPlatformIssues 根据 ctx（context.Context）、rr（ResolvedRemote）与 state（string）读取远端议题。
// 返回 []RemoteIssue 或请求与解析错误。全局 ID 用于导入，显示编号仅用于平台内寻址。
func (m *Module) listPlatformIssues(ctx context.Context, rr ResolvedRemote, state string) ([]RemoteIssue, error) {
	if state == "" {
		state = "open"
	}
	switch rr.Provider {
	case GitProviderGitHub:
		rp, err := ghRepoPath(rr.RepoPath)
		if err != nil {
			return nil, err
		}
		u := fmt.Sprintf("%s%s/issues?state=%s&per_page=30", m.githubAPIBase(rr), rp, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			ID          int64                   `json:"id"`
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
				ID:     r.ID,
				Number: r.Number, Title: r.Title, Body: r.Body, State: r.State,
				Labels: labels, Author: r.User.Login, Comments: r.Comments, WebURL: collabWebURL(r.HTMLURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case GitProviderGitLab:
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
			ID          int64                     `json:"id"`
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
				ID:     r.ID,
				Number: r.IID, Title: r.Title, Body: r.Description, State: st,
				Labels: labels, Author: r.Author.Username, Comments: r.UserNotes, WebURL: collabWebURL(r.WebURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil

	case GitProviderGitea:
		u := fmt.Sprintf("%s/api/v1/repos/%s/issues?type=issues&state=%s&limit=30", rr.BaseURL, rr.RepoPath, url.QueryEscape(state))
		data, _, err := m.platformAPIRequest(ctx, rr, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			ID        int64                   `json:"id"`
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
				ID:     r.ID,
				Number: r.Number, Title: r.Title, Body: r.Body, State: r.State,
				Labels: labels, Author: r.User.Login, Comments: r.Comments, WebURL: collabWebURL(r.HTMLURL), UpdatedAt: r.UpdatedAt,
			})
		}
		return out, nil
	}
	return nil, errors.New("未识别到支持的远端平台")
}

// ---------------------------------------------------------------- GitLab & Gitea CI adapters

// normalizeGitLabStatus 接收 GitLab 状态字符串并返回统一阶段和结果。未知状态不提供取消或通过证据，无异常。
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
	case "pending", "created", "preparing", "scheduled", "waiting_for_resource":
		return "queued", ""
	default:
		return "unknown", ""
	}
}

// gitlabRuns 接收上下文、平台绑定、可选分支、完整提交和页码，返回运行页或读取错误。列表不具备精确开始时间时留空。
func (m *Module) gitlabRuns(ctx context.Context, rr ResolvedRemote, branch, sha string, page int) ([]WorkflowRun, error) {
	if page <= 0 {
		page = 1
	}
	q := url.Values{"per_page": {"20"}, "page": {strconv.Itoa(page)}}
	if sha != "" {
		q.Set("sha", sha)
	}
	if branch != "" {
		q.Set("ref", branch)
	}
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines?%s", rr.BaseURL, url.PathEscape(rr.RepoPath), q.Encode())
	data, err := m.ciRequest(ctx, rr, http.MethodGet, u)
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
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return nil, errors.New("平台未提供有效的流水线清单")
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

// gitlabJobs 接收上下文、平台绑定和流水线编号，返回作业及平台保管的归档元数据。读取失败返回错误，缺少归档时不生成下载入口。
func (m *Module) gitlabJobs(ctx context.Context, rr ResolvedRemote, pipelineID int64) ([]Job, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/pipelines/%d/jobs?per_page=100", rr.BaseURL, url.PathEscape(rr.RepoPath), pipelineID)
	data, err := m.ciRequest(ctx, rr, http.MethodGet, u)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Artifact struct {
			Name string `json:"filename"`
			Size int64  `json:"size"`
		} `json:"artifacts_file"`
		Expires    *time.Time `json:"artifacts_expire_at"`
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		Stage      string     `json:"stage"`
		Status     string     `json:"status"`
		WebURL     string     `json:"web_url"`
		StartedAt  *time.Time `json:"started_at"`
		FinishedAt *time.Time `json:"finished_at"`
	}
	// 上游返回空值表示无法核实作业，不能把异常响应展示为零份归档。
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return nil, errors.New("平台未提供有效的作业清单")
	}
	out := make([]Job, 0, len(raw))
	for _, r := range raw {
		st, conc := normalizeGitLabStatus(r.Status)
		name := r.Name
		if r.Stage != "" {
			name = r.Stage + " / " + r.Name
		}
		var artifacts []ciArtifact
		if r.Artifact.Name != "" {
			artifacts = []ciArtifact{{Name: r.Artifact.Name, Bytes: r.Artifact.Size, Job: name, Expires: r.Expires, Expired: r.Expires != nil && !time.Now().Before(*r.Expires)}}
		}
		out = append(out, Job{
			Artifacts:   artifacts,
			Steps:       []JobStep{},
			ID:          r.ID,
			Name:        name,
			Status:      st,
			Conclusion:  conc,
			StartedAt:   r.StartedAt,
			CompletedAt: r.FinishedAt,
			HTMLURL:     ciWebLink(rr, r.WebURL),
		})
	}
	return out, nil
}

// gitlabJobLog 接收请求上下文、固定授权账号和作业号，返回限量脱敏的日志、截断标记或安全错误。
// 日志可能远大于 JSON 响应。直接从响应流限量读取，禁止将私有令牌转给重定向地址。
func (m *Module) gitlabJobLog(ctx context.Context, rr ResolvedRemote, jobID int64) (string, bool, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/jobs/%d/trace", rr.BaseURL, url.PathEscape(rr.RepoPath), jobID)
	client, err := m.providerHTTPClient(ctx, rr.ViaProxy)
	if err != nil {
		return "", false, errors.New("无法准备平台连接")
	}
	// 接收跳转请求和历史，返回原始响应供下方拒绝。不得携带私有凭据跟随跳转。
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil || rr.Token == "" {
		return "", false, errors.New("平台账号或地址不可用")
	}
	req.Header.Set("PRIVATE-TOKEN", rr.Token)
	resp, err := client.Do(req)
	if err != nil {
		return "", false, errors.New("平台日志暂不可达")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, errors.New("无法读取作业日志，请核对平台权限及保留期限")
	}
	return readCILog(resp.Body)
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

// mountPlatform 将协作接口注册到 r（chi.Router），无返回值。旧写入口单独返回升级提示，避免混用协议。
func (m *Module) mountPlatform(r chi.Router) {
	r.Get("/projects-hub/{id}/remote/capabilities", m.handleRemoteCapabilities)
	r.Get("/projects-hub/{id}/collab/prs", m.handleCollabPRs)
	r.Get("/projects-hub/{id}/collab/branches", m.handleReviewBranches)
	r.Post("/projects-hub/{id}/collab/proposals/{step}", m.handleReviewAction)
	r.Post("/projects-hub/{id}/collab/prs/{number}/checkout", rejectLegacyCollab)
	r.Post("/projects-hub/{id}/collab/prs/{number}/checkout/v2", m.handleCollabCheckoutPR)
	r.Post("/projects-hub/{id}/collab/prs/{number}/close", rejectLegacyCollab)
	r.Post("/projects-hub/{id}/collab/prs/{number}/review/{step}", m.handleReviewAction)
	r.Get("/projects-hub/{id}/collab/issues", m.handleCollabIssues)
	r.Post("/projects-hub/{id}/collab/issues/{number}/close", m.handleCollabCloseIssue)
	r.Post("/projects-hub/{id}/collab/issues/{number}/import-task", rejectLegacyCollab)
	r.Post("/projects-hub/{id}/collab/issues/{number}/import-task/v2", m.handleCollabImportIssue)
	r.Post("/projects-hub/{id}/collab/issues/{number}/exchange", m.handleIssueExchange)
}

// handleRemoteCapabilities 接收 w（响应流）、r（项目请求），返回平台能力和来源摘要，无返回值。
// 项目不可见时报告读取错误。项目换绑后旧表单不能自动继承另一仓库的建单权限。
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
	caps := rr.Capabilities()
	if caps.PullRequests {
		caps.ReviewSource = repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, p.RepoRemote)
		caps.WebURL = collabWebURL(rr.WebURL)
	}
	if p.Archived {
		caps.ReviewActions = nil
		caps.ReviewCreate = false
		caps.ReviewDraft = false
	}
	writeJSON(w, http.StatusOK, caps)
}

// handleCollabPRs 从 r（*http.Request）解析项目并向 w（http.ResponseWriter）返回列表及来源。
// 无返回值。项目无效或平台访问失败时返回对应错误，来源摘要不包含账号凭据。
func (m *Module) handleCollabPRs(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir)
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
	key := repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, p.RepoRemote)
	for i := range prs {
		prs[i].SourceKey = key
	}
	reply := map[string]any{"provider": rr.Provider, "provider_label": providerLabel(rr.Provider), "prs": prs}
	if r.URL.Query().Get("task_refs") == "1" {
		// 从评审行提取页面与原始平台对象编号，展示编号可能在不同仓库重复。
		eligible, objects := taskCandidates(rr, prs, func(pr RemotePR) (string, int64) {
			return pr.WebURL, pr.ObjectID
		})
		reply["prs"] = eligible
		reply["task_keys"] = m.taskPlatformKeys(r.Context(), p.ID, rr, "review", objects)
	}
	writeJSON(w, http.StatusOK, reply)
}

// handleCollabIssues 解析 r（*http.Request），向 w（http.ResponseWriter）返回议题及已绑定状态。
// 无返回值。平台或仓储失败时返回错误，缺少数字身份时只展示内容，不能据编号发起关闭。
func (m *Module) handleCollabIssues(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if dir := expandHome(p.LocalDir); dir != "" {
		m.syncRemote(r.Context(), p, dir)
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
	if err := m.markImportedIssues(r.Context(), p.ID, rr, issues); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// 列表与仓库标识分两次读取。期间切换账号或项目时丢弃旧数据，不向新连接展示旧账号的内容。
	if !m.collabConnectionCurrent(r.Context(), p, rr) {
		writeErr(w, http.StatusConflict, errIssueConnection)
		return
	}
	for i := range issues {
		issues[i].CloseVersion = issueCloseVersion(p, rr, issues[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": rr.Provider, "provider_label": providerLabel(rr.Provider), "issues": issues})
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
