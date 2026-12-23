// Package contracts_test checks business modules talking to each other only through their contract
// packages, registered on a real kernel App the way the flagship registers them
// (docs/plans/service-registry-architecture.md Phase 1: notes ↔ rss, notes.purged → warnings).
package contracts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/notes"
	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/rss"
	rsscontract "dashbord/modules/rss/contract"
	"dashbord/modules/warnings"
)

type env struct {
	app *workbench.App
	nm  *notes.Module
	rm  *rss.Module
	wm  *warnings.Module
	r   chi.Router
}

func newEnv(t *testing.T) env {
	t.Helper()
	app, h := moduletest.NewHost(t, "notes", workbench.WithFeatures(
		features.Feature{ID: "notes", Title: "笔记", DefaultEnabled: true},
		features.Feature{ID: "rss", Title: "阅读", DefaultEnabled: true},
	))
	wb := h.Store()
	e := env{app: app, nm: notes.New(wb, t.TempDir()), rm: rss.New(wb), wm: warnings.New(wb), r: chi.NewRouter()}
	if err := app.Register(e.nm, e.rm, e.wm); err != nil {
		t.Fatalf("register: %v", err)
	}
	for _, m := range []module.Module{e.nm, e.rm, e.wm} {
		m.(interface{ Mount(chi.Router) }).Mount(e.r)
	}
	return e
}

func (e env) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.r.ServeHTTP(rec, req)
	return rec
}

// Registering through host.Registrar publishes every contract capability and leaves a topology
// without dangling consumers, extension points or event subscriptions.
func TestRegistrarPublishesContracts(t *testing.T) {
	e := newEnv(t)
	b := e.app.Broker()
	for _, id := range []string{
		notescontract.CreateV1.ID, notescontract.AppendV1.ID, notescontract.AppendDailyV1.ID,
		notescontract.SearchV1.ID, notescontract.ListV1.ID, notescontract.GetMarkdownV1.ID,
		rsscontract.ExtractPageV1.ID, rsscontract.ExtractHTMLV1.ID, rsscontract.HTMLToMarkdownV1.ID,
		rsscontract.SanitizeHTMLV1.ID, rsscontract.ArticleMarkdownV1.ID, rsscontract.ListArticlesV1.ID,
	} {
		if !broker.Available(b, id) {
			t.Errorf("%s not available after Register", id)
		}
	}
	if problems := e.app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
}

// rss saves an article as a note through notes.create.v1, and notes converts HTML through
// rss.html_to_markdown.v1: both directions run over the broker.
func TestRSSSavesArticleThroughNotesContract(t *testing.T) {
	e := newEnv(t)
	st := e.rm.Store()
	feed, err := st.CreateRSSFeed(rss.RSSFeed{Kind: rss.FeedKindRSS, URL: "https://example.com/feed.xml", Title: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	arts, err := st.UpsertRSSArticles(feed.ID, []rss.RSSArticle{{
		GUID: "a1", URL: "https://example.com/a1", Title: "契约之路", Content: "<p>模块只经<strong>契约</strong>通信。</p>", SortAt: time.Now().UTC(),
	}})
	if err != nil || len(arts) != 1 {
		t.Fatalf("seed article: %v (%d)", err, len(arts))
	}

	rec := e.do(t, http.MethodPost, "/rss/articles/"+arts[0].ID+"/to-note", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("to-note: %d %s", rec.Code, rec.Body.String())
	}
	var created rss.CreatedNote
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("to-note body %s: %v", rec.Body.String(), err)
	}
	n, err := e.nm.Store().GetNote(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Title != "契约之路" || !strings.Contains(n.Content, "**契约**") || !strings.Contains(n.Content, "https://example.com/a1") {
		t.Fatalf("note = %q / %q", n.Title, n.Content)
	}

	// notes.create.v1 with HTML only: notes asks rss to convert it.
	res, err := notescontract.CreateV1.Invoke(context.Background(), e.app.Broker(), "collect", notescontract.CreateReq{
		Title: "HTML 摘录", HTML: `<p>见 <a href="/docs">文档</a></p>`, SourceURL: "https://example.com/page",
	})
	if err != nil {
		t.Fatalf("create from html: %v", err)
	}
	if !strings.Contains(res.Content, "[文档](https://example.com/docs)") || !strings.Contains(res.Content, "> 来源：") {
		t.Fatalf("converted content = %q", res.Content)
	}
}

// With notes switched off on this device, rss reports "save as note" as unavailable instead of
// reaching into notes.
func TestRSSToNoteUnavailableWhenNotesOff(t *testing.T) {
	e := newEnv(t)
	if err := e.app.Features().Set("notes", false); err != nil {
		t.Fatal(err)
	}
	if notescontract.CreateV1.Available(e.app.Broker()) {
		t.Fatal("notes.create.v1 still available with notes off")
	}
	rec := e.do(t, http.MethodPost, "/rss/articles/missing/to-note", `{}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("to-note with notes off: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := notescontract.CreateV1.Invoke(context.Background(), e.app.Broker(), "rss", notescontract.CreateReq{Title: "x"}); !broker.IsUnavailable(err) {
		t.Fatalf("invoke with notes off: %v", err)
	}
}

// Purging a note publishes notes.purged; warnings (subscribed in its Register) turns the warnings
// quoting that note into manual ones.
func TestNotePurgeDetachesWarnings(t *testing.T) {
	e := newEnv(t)
	n, err := e.nm.Store().CreateNote(notes.Note{Title: "复盘", Content: "别再熬夜"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.wm.Store().CreateWarning(warnings.Warning{Text: "别再熬夜", SourceKind: warnings.WarningSourceNote, SourceNoteID: n.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.nm.Store().TrashNote(n.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(t, http.MethodDelete, "/notes/trash", ""); rec.Code != http.StatusOK {
		t.Fatalf("empty trash: %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		got, err := e.wm.Store().GetWarning(w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.SourceKind == warnings.WarningSourceManual {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("warning still sourced from purged note: %+v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
