package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	ai "github.com/tp-life/workbench/ai"
)

const (
	cacheInbox    = "inbox_snapshot"
	cacheNotifs   = "notifications_meta"
	cacheSeen     = "releases_seen"
	releaseWindow = 30 * 24 * time.Hour
	issueWindow   = 14 * 24 * time.Hour
	// releaseEvery spaces the release check out: it covers every star, the other parts are cheap.
	releaseEvery = time.Hour
	nodesPerCall = 100
)

// Groups of inbox items; each is fetched on its own, so one failing part keeps the others fresh.
const (
	groupNotification = "notification"
	groupReview       = "review"
	groupMyPR         = "my_pr"
	groupIssue        = "issue"
	groupRelease      = "release"
)

type InboxItem struct {
	ID       string `json:"id"`
	Group    string `json:"group"` // notification | review | my_pr | issue | release
	Repo     string `json:"repo"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	URL      string `json:"url"`
	Unread   bool   `json:"unread"`
	// Action marks items waiting for the user (需要我处理).
	Action    bool      `json:"action"`
	CIState   string    `json:"ci_state,omitempty"` // success | failure | pending
	Review    string    `json:"review,omitempty"`   // approved | changes_requested | review_required
	Draft     bool      `json:"draft,omitempty"`
	TagName   string    `json:"tag_name,omitempty"`
	Body      string    `json:"body,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type InboxSnapshot struct {
	Items        []InboxItem `json:"items"`
	UnreadNotifs int         `json:"unread_notifs"`
	ReviewCount  int         `json:"review_count"`
	MyPRCount    int         `json:"my_pr_count"`
	NewReleases  int         `json:"new_releases"`
	FetchedAt    int64       `json:"fetched_at"`
	ReleasesAt   int64       `json:"releases_at"`
	PollInterval int         `json:"poll_interval"`
	// Error is set when nothing could be fetched (no credentials).
	Error string `json:"error,omitempty"`
	// Failed maps a group to the reason its items are from an earlier fetch.
	Failed map[string]string `json:"failed,omitempty"`
}

func (s *InboxSnapshot) group(g string) []InboxItem {
	var out []InboxItem
	for _, it := range s.Items {
		if it.Group == g {
			out = append(out, it)
		}
	}
	return out
}

// recount derives counters and order from the items.
func (s *InboxSnapshot) recount() {
	s.UnreadNotifs, s.ReviewCount, s.MyPRCount, s.NewReleases = 0, 0, 0, 0
	for _, it := range s.Items {
		switch {
		case it.Group == groupReview:
			s.ReviewCount++
		case it.Group == groupMyPR:
			s.MyPRCount++
		case it.Group == groupNotification && it.Unread:
			s.UnreadNotifs++
		case it.Group == groupRelease && it.Unread:
			s.NewReleases++
		}
	}
	sort.SliceStable(s.Items, func(i, j int) bool { return s.Items[i].UpdatedAt.After(s.Items[j].UpdatedAt) })
}

func (m *Module) cachedInbox() *InboxSnapshot {
	if c, err := m.Store.GetGitHubCache(cacheInbox); err == nil {
		var snap InboxSnapshot
		if json.Unmarshal([]byte(c.PayloadJSON), &snap) == nil && snap.Items != nil {
			return &snap
		}
	}
	return &InboxSnapshot{Items: []InboxItem{}}
}

func (m *Module) saveInbox(snap *InboxSnapshot) {
	if raw, err := json.Marshal(snap); err == nil {
		_ = m.Store.SaveGitHubCache(GitHubCache{Key: cacheInbox, PayloadJSON: string(raw), PollInterval: snap.PollInterval})
	}
}

// RefreshInbox fetches every part of the inbox. A part that fails keeps its previous items and is
// listed in Failed; without credentials the cached snapshot is returned untouched, plus the error.
func (m *Module) RefreshInbox(ctx context.Context, force bool) *InboxSnapshot {
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()

	prev := m.cachedInbox()
	if _, _, err := m.GH.Auth.Token(ctx); err != nil {
		prev.Error = err.Error()
		return prev
	}
	cfg, _ := m.Store.GetGitHubWatchSettings()
	now := time.Now().UTC()
	snap := &InboxSnapshot{FetchedAt: now.Unix(), ReleasesAt: prev.ReleasesAt, PollInterval: 600, Failed: map[string]string{}}
	put := func(g string, items []InboxItem, err error) {
		if err != nil {
			snap.Failed[g] = err.Error()
			items = prev.group(g)
		}
		snap.Items = append(snap.Items, items...)
	}

	notifs, interval, err := m.fetchNotifications(ctx)
	if interval > snap.PollInterval {
		snap.PollInterval = interval
	}
	put(groupNotification, notifs, err)

	review, mine, err := m.fetchPullRequests(ctx)
	put(groupReview, review, err)
	put(groupMyPR, mine, err)

	issues, err := m.fetchIssues(ctx, cfg.WatchedRepos, prev.group(groupIssue), now)
	snap.Items = append(snap.Items, issues...)
	if err != nil {
		snap.Failed[groupIssue] = err.Error()
	}

	if force || now.Unix()-prev.ReleasesAt >= int64(releaseEvery/time.Second) {
		rels, err := m.fetchReleases(ctx, cfg, now)
		put(groupRelease, rels, err)
		if err == nil {
			snap.ReleasesAt = now.Unix()
		}
	} else {
		put(groupRelease, prev.group(groupRelease), nil)
	}

	if snap.Items == nil {
		snap.Items = []InboxItem{}
	}
	// Do not overwrite cached snapshot with transient context.Canceled failures (e.g. module Stop()).
	if errors.Is(ctx.Err(), context.Canceled) {
		return prev
	}
	snap.recount()
	m.saveInbox(snap)
	return snap
}

func (m *Module) cachedNotifications() ([]InboxItem, *GitHubCache) {
	c, err := m.Store.GetGitHubCache(cacheNotifs)
	if err != nil {
		return nil, nil
	}
	var items []InboxItem
	if json.Unmarshal([]byte(c.PayloadJSON), &items) != nil {
		return nil, nil
	}
	return items, c
}

func (m *Module) saveNotifications(items []InboxItem, c GitHubCache) {
	raw, _ := json.Marshal(items)
	c.Key, c.PayloadJSON, c.FetchedAt = cacheNotifs, string(raw), 0
	_ = m.Store.SaveGitHubCache(c)
}

var actionReasons = map[string]string{
	"review_requested": "请求你评审", "mention": "提到了你", "team_mention": "提到了你的团队", "assign": "指派给你",
	"security_alert": "安全警告", "approval_requested": "等待你批准",
}

var otherReasons = map[string]string{
	"author": "你创建的", "comment": "你评论过", "ci_activity": "CI 活动", "subscribed": "已订阅", "state_change": "状态变更",
	"manual": "手动订阅", "invitation": "邀请", "member_feature_requested": "成员请求",
}

func (m *Module) fetchNotifications(ctx context.Context) ([]InboxItem, int, error) {
	prev, cached := m.cachedNotifications()
	var headers map[string]string
	if cached != nil && cached.LastModified != "" {
		headers = map[string]string{"If-Modified-Since": cached.LastModified}
	}
	var raw []struct {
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
	meta, err := m.GH.DoJSON(ctx, http.MethodGet, "/notifications?per_page=50", nil, headers, &raw)
	if err != nil {
		return nil, 0, notificationPermission(err)
	}
	if meta.NotModified {
		return prev, max(meta.PollInterval, cached.PollInterval), nil
	}
	items := make([]InboxItem, 0, len(raw))
	for _, n := range raw {
		label, action := actionReasons[n.Reason]
		if !action {
			if label = otherReasons[n.Reason]; label == "" {
				label = n.Reason
			}
		}
		items = append(items, InboxItem{
			ID: n.ID, Group: groupNotification, Repo: n.Repository.FullName, Title: n.Subject.Title,
			Subtitle: n.Subject.Type + " · " + label, URL: apiSubjectToHTML(n.Subject.URL, n.Repository.HTMLURL),
			Unread: n.Unread, Action: action && n.Unread, UpdatedAt: n.UpdatedAt,
		})
	}
	m.saveNotifications(items, GitHubCache{LastModified: meta.LastModified, ETag: meta.ETag, PollInterval: meta.PollInterval})
	return items, meta.PollInterval, nil
}

// markRead clears the unread state of notification id ("" = all) in both caches: the snapshot and
// the copy that is replayed when GitHub answers 304.
func (m *Module) markRead(id string) {
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	clear := func(items []InboxItem) {
		for i := range items {
			if items[i].Group == groupNotification && (id == "" || items[i].ID == id) {
				items[i].Unread, items[i].Action = false, false
			}
		}
	}
	if items, c := m.cachedNotifications(); c != nil {
		clear(items)
		m.saveNotifications(items, *c)
	}
	snap := m.cachedInbox()
	clear(snap.Items)
	if id == "" {
		for i := range snap.Items {
			if snap.Items[i].Group == groupRelease {
				snap.Items[i].Unread = false
			}
		}
		raw, _ := json.Marshal(time.Now().UTC().Unix())
		_ = m.Store.SaveGitHubCache(GitHubCache{Key: cacheSeen, PayloadJSON: string(raw)})
	}
	snap.recount()
	m.saveInbox(snap)
}

// releasesSeenAt is when 全部已读 was last used on this device (device-local by design).
func (m *Module) releasesSeenAt() int64 {
	var at int64
	if c, err := m.Store.GetGitHubCache(cacheSeen); err == nil {
		_ = json.Unmarshal([]byte(c.PayloadJSON), &at)
	}
	return at
}

const pullRequestsQuery = `query {
  review: search(query: "is:pr is:open archived:false review-requested:@me", type: ISSUE, first: 30) { nodes { ...pr } }
  mine: search(query: "is:pr is:open archived:false author:@me", type: ISSUE, first: 30) { nodes { ...pr } }
}
fragment pr on PullRequest {
  id number title url updatedAt isDraft reviewDecision
  author { login }
  repository { nameWithOwner }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
}`

type gqlPR struct {
	ID             string    `json:"id"`
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	URL            string    `json:"url"`
	UpdatedAt      time.Time `json:"updatedAt"`
	IsDraft        bool      `json:"isDraft"`
	ReviewDecision string    `json:"reviewDecision"`
	Author         *struct {
		Login string `json:"login"`
	} `json:"author"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (p gqlPR) item(group string) InboxItem {
	it := InboxItem{
		ID: group + ":" + p.ID, Group: group, Repo: p.Repository.NameWithOwner, Title: fmt.Sprintf("#%d %s", p.Number, p.Title),
		URL: p.URL, Draft: p.IsDraft, Review: strings.ToLower(p.ReviewDecision), UpdatedAt: p.UpdatedAt,
	}
	if n := p.Commits.Nodes; len(n) > 0 && n[0].Commit.StatusCheckRollup != nil {
		switch n[0].Commit.StatusCheckRollup.State {
		case "SUCCESS":
			it.CIState = "success"
		case "FAILURE", "ERROR":
			it.CIState = "failure"
		default:
			it.CIState = "pending"
		}
	}
	if group == groupReview {
		if p.Author != nil {
			it.Subtitle = "@" + p.Author.Login
		}
		it.Action = true
		return it
	}
	it.Action = it.CIState == "failure" || it.Review == "changes_requested" || (it.Review == "approved" && !it.Draft)
	return it
}

func (m *Module) fetchPullRequests(ctx context.Context) (review, mine []InboxItem, err error) {
	var data struct {
		Review *struct{ Nodes []*gqlPR } `json:"review"`
		Mine   *struct{ Nodes []*gqlPR } `json:"mine"`
	}
	partial, err := m.GH.GraphQL(ctx, pullRequestsQuery, nil, &data)
	if err != nil {
		return nil, nil, err
	}
	if data.Review == nil || data.Mine == nil {
		return nil, nil, fmt.Errorf("GitHub GraphQL：%s", partial)
	}
	for _, p := range data.Review.Nodes {
		if p != nil && p.ID != "" {
			review = append(review, p.item(groupReview))
		}
	}
	for _, p := range data.Mine.Nodes {
		if p != nil && p.ID != "" {
			mine = append(mine, p.item(groupMyPR))
		}
	}
	return review, mine, nil
}

func (m *Module) fetchIssues(ctx context.Context, repos []string, prev []InboxItem, now time.Time) ([]InboxItem, error) {
	var out []InboxItem
	var firstErr error
	since := url.QueryEscape(now.Add(-issueWindow).Format(time.RFC3339))
	for _, repo := range repos {
		repo, err := parseRepo(repo)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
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
		if _, err := m.GH.DoJSON(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues?state=open&since=%s&per_page=20", repo, since), nil, nil, &issues); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%w", repo, err)
			}
			for _, it := range prev {
				if strings.EqualFold(it.Repo, repo) {
					out = append(out, it)
				}
			}
			continue
		}
		for _, iss := range issues {
			if iss.PullRequest == nil {
				out = append(out, InboxItem{
					ID: fmt.Sprintf("issue:%d", iss.ID), Group: groupIssue, Repo: repo,
					Title: fmt.Sprintf("#%d %s", iss.Number, iss.Title), URL: iss.HTMLURL, UpdatedAt: iss.UpdatedAt,
				})
			}
		}
	}
	return out, firstErr
}

type gqlRelease struct {
	ID           string    `json:"id"`
	TagName      string    `json:"tagName"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	Description  string    `json:"description"`
	IsPrerelease bool      `json:"isPrerelease"`
	PublishedAt  time.Time `json:"publishedAt"`
}

type gqlReleaseRepo struct {
	NameWithOwner string      `json:"nameWithOwner"`
	LatestRelease *gqlRelease `json:"latestRelease"`
}

const releaseFields = `nameWithOwner latestRelease { id tagName name url description isPrerelease publishedAt }`

// fetchReleases returns the latest release of every tracked repository published in the last 30 days.
func (m *Module) fetchReleases(ctx context.Context, cfg GitHubWatchSettings, now time.Time) ([]InboxItem, error) {
	stars, err := m.Store.ListGitHubStars()
	if err != nil {
		return nil, err
	}
	watched := map[int64]bool{}
	var extra []string
	have := map[string]bool{}
	if metas, err := m.Store.ListGitHubStarMeta(); err == nil {
		for _, mt := range metas {
			if mt.Watch {
				watched[mt.RepoID] = true
			}
		}
	}
	var ids []string
	for _, r := range stars {
		if (cfg.WatchStarReleases || watched[r.RepoID]) && r.NodeID != "" {
			ids = append(ids, r.NodeID)
			have[strings.ToLower(r.FullName)] = true
		}
	}
	for _, r := range cfg.ReleaseRepos {
		if repo, err := parseRepo(r); err == nil && !have[strings.ToLower(repo)] {
			have[strings.ToLower(repo)] = true
			extra = append(extra, repo)
		}
	}

	var repos []*gqlReleaseRepo
	for len(ids) > 0 {
		n := min(len(ids), nodesPerCall)
		var data struct {
			Nodes []*gqlReleaseRepo `json:"nodes"`
		}
		if _, err := m.GH.GraphQL(ctx, `query($ids: [ID!]!) { nodes(ids: $ids) { ... on Repository { `+releaseFields+` } } }`, map[string]any{"ids": ids[:n]}, &data); err != nil {
			return nil, err
		}
		repos = append(repos, data.Nodes...)
		ids = ids[n:]
	}
	for len(extra) > 0 {
		n := min(len(extra), nodesPerCall)
		var q strings.Builder
		q.WriteString("query {")
		for i, repo := range extra[:n] {
			owner, name, _ := strings.Cut(repo, "/")
			fmt.Fprintf(&q, " r%d: repository(owner: %q, name: %q) { %s }", i, owner, name, releaseFields)
		}
		q.WriteString(" }")
		var data map[string]*gqlReleaseRepo
		if _, err := m.GH.GraphQL(ctx, q.String(), nil, &data); err != nil {
			return nil, err
		}
		for _, r := range data {
			repos = append(repos, r)
		}
		extra = extra[n:]
	}

	seen := m.releasesSeenAt()
	var out []InboxItem
	for _, r := range repos {
		if r == nil || r.LatestRelease == nil || now.Sub(r.LatestRelease.PublishedAt) > releaseWindow {
			continue
		}
		rel := r.LatestRelease
		title := strings.TrimSpace(rel.Name)
		if title == "" {
			title = rel.TagName
		}
		out = append(out, InboxItem{
			ID: "rel:" + rel.ID, Group: groupRelease, Repo: r.NameWithOwner, Title: title, Subtitle: rel.TagName, TagName: rel.TagName,
			Body: truncateUTF8(rel.Description, 4000), URL: rel.URL, Unread: rel.PublishedAt.Unix() > seen, UpdatedAt: rel.PublishedAt,
		})
	}
	return out, nil
}

// SummarizeReleaseNotes asks the AI service for a short Chinese summary of release notes.
func SummarizeReleaseNotes(ctx context.Context, aiSvc LLM, repo, tag, body string) (string, error) {
	if aiSvc == nil {
		return "", fmt.Errorf("未配置 AI 服务")
	}
	prompt := fmt.Sprintf("请用简体中文精炼总结 %s %s 的 Release Notes：\n1. 核心新特性；2. Breaking Changes（如有）；3. 重要修复与升级建议。\n\n原文：\n%s", repo, tag, truncateUTF8(body, 10000))
	res, err := aiSvc.Complete(ctx, ai.Request{
		System:   "你是资深基础设施工程师，总结清晰直击升级关注点。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	})
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// notificationPermission clarifies GitHub's Fine-grained PAT limitation on /notifications.
func notificationPermission(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusForbidden && !strings.Contains(strings.ToLower(ae.Message), "rate limit") {
		return fmt.Errorf("当前 GitHub 凭据不能访问通知：细粒度令牌（Fine-grained PAT）不支持 GitHub Notifications API，请使用经典令牌（勾选 notifications 权限）或通过 gh auth login 登录（%s）", ae.Message)
	}
	return err
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func apiSubjectToHTML(apiURL, repoHTML string) string {
	if apiURL == "" {
		return repoHTML
	}
	s := strings.Replace(apiURL, DefaultAPI+"/repos/", "https://github.com/", 1)
	switch {
	case strings.Contains(s, "/pulls/"):
		return strings.Replace(s, "/pulls/", "/pull/", 1)
	case strings.Contains(s, "/commits/"):
		return strings.Replace(s, "/commits/", "/commit/", 1)
	case strings.Contains(s, "/releases/"):
		// The API only knows the numeric ID, which has no page of its own.
		return repoHTML + "/releases"
	}
	return s
}
