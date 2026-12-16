package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/internal/ghkit"
	"dashbord/internal/store"
)

// fakeGitHub is a minimal GitHub API: a star list, one notification and canned GraphQL answers.
type fakeGitHub struct {
	slowLists  int // how many list reads fail with 502 first
	login      string
	stars      int // repositories 1..stars are starred, the highest ID is the newest star
	failPage   int
	notModOK   bool
	failGQL    bool
	failNotifs bool
	denyStar   bool
	writes     []string
}

func (f *fakeGitHub) repo(id int) map[string]any {
	return map[string]any{"id": id, "node_id": fmt.Sprintf("R_%d", id), "full_name": fmt.Sprintf("org/repo%d", id), "stargazers_count": id, "pushed_at": "2026-12-01T00:00:00Z"}
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
	}
	out := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.Method != http.MethodGet && r.URL.Path != "/graphql" {
		body, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, r.Method+" "+r.URL.Path+" "+string(body))
	}
	switch {
	case r.URL.Path == "/user":
		out(map[string]string{"login": f.login})
	case r.URL.Path == "/user/starred":
		if r.Header.Get("Accept") != "application/vnd.github.star+json" {
			fail(400, "missing media type")
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page == f.failPage {
			fail(502, "bad gateway")
			return
		}
		items := []any{}
		for id := f.stars - (page-1)*100; id > 0 && len(items) < 100; id-- {
			items = append(items, map[string]any{"starred_at": time.Unix(int64(id), 0).UTC(), "repo": f.repo(id)})
		}
		out(items)
	case strings.HasPrefix(r.URL.Path, "/user/starred/"):
		if f.denyStar {
			fail(403, "Resource not accessible by personal access token")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/repos/org/new":
		out(map[string]any{"id": 9999, "node_id": "R_9999", "full_name": "org/new"})
	case r.URL.Path == "/notifications" && r.Method == http.MethodGet:
		if f.failNotifs {
			fail(500, "down")
			return
		}
		w.Header().Set("X-Poll-Interval", "900")
		w.Header().Set("Last-Modified", "Mon, 07 Dec 2026 00:00:00 GMT")
		if r.Header.Get("If-Modified-Since") != "" && f.notModOK {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`[{"id":"1","unread":true,"reason":"mention","updated_at":"2026-12-07T01:00:00Z","subject":{"title":"Fix race","type":"PullRequest","url":"https://api.github.com/repos/org/app/pulls/12"},"repository":{"full_name":"org/app","html_url":"https://github.com/org/app"}}]`))
	case strings.HasPrefix(r.URL.Path, "/notifications"):
		w.WriteHeader(http.StatusResetContent)
	case r.URL.Path == "/graphql":
		if f.failGQL {
			fail(502, "bad gateway")
			return
		}
		raw, _ := io.ReadAll(r.Body)
		q := string(raw)
		pub := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
		switch {
		case strings.Contains(q, "review-requested"):
			pr := func(id, dec, ci string) string {
				return fmt.Sprintf(`{"id":%q,"number":7,"title":"T","url":"https://github.com/org/app/pull/7","updatedAt":"2026-12-07T01:00:00Z","reviewDecision":%q,"author":{"login":"bob"},"repository":{"nameWithOwner":"org/app"},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":%q}}}]}}`, id, dec, ci)
			}
			fmt.Fprintf(w, `{"data":{"review":{"nodes":[%s,null]},"mine":{"nodes":[%s,%s]}},"errors":[{"message":"one org needs SSO"}]}`, pr("A", "REVIEW_REQUIRED", "SUCCESS"), pr("B", "", "FAILURE"), pr("C", "", "PENDING"))
		case strings.Contains(q, "nodes(ids"):
			fmt.Fprintf(w, `{"data":{"nodes":[{"nameWithOwner":"org/repo1","latestRelease":{"id":"L1","tagName":"v1","name":"","url":"u","description":"notes","publishedAt":%q}},{"nameWithOwner":"org/repo2","latestRelease":{"id":"L2","tagName":"v0","publishedAt":"2020-01-01T00:00:00Z"}},null]}}`, pub)
		case strings.Contains(q, "viewer"):
			_, _ = w.Write([]byte(`{"data":{"viewer":{"lists":{"nodes":[{"id":"UL1","name":"Go, tools","items":{"totalCount":2,"nodes":[{"databaseId":1,"nameWithOwner":"org/repo1"}]}},{"id":"UL2","name":"Other","items":{"totalCount":1,"nodes":[{"databaseId":3,"nameWithOwner":"org/repo3"}]}}]}}}}`))
		case strings.Contains(q, "UserList"):
			if f.slowLists > 0 { // GitHub answers 502 when a query takes too long
				f.slowLists--
				fail(502, "")
				return
			}
			switch {
			case strings.Contains(q, `"UL2"`):
				fail(500, "a list that was not chosen must not be read")
			case strings.Contains(q, `"after":"c1"`):
				_, _ = w.Write([]byte(`{"data":{"node":{"items":{"nodes":[{"databaseId":2,"nameWithOwner":"org/repo2"}],"pageInfo":{"hasNextPage":false}}}}}`))
			default:
				_, _ = w.Write([]byte(`{"data":{"node":{"items":{"nodes":[{"databaseId":1,"nameWithOwner":"org/repo1"}],"pageInfo":{"hasNextPage":true,"endCursor":"c1"}}}}}`))
			}
		}
	default:
		fail(404, "Not Found")
	}
}

func setup(t *testing.T) (*Module, *fakeGitHub, http.Handler) {
	t.Helper()
	f := &fakeGitHub{login: "me", notModOK: true}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	st, err := store.Open(t.TempDir()+"/t.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New(st, nil, nil)
	auth := ghkit.NewAuth(st)
	auth.Fixed = "fake"
	m.GH = ghkit.NewClient(auth)
	m.GH.Base = srv.URL
	r := chi.NewRouter()
	m.Mount(r)
	return m, f, r
}

func call(t *testing.T, h http.Handler, method, path, body string, out any) int {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v (%s)", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

func find(s *InboxSnapshot, id string) *InboxItem {
	for i := range s.Items {
		if s.Items[i].ID == id {
			return &s.Items[i]
		}
	}
	return nil
}

func TestInbox(t *testing.T) {
	m, f, h := setup(t)
	ctx := context.Background()
	f.stars = 2
	if err := m.SyncStars(ctx, false); err != nil {
		t.Fatal(err)
	}
	s := m.RefreshInbox(ctx, false)
	if len(s.Failed) != 0 || s.UnreadNotifs != 1 || s.ReviewCount != 1 || s.MyPRCount != 2 || s.NewReleases != 1 || s.PollInterval != 900 {
		t.Fatalf("snapshot: %+v", s)
	}
	if n := find(s, "1"); !n.Action || n.URL != "https://github.com/org/app/pull/12" {
		t.Fatalf("notification: %+v", n)
	}
	if b, c := find(s, "my_pr:B"), find(s, "my_pr:C"); b.CIState != "failure" || !b.Action || c.CIState != "pending" || c.Action {
		t.Fatalf("PR state: %+v %+v", b, c)
	}

	// Marked read must survive a poll answered with 304.
	if code := call(t, h, "POST", "/github/notifications/1/read", "", nil); code != 200 {
		t.Fatalf("mark read: %d", code)
	}
	s = m.RefreshInbox(ctx, false)
	if s.UnreadNotifs != 0 || find(s, "1") == nil || find(s, "1").Action {
		t.Fatalf("read state lost after 304: %+v", find(s, "1"))
	}

	// A failing part keeps its items, and says so.
	f.failGQL, f.failNotifs = true, true
	s = m.RefreshInbox(ctx, true)
	if len(s.Items) != 5 || s.ReviewCount != 1 || s.NewReleases != 1 || s.Failed["review"] == "" || s.Failed["release"] == "" || s.Failed["notification"] == "" {
		t.Fatalf("failed refresh lost data: %+v", s)
	}
	f.failGQL, f.failNotifs, f.notModOK = false, false, false
	m.RefreshInbox(ctx, false)

	if code := call(t, h, "POST", "/github/read-all", "", nil); code != 200 {
		t.Fatalf("read all: %d", code)
	}
	if last := f.writes[len(f.writes)-1]; !strings.HasPrefix(last, "PUT /notifications ") || !strings.Contains(last, "last_read_at") {
		t.Fatalf("read all request: %s", last)
	}
	if s = m.cachedInbox(); s.UnreadNotifs != 0 || s.NewReleases != 0 {
		t.Fatalf("read all: %+v", s)
	}
	if s = m.RefreshInbox(ctx, true); s.NewReleases != 0 {
		t.Fatal("seen release is unread again")
	}

	// Missing credentials keep the cached items too.
	m.GH.Auth.Fixed = ""
	m.GH.Auth.GHToken = nil
	if s = m.RefreshInbox(ctx, true); s.Error == "" || len(s.Items) == 0 || len(m.cachedInbox().Items) == 0 {
		t.Fatalf("no credentials: %+v", s)
	}
}

func TestStarSync(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	count := func() int {
		l, err := m.Store.ListGitHubStars()
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}
	f.stars = 250
	if err := m.SyncStars(ctx, false); err != nil || count() != 250 {
		t.Fatalf("first sync: %v, %d", err, count())
	}
	// A page failing halfway leaves the list alone.
	f.failPage = 3
	if err := m.SyncStars(ctx, true); err == nil || count() != 250 || m.starsState().Error == "" {
		t.Fatalf("partial sync: %v, %d", err, count())
	}
	// The quick check only needs page 1 and picks up new stars.
	f.stars = 260
	if err := m.SyncStars(ctx, false); err != nil || count() != 260 {
		t.Fatalf("quick sync: %v, %d", err, count())
	}
	// More than a page of new stars cannot be covered by the quick check.
	f.stars, f.failPage = 450, 0
	if err := m.SyncStars(ctx, false); err != nil || count() != 450 {
		t.Fatalf("large gap: %v, %d", err, count())
	}
	f.login, f.stars = "other", 3
	if err := m.SyncStars(ctx, false); err != nil || count() != 3 || m.starsState().Login != "other" {
		t.Fatalf("account switch: %v, %d", err, count())
	}
}

func TestStarEditing(t *testing.T) {
	m, f, h := setup(t)
	f.stars = 3
	var list struct {
		Items []store.GitHubStar
		Meta  []store.GitHubStarMeta
	}
	call(t, h, "GET", "/github/stars", "", &list)
	if len(list.Items) != 3 {
		t.Fatalf("stars: %+v", list)
	}
	var res struct{ Changed, Done int }
	call(t, h, "POST", "/github/stars/tags", `{"repo_ids":[1,2,77],"add":["Go"," go ","a,b"]}`, &res)
	if res.Changed != 2 {
		t.Fatalf("tags changed %d", res.Changed)
	}
	call(t, h, "PUT", "/github/stars/1/meta", `{"tags":["Go"],"note":" hi ","watch":true}`, nil)
	var lists struct{ Items []StarList }
	call(t, h, "GET", "/github/lists", "", &lists)
	if len(lists.Items) != 2 || lists.Items[0].Count != 2 || len(lists.Items[0].Repos) != 1 {
		t.Fatalf("lists: %+v", lists)
	}
	f.slowLists = 1
	call(t, h, "POST", "/github/lists/import", `{"ids":["UL1"]}`, &res)
	if res.Changed != 2 {
		t.Fatalf("list import changed %d", res.Changed)
	}
	call(t, h, "GET", "/github/stars", "", &list)
	if got := fmt.Sprint(list.Meta); got != "[{1 org/repo1 [Go Go tools] hi true} {2 org/repo2 [Go Go tools a b]  false}]" {
		t.Fatalf("meta: %s", got)
	}

	// Unstar keeps the metadata; a refused request keeps the star and explains the permission.
	f.denyStar = true
	var un struct {
		Done   int
		Failed []struct{ Error string }
	}
	call(t, h, "POST", "/github/stars/unstar", `{"repo_ids":[1]}`, &un)
	if un.Done != 0 || len(un.Failed) != 1 || !strings.Contains(un.Failed[0].Error, "Starring") {
		t.Fatalf("denied unstar: %+v", un)
	}
	f.denyStar = false
	call(t, h, "POST", "/github/stars/unstar", `{"repo_ids":[1]}`, &un)
	call(t, h, "GET", "/github/stars", "", &list)
	if un.Done != 1 || len(list.Items) != 2 || len(list.Meta) != 2 {
		t.Fatalf("unstar: %+v %+v", un, list)
	}
	if code := call(t, h, "POST", "/github/stars", `{"repo":"https://github.com/org/new/tree/main"}`, nil); code != 200 {
		t.Fatalf("star: %d", code)
	}
	if last := f.writes[len(f.writes)-1]; !strings.HasPrefix(last, "PUT /user/starred/org/new") {
		t.Fatalf("star request: %s", last)
	}
	// Clearing everything removes the row.
	call(t, h, "PUT", "/github/stars/1/meta", `{}`, nil)
	if metas, _ := m.Store.ListGitHubStarMeta(); len(metas) != 1 {
		t.Fatalf("empty metadata kept: %+v", metas)
	}
}

func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{
		"a/b": "a/b", "https://github.com/a/b.git": "a/b", "git@github.com:a/b.git": "a/b", "github.com/a/b/issues?q=1": "a/b",
		"a": "", "a/..": "", "https://evil.com/a/b": "", "../x": "", "a/b c": "",
	} {
		if got, err := parseRepo(in); got != want || (want == "") != (err != nil) {
			t.Errorf("parseRepo(%q) = %q, %v", in, got, err)
		}
	}
}
