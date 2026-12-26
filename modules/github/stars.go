package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

)

const (
	cacheStars = "stars_state"
	starPage   = 100
	// fullEvery is how often the whole list is fetched, which finds stars removed elsewhere;
	// in between only the newest page is checked.
	fullEvery = 24 * time.Hour
	// maxStarPages bounds one fetch (20 000 stars).
	maxStarPages = 200
)

// starsState describes the cached star list (cache.db).
type starsState struct {
	Login     string `json:"login"`
	FullAt    int64  `json:"full_at"`
	CheckedAt int64  `json:"checked_at"`
	Error     string `json:"error,omitempty"`
}

func (m *Module) starsState() starsState {
	var st starsState
	if c, err := m.Store.GetGitHubCache(cacheStars); err == nil {
		_ = json.Unmarshal([]byte(c.PayloadJSON), &st)
	}
	if strings.Contains(st.Error, "context canceled") {
		st.Error = ""
	}
	return st
}

func (m *Module) saveStarsState(st starsState) {
	raw, _ := json.Marshal(st)
	_ = m.Store.SaveGitHubCache(GitHubCache{Key: cacheStars, PayloadJSON: string(raw)})
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// parseRepo accepts "owner/name" or a github.com URL and returns "owner/name".
func parseRepo(in string) (string, error) {
	s := strings.TrimSpace(in)
	for _, p := range []string{"https://", "http://", "git@"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimPrefix(s, "www.")
	if rest, ok := strings.CutPrefix(s, "github.com"); ok {
		s = strings.TrimLeft(rest, "/:")
	}
	s, _, _ = strings.Cut(s, "?")
	s, _, _ = strings.Cut(s, "#")
	if parts := strings.Split(s, "/"); len(parts) > 2 {
		s = parts[0] + "/" + parts[1]
	}
	s = strings.TrimSuffix(s, ".git")
	_, name, _ := strings.Cut(s, "/")
	if !repoRe.MatchString(s) || name == "." || name == ".." {
		return "", fmt.Errorf("无法识别的仓库「%s」，请填写 owner/repo 或 GitHub 地址", strings.TrimSpace(in))
	}
	return s, nil
}

type apiRepo struct {
	ID              int64     `json:"id"`
	NodeID          string    `json:"node_id"`
	FullName        string    `json:"full_name"`
	Description     string    `json:"description"`
	Language        string    `json:"language"`
	Topics          []string  `json:"topics"`
	StargazersCount int       `json:"stargazers_count"`
	ForksCount      int       `json:"forks_count"`
	Homepage        string    `json:"homepage"`
	DefaultBranch   string    `json:"default_branch"`
	Archived        bool      `json:"archived"`
	Private         bool      `json:"private"`
	PushedAt        time.Time `json:"pushed_at"`
	License         *struct {
		SPDX string `json:"spdx_id"`
	} `json:"license"`
}

func (r apiRepo) star(at time.Time) GitHubStar {
	out := GitHubStar{
		RepoID: r.ID, NodeID: r.NodeID, FullName: r.FullName, Description: r.Description, Language: r.Language, Topics: r.Topics,
		Stars: r.StargazersCount, Forks: r.ForksCount, Homepage: r.Homepage, DefaultBranch: r.DefaultBranch,
		Archived: r.Archived, Private: r.Private, StarredAt: at.Unix(),
	}
	if !r.PushedAt.IsZero() {
		out.PushedAt = r.PushedAt.Unix()
	}
	if out.Topics == nil {
		out.Topics = []string{}
	}
	if r.License != nil && r.License.SPDX != "NOASSERTION" {
		out.License = r.License.SPDX
	}
	return out
}

func (m *Module) fetchStarPage(ctx context.Context, page int) ([]GitHubStar, error) {
	var raw []struct {
		StarredAt time.Time `json:"starred_at"`
		Repo      apiRepo   `json:"repo"`
	}
	_, err := m.GH.DoJSON(ctx, http.MethodGet, fmt.Sprintf("/user/starred?sort=created&direction=desc&per_page=%d&page=%d", starPage, page), nil,
		map[string]string{"Accept": "application/vnd.github.star+json"}, &raw)
	if err != nil {
		return nil, starPermission(err, "读取")
	}
	out := make([]GitHubStar, 0, len(raw))
	for _, r := range raw {
		if r.Repo.ID != 0 {
			out = append(out, r.Repo.star(r.StarredAt))
		}
	}
	return out, nil
}

// SyncStars brings the cached star list up to date. The cache is only replaced after every page
// arrived, so a failure in between never shortens the list.
func (m *Module) SyncStars(ctx context.Context, full bool) error {
	m.starsMu.Lock()
	defer m.starsMu.Unlock()
	return m.syncStarsLocked(ctx, full)
}

// syncStarsIfEmpty performs an initial full sync only if another concurrent sync did not already
// populate the cache while waiting on starsMu.
func (m *Module) syncStarsIfEmpty(ctx context.Context) error {
	m.starsMu.Lock()
	defer m.starsMu.Unlock()
	if m.starsState().FullAt > 0 {
		return nil
	}
	return m.syncStarsLocked(ctx, true)
}

func (m *Module) syncStarsLocked(ctx context.Context, full bool) error {
	st := m.starsState()
	err := m.syncStars(ctx, full, &st)
	if err != nil {
		// Never persist a transient shutdown/request cancellation as a sticky cache error.
		if errors.Is(err, context.Canceled) {
			return err
		}
		st.Error = err.Error()
	} else {
		st.Error = ""
	}
	m.saveStarsState(st)
	return err
}

func (m *Module) syncStars(ctx context.Context, full bool, st *starsState) error {
	var user struct {
		Login string `json:"login"`
	}
	if _, err := m.GH.DoJSON(ctx, http.MethodGet, "/user", nil, nil, &user); err != nil {
		return err
	}
	if st.Login != "" && st.Login != user.Login {
		if err := m.Store.ClearGitHubCache(); err != nil {
			return err
		}
		*st = starsState{}
	}
	st.Login = user.Login
	now := time.Now().UTC().Unix()

	first, err := m.fetchStarPage(ctx, 1)
	if err != nil {
		return err
	}
	if !full && st.FullAt > 0 && now-st.FullAt < int64(fullEvery/time.Second) && len(first) == starPage {
		cached, err := m.Store.ListGitHubStars()
		if err != nil {
			return err
		}
		known := map[int64]bool{}
		for _, r := range cached {
			known[r.RepoID] = true
		}
		// The oldest entry being known means nothing new can hide behind this page.
		if known[first[len(first)-1].RepoID] {
			st.CheckedAt = now
			return m.Store.SaveGitHubStars(first, false)
		}
	}
	all := first
	for page := 2; len(first) == starPage && page <= maxStarPages; page++ {
		next, err := m.fetchStarPage(ctx, page)
		if err != nil {
			return err
		}
		all = append(all, next...)
		if len(next) < starPage {
			break
		}
	}
	if err := m.Store.SaveGitHubStars(all, true); err != nil {
		return err
	}
	st.FullAt, st.CheckedAt = now, now
	return nil
}

// starPermission explains the missing token permission, which GitHub reports as a bare 403 / 404.
func starPermission(err error, verb string) error {
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusNotFound) && !strings.Contains(strings.ToLower(ae.Message), "rate limit") {
		return fmt.Errorf("当前 GitHub 凭据不能%s Star：细粒度令牌需要 Starring 权限（读写），经典令牌需要 public_repo 或 repo（%s）", verb, ae.Message)
	}
	return err
}

// Star stars repo on GitHub and adds it to the cached list.
func (m *Module) Star(ctx context.Context, repo string) (*GitHubStar, error) {
	var r apiRepo
	if _, err := m.GH.DoJSON(ctx, http.MethodGet, "/repos/"+repo, nil, nil, &r); err != nil {
		return nil, err
	}
	if _, err := m.GH.DoJSON(ctx, http.MethodPut, "/user/starred/"+r.FullName, nil, nil, nil); err != nil {
		return nil, starPermission(err, "修改")
	}
	m.starsMu.Lock()
	defer m.starsMu.Unlock()
	s := r.star(time.Now().UTC())
	// Starring an already starred repository keeps its original date.
	if cached, err := m.Store.ListGitHubStars(); err == nil {
		for _, c := range cached {
			if c.RepoID == s.RepoID {
				s.StarredAt = c.StarredAt
			}
		}
	}
	return &s, m.Store.SaveGitHubStars([]GitHubStar{s}, false)
}

// Unstar removes the star on GitHub, then from the cached list. Tags and note are kept.
func (m *Module) Unstar(ctx context.Context, s GitHubStar) error {
	if _, err := parseRepo(s.FullName); err != nil {
		return err
	}
	if _, err := m.GH.DoJSON(ctx, http.MethodDelete, "/user/starred/"+s.FullName, nil, nil, nil); err != nil {
		return starPermission(err, "修改")
	}
	m.starsMu.Lock()
	defer m.starsMu.Unlock()
	return m.Store.DeleteGitHubStar(s.RepoID)
}

// ---------------------------------------------------------------- GitHub Lists (one-way import)

// StarList is one of the user's GitHub star lists. Repos holds only the first few repositories
// when it comes from FetchLists.
type StarList struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Count int        `json:"count"`
	Repos []ListRepo `json:"repos"`
}

type ListRepo struct {
	RepoID   int64  `json:"repo_id"`
	FullName string `json:"full_name"`
}

type gqlListItems struct {
	TotalCount int `json:"totalCount"`
	Nodes      []*struct {
		DatabaseID    int64  `json:"databaseId"`
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"nodes"`
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
}

func (it gqlListItems) repos() []ListRepo {
	out := []ListRepo{}
	for _, n := range it.Nodes {
		if n != nil && n.DatabaseID != 0 {
			out = append(out, ListRepo{RepoID: n.DatabaseID, FullName: n.NameWithOwner})
		}
	}
	return out
}

// listFetches bounds how many lists are read from GitHub at once.
const listFetches = 4

// GitHub gives up on a GraphQL query after about 10 seconds and answers 502, and resolving list
// items is slow. So the repositories of all lists are never asked for in one query: the overview
// takes a few per list, and the import reads each chosen list on its own.
const (
	listsQuery     = `query { viewer { lists(first: 100) { nodes { id name items(first: 6) { totalCount nodes { ... on Repository { databaseId nameWithOwner } } } } } } }`
	listItemsQuery = `query($id: ID!, $after: String) { node(id: $id) { ... on UserList { items(first: 100, after: $after) { nodes { ... on Repository { databaseId nameWithOwner } } pageInfo { hasNextPage endCursor } } } } }`
)

// listsGraphQL runs a read-only query, trying again when GitHub timed out.
func (m *Module) listsGraphQL(ctx context.Context, query string, vars map[string]any, out any) (string, error) {
	for try := 1; ; try++ {
		partial, err := m.GH.GraphQL(ctx, query, vars, out)
		var ae *APIError
		if err == nil || try == 3 || !errors.As(err, &ae) || ae.Status < 502 || ae.Status > 504 {
			return partial, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(try) * 300 * time.Millisecond):
		}
	}
}

// FetchLists reads every star list with its size and first few repositories.
func (m *Module) FetchLists(ctx context.Context) ([]StarList, error) {
	var data struct {
		Viewer *struct {
			Lists struct {
				Nodes []struct {
					ID    string       `json:"id"`
					Name  string       `json:"name"`
					Items gqlListItems `json:"items"`
				} `json:"nodes"`
			} `json:"lists"`
		} `json:"viewer"`
	}
	partial, err := m.listsGraphQL(ctx, listsQuery, nil, &data)
	if err != nil {
		return nil, err
	}
	if data.Viewer == nil {
		return nil, fmt.Errorf("GitHub GraphQL：%s", partial)
	}
	out := []StarList{}
	for _, n := range data.Viewer.Lists.Nodes {
		out = append(out, StarList{ID: n.ID, Name: n.Name, Count: n.Items.TotalCount, Repos: n.Items.repos()})
	}
	return out, nil
}

// fetchListRepos reads every repository of one star list.
func (m *Module) fetchListRepos(ctx context.Context, id string) ([]ListRepo, error) {
	var out []ListRepo
	vars := map[string]any{"id": id}
	for {
		var data struct {
			Node *struct {
				Items gqlListItems `json:"items"`
			} `json:"node"`
		}
		partial, err := m.listsGraphQL(ctx, listItemsQuery, vars, &data)
		if err != nil {
			return nil, err
		}
		if data.Node == nil {
			return nil, fmt.Errorf("GitHub GraphQL：%s", partial)
		}
		out = append(out, data.Node.Items.repos()...)
		page := data.Node.Items.PageInfo
		if !page.HasNextPage {
			return out, nil
		}
		vars["after"] = page.EndCursor
	}
}

// fetchChosenLists reads the lists with the given IDs completely.
func (m *Module) fetchChosenLists(ctx context.Context, ids []string) ([]StarList, error) {
	all, err := m.FetchLists(ctx)
	if err != nil {
		return nil, err
	}
	var out []StarList
	for _, l := range all {
		if slices.Contains(ids, l.ID) {
			out = append(out, l)
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(listFetches)
	for i := range out {
		g.Go(func() error {
			repos, err := m.fetchListRepos(gctx, out[i].ID)
			if err != nil {
				return fmt.Errorf("读取列表「%s」失败：%w", out[i].Name, err)
			}
			out[i].Repos = repos
			return nil
		})
	}
	return out, g.Wait()
}

// editTags applies one tag change to many repositories and returns how many changed.
func (m *Module) editTags(repos []ListRepo, add, remove []string) (int, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	drop := map[string]bool{}
	for _, t := range NormalizeGitHubTags(remove) {
		drop[strings.ToLower(t)] = true
	}
	n := 0
	for _, r := range repos {
		cur, err := m.Store.GetGitHubStarMeta(GitHubStarSyncID(r.RepoID))
		if errors.Is(err, ErrNotFound) {
			cur = &GitHubStarMeta{RepoID: r.RepoID}
		} else if err != nil {
			return n, err
		}
		var tags []string
		for _, t := range cur.Tags {
			if !drop[strings.ToLower(t)] {
				tags = append(tags, t)
			}
		}
		tags = NormalizeGitHubTags(append(tags, add...))
		if strings.Join(tags, ",") == strings.Join(cur.Tags, ",") {
			continue
		}
		cur.Tags = tags
		if r.FullName != "" {
			cur.FullName = r.FullName
		}
		if _, err := m.Store.SaveGitHubStarMeta(*cur); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
