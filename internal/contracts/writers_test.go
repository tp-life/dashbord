package contracts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/books"
	"dashbord/modules/collect"
	"dashbord/modules/hot"
	"dashbord/modules/notes"
	"dashbord/modules/rss"
	rsscontract "dashbord/modules/rss/contract"
	"dashbord/modules/schedule"
	schedulecontract "dashbord/modules/schedule/contract"
)

// Phase 2A: modules that write notes, create todos or search 阅读 do it through contract
// capabilities after registering themselves (host.Registrar), with no host-side adapters.
type writersEnv struct {
	app *workbench.App
	nm  *notes.Module
	rm  *rss.Module
	sm  *schedule.Module
	r   chi.Router
}

func newWritersEnv(t *testing.T) writersEnv {
	t.Helper()
	app, h := moduletest.NewHost(t, "notes", workbench.WithFeatures(
		features.Feature{ID: "notes", Title: "笔记", DefaultEnabled: true},
		features.Feature{ID: "rss", Title: "阅读", DefaultEnabled: true},
		features.Feature{ID: "schedule", Title: "日程", DefaultEnabled: true},
		features.Feature{ID: "hot", Title: "热点", DefaultEnabled: true},
		features.Feature{ID: "collect", Title: "收藏", DefaultEnabled: true},
	))
	wb := h.Store()
	dir := t.TempDir()
	e := writersEnv{app: app, nm: notes.New(wb, dir), rm: rss.New(wb), sm: schedule.New(wb, nil, nil), r: chi.NewRouter()}
	mods := []module.Module{e.nm, e.rm, e.sm, hot.New(wb), books.New(wb, dir), collect.New(wb, dir)}
	if err := app.Register(mods...); err != nil {
		t.Fatalf("register: %v", err)
	}
	e.r.Route("/api", func(r chi.Router) {
		for _, m := range mods {
			m.Mount(r)
		}
	})
	return e
}

func (e writersEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.r.ServeHTTP(rec, req)
	return rec
}

func TestWritersRegisterWithoutDanglingTopology(t *testing.T) {
	e := newWritersEnv(t)
	for _, id := range []string{schedulecontract.CreateTodoV1.ID, rsscontract.ListArticlesV1.ID} {
		if !broker.Available(e.app.Broker(), id) {
			t.Errorf("%s not available after Register", id)
		}
	}
	if problems := e.app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
}

// hot saves a topic as a note (notes.create.v1) and as a read-later todo (schedule.create_todo.v1).
func TestHotWritesThroughContracts(t *testing.T) {
	e := newWritersEnv(t)
	rec := e.do(t, http.MethodPost, "/api/hot/to-note", `{"title":"Go 1.26 发布","url":"https://go.dev/blog","why":"更快","platforms":["HN"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("to-note: %d %s", rec.Code, rec.Body.String())
	}
	var n struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &n)
	got, err := e.nm.Store().GetNote(n.ID)
	if err != nil || got.Title != "Go 1.26 发布" || !strings.Contains(got.Content, "## 为什么火") {
		t.Fatalf("note %q: %+v %v", n.ID, got, err)
	}

	rec = e.do(t, http.MethodPost, "/api/hot/to-todo", `{"title":"Go 1.26 发布","url":"https://go.dev/blog"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("to-todo: %d %s", rec.Code, rec.Body.String())
	}
	var todo schedulecontract.Todo
	if err := json.Unmarshal(rec.Body.Bytes(), &todo); err != nil || todo.ID == "" {
		t.Fatalf("to-todo body %s: %v", rec.Body.String(), err)
	}
	if todo.Title != "稍后读：Go 1.26 发布" || todo.Description != "https://go.dev/blog" || !todo.AllDay || todo.RemindMinutes != schedule.NoReminder || todo.Repeat != schedule.RepeatNone {
		t.Fatalf("todo = %+v", todo)
	}
}

// With notes or schedule switched off, writers answer 409 module_disabled instead of failing.
func TestWritersReportDisabledTargets(t *testing.T) {
	e := newWritersEnv(t)
	for _, id := range []string{"notes", "schedule"} {
		if err := e.app.Features().Set(id, false); err != nil {
			t.Fatal(err)
		}
	}
	// 旧写入口已退役，即使客户端仍持有旧链接，也不能绕过宿主的笔记选择器写入。
	if rec := e.do(t, http.MethodPost, "/api/market/notes", `{"ref":"bn:spot:BTCUSDT","name":"BTC"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("旧行情写入口仍然生效 %d", rec.Code)
	}
	for _, c := range []struct{ path, body, module string }{
		{"/api/hot/to-note", `{"title":"x"}`, "notes"},
		{"/api/hot/to-todo", `{"title":"x"}`, "schedule"},
	} {
		rec := e.do(t, http.MethodPost, c.path, c.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"module":"`+c.module+`"`) {
			t.Errorf("%s with %s off: %d %s", c.path, c.module, rec.Code, rec.Body.String())
		}
	}
}

// rss.list_articles.v1 answers compiled callers with typed articles (market's news tab reads it).
func TestListArticlesTyped(t *testing.T) {
	e := newWritersEnv(t)
	st := e.rm.Store()
	feed, err := st.CreateRSSFeed(rss.RSSFeed{Kind: rss.FeedKindRSS, URL: "https://example.com/feed.xml", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRSSArticles(feed.ID, []rss.RSSArticle{{GUID: "a1", URL: "https://example.com/a1", Title: "比特币减半", Summary: "BTC"}}); err != nil {
		t.Fatal(err)
	}
	res, err := rsscontract.ListArticlesV1.Invoke(context.Background(), e.app.Broker(), "market", rsscontract.ListArticlesReq{Query: "比特币", IncludeFeeds: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Articles) != 1 || res.Articles[0].Title != "比特币减半" || res.Articles[0].FeedTitle != "Example" || len(res.Feeds) != 1 {
		t.Fatalf("list_articles = %+v", res)
	}
}

// 书架 follows the 阅读 switch (module.FeatureBinder), on the App and on the broker.
func TestBooksFollowsRSSSwitch(t *testing.T) {
	e := newWritersEnv(t)
	if got := e.app.FeatureOf("books"); got != "rss" {
		t.Fatalf("FeatureOf(books) = %q", got)
	}
	if !e.app.ModuleEnabled("books") {
		t.Fatal("books disabled with rss on")
	}
	if err := e.app.Features().Set("rss", false); err != nil {
		t.Fatal(err)
	}
	if e.app.ModuleEnabled("books") {
		t.Fatal("books still enabled with rss off")
	}
}
