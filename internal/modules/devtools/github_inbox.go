package devtools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/ghkit"
	"dashbord/internal/store"
)

const (
	ghCacheInboxKey  = "inbox_snapshot"
	ghCacheNotifMeta = "notifications_meta"
)

type InboxItem struct {
	ID        string    `json:"id"`
	Group     string    `json:"group"` // notification | review | my_pr | issue | release
	Repo      string    `json:"repo"`
	Title     string    `json:"title"`
	Subtitle  string    `json:"subtitle,omitempty"`
	URL       string    `json:"url"`
	Unread    bool      `json:"unread"`
	CIState   string    `json:"ci_state,omitempty"`
	TagName   string    `json:"tag_name,omitempty"`
	Body      string    `json:"body,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type InboxSnapshot struct {
	Items        []InboxItem `json:"items"`
	UnreadNotifs int         `json:"unread_notifs"`
	ReviewCount  int         `json:"review_count"`
	MyPRCount    int         `json:"my_pr_count"`
	FetchedAt    int64       `json:"fetched_at"`
	PollInterval int         `json:"poll_interval"`
	Error        string      `json:"error,omitempty"`
}

// FetchGitHubInbox polls GitHub REST endpoints for items directly relevant to the user:
// notifications (with If-Modified-Since & X-Poll-Interval), review-requested PRs, my open PRs,
// watched repo issues, and starred/explicit repo latest releases.
func FetchGitHubInbox(ctx context.Context, st *store.Store, client *ghkit.Client) (*InboxSnapshot, error) {
	snap := &InboxSnapshot{
		Items:        []InboxItem{},
		FetchedAt:    time.Now().UTC().Unix(),
		PollInterval: 600,
	}
	if _, _, err := client.Auth.Token(ctx); err != nil {
		snap.Error = err.Error()
		return snap, nil
	}

	cfg, _ := st.GetDevtoolsGitHubSettings()

	// 1. Notifications (respecting If-Modified-Since & X-Poll-Interval)
	var notifHeaders map[string]string
	var prevNotifs []InboxItem
	if cached, err := st.GetDevtoolsGitHubCache(ghCacheNotifMeta); err == nil && cached != nil {
		if cached.LastModified != "" {
			notifHeaders = map[string]string{"If-Modified-Since": cached.LastModified}
		}
		if cached.PollInterval > snap.PollInterval {
			snap.PollInterval = cached.PollInterval
		}
		_ = json.Unmarshal([]byte(cached.PayloadJSON), &prevNotifs)
	}
	var rawNotifs []struct {
		ID        string    `json:"id"`
		Unread    bool      `json:"unread"`
		Reason    string    `json:"reason"`
		UpdatedAt time.Time `json:"updated_at"`
		Subject   struct {
			Title string `json:"title"`
			Type  string `json:"type"`
			URL   string `json:"url"`
		} `json:"subject"`
		Repository struct {
			FullName string `json:"full_name"`
			HTMLURL  string `json:"html_url"`
		} `json:"repository"`
	}
	meta, err := client.DoJSON(ctx, http.MethodGet, "/notifications?per_page=30", nil, notifHeaders, &rawNotifs)
	if err == nil {
		if meta.PollInterval > 0 {
			snap.PollInterval = meta.PollInterval
		}
		if meta.NotModified {
			for _, it := range prevNotifs {
				snap.Items = append(snap.Items, it)
				if it.Unread {
					snap.UnreadNotifs++
				}
			}
		} else {
			var curNotifs []InboxItem
			for _, n := range rawNotifs {
				htmlURL := apiSubjectToHTML(n.Subject.URL, n.Repository.HTMLURL)
				it := InboxItem{
					ID:        n.ID,
					Group:     "notification",
					Repo:      n.Repository.FullName,
					Title:     n.Subject.Title,
					Subtitle:  n.Subject.Type + " · " + n.Reason,
					URL:       htmlURL,
					Unread:    n.Unread,
					UpdatedAt: n.UpdatedAt,
				}
				curNotifs = append(curNotifs, it)
				snap.Items = append(snap.Items, it)
				if n.Unread {
					snap.UnreadNotifs++
				}
			}
			if b, err := json.Marshal(curNotifs); err == nil {
				_ = st.SaveDevtoolsGitHubCache(store.DevtoolsGitHubCache{
					Key:          ghCacheNotifMeta,
					PayloadJSON:  string(b),
					LastModified: meta.LastModified,
					ETag:         meta.ETag,
					PollInterval: snap.PollInterval,
				})
			}
		}
	}

	// 2. Review-requested PRs
	type searchResp struct {
		Items []struct {
			ID            int64     `json:"id"`
			Number        int       `json:"number"`
			Title         string    `json:"title"`
			HTMLURL       string    `json:"html_url"`
			RepositoryURL string    `json:"repository_url"`
			UpdatedAt     time.Time `json:"updated_at"`
			User          struct {
				Login string `json:"login"`
			} `json:"user"`
		} `json:"items"`
	}
	var revPRs searchResp
	if _, err := client.DoJSON(ctx, http.MethodGet, "/search/issues?q="+url.QueryEscape("is:pr is:open review-requested:@me")+"&per_page=20", nil, nil, &revPRs); err == nil {
		for _, it := range revPRs.Items {
			snap.ReviewCount++
			snap.Items = append(snap.Items, InboxItem{
				ID:        fmt.Sprintf("review:%d", it.ID),
				Group:     "review",
				Repo:      repoFromAPIURL(it.RepositoryURL),
				Title:     fmt.Sprintf("#%d %s", it.Number, it.Title),
				Subtitle:  "by @" + it.User.Login,
				URL:       it.HTMLURL,
				Unread:    true,
				UpdatedAt: it.UpdatedAt,
			})
		}
	}

	// 3. My open PRs
	var myPRs searchResp
	if _, err := client.DoJSON(ctx, http.MethodGet, "/search/issues?q="+url.QueryEscape("is:pr is:open author:@me")+"&per_page=20", nil, nil, &myPRs); err == nil {
		for _, it := range myPRs.Items {
			snap.MyPRCount++
			snap.Items = append(snap.Items, InboxItem{
				ID:        fmt.Sprintf("mypr:%d", it.ID),
				Group:     "my_pr",
				Repo:      repoFromAPIURL(it.RepositoryURL),
				Title:     fmt.Sprintf("#%d %s", it.Number, it.Title),
				Subtitle:  "我的 PR",
				URL:       it.HTMLURL,
				UpdatedAt: it.UpdatedAt,
			})
		}
	}

	// 4. Watched repos recent issues (last 14 days)
	since := time.Now().UTC().Add(-14 * 24 * time.Hour).Format(time.RFC3339)
	for _, repo := range cfg.WatchedRepos {
		repo = strings.TrimSpace(repo)
		if !strings.Contains(repo, "/") {
			continue
		}
		var issues []struct {
			ID          int64     `json:"id"`
			Number      int       `json:"number"`
			Title       string    `json:"title"`
			HTMLURL     string    `json:"html_url"`
			UpdatedAt   time.Time `json:"updated_at"`
			PullRequest *struct{} `json:"pull_request"`
		}
		if _, err := client.DoJSON(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues?state=open&since=%s&per_page=10", repo, url.QueryEscape(since)), nil, nil, &issues); err == nil {
			for _, iss := range issues {
				if iss.PullRequest != nil {
					continue
				}
				snap.Items = append(snap.Items, InboxItem{
					ID:        fmt.Sprintf("issue:%d", iss.ID),
					Group:     "issue",
					Repo:      repo,
					Title:     fmt.Sprintf("#%d %s", iss.Number, iss.Title),
					URL:       iss.HTMLURL,
					UpdatedAt: iss.UpdatedAt,
				})
			}
		}
	}

	// 5. Releases from explicit ReleaseRepos + top active starred repos (if enabled)
	relRepos := append([]string{}, cfg.ReleaseRepos...)
	if cfg.WatchStarReleases && len(relRepos) < cfg.StarReleaseLimit {
		var starred []struct {
			FullName string `json:"full_name"`
		}
		if _, err := client.DoJSON(ctx, http.MethodGet, fmt.Sprintf("/user/starred?sort=updated&per_page=%d", cfg.StarReleaseLimit), nil, nil, &starred); err == nil {
			seen := map[string]bool{}
			for _, r := range relRepos {
				seen[r] = true
			}
			for _, s := range starred {
				if !seen[s.FullName] {
					seen[s.FullName] = true
					relRepos = append(relRepos, s.FullName)
				}
			}
		}
	}
	for i, repo := range relRepos {
		if i >= cfg.StarReleaseLimit {
			break
		}
		var rel struct {
			ID          int64     `json:"id"`
			TagName     string    `json:"tag_name"`
			Name        string    `json:"name"`
			HTMLURL     string    `json:"html_url"`
			Body        string    `json:"body"`
			PublishedAt time.Time `json:"published_at"`
		}
		if _, err := client.DoJSON(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/releases/latest", repo), nil, nil, &rel); err == nil && rel.TagName != "" {
			title := rel.Name
			if title == "" {
				title = rel.TagName
			}
			body := rel.Body
			if len(body) > 4000 {
				body = body[:4000]
			}
			snap.Items = append(snap.Items, InboxItem{
				ID:        fmt.Sprintf("rel:%d", rel.ID),
				Group:     "release",
				Repo:      repo,
				Title:     title,
				Subtitle:  rel.TagName,
				TagName:   rel.TagName,
				Body:      body,
				URL:       rel.HTMLURL,
				UpdatedAt: rel.PublishedAt,
			})
		}
	}

	sort.Slice(snap.Items, func(i, j int) bool {
		return snap.Items[i].UpdatedAt.After(snap.Items[j].UpdatedAt)
	})

	if raw, err := json.Marshal(snap); err == nil {
		_ = st.SaveDevtoolsGitHubCache(store.DevtoolsGitHubCache{
			Key:          ghCacheInboxKey,
			PayloadJSON:  string(raw),
			PollInterval: snap.PollInterval,
		})
	}
	return snap, nil
}

func SummarizeReleaseNotes(ctx context.Context, aiSvc *ai.Service, repo, tag, body string) (string, error) {
	if aiSvc == nil {
		return "", fmt.Errorf("未配置 AI 服务")
	}
	if len(body) > 10000 {
		body = body[:10000]
	}
	prompt := fmt.Sprintf("请用简体中文精炼总结 %s %s 的 Release Notes：\n1. 核心新特性；2. Breaking Changes（如有）；3. 重要修复与升级建议。\n\n原文：\n%s", repo, tag, body)
	res, err := aiSvc.Stream(ctx, ai.Request{
		System:   "你是资深基础设施工程师，总结清晰直击升级关注点。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

func apiSubjectToHTML(apiURL, repoHTML string) string {
	if apiURL == "" {
		return repoHTML
	}
	s := strings.Replace(apiURL, "https://api.github.com/repos/", "https://github.com/", 1)
	s = strings.Replace(s, "/pulls/", "/pull/", 1)
	return s
}

func repoFromAPIURL(apiURL string) string {
	const p = "/repos/"
	if i := strings.Index(apiURL, p); i >= 0 {
		return apiURL[i+len(p):]
	}
	return apiURL
}
