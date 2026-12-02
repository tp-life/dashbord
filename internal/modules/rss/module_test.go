package rss

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

const rss2 = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel><title>示例博客</title><link>%BASE%/</link>
<item><title>短摘要</title><link>%BASE%/post/1</link><guid>p1</guid><pubDate>Mon, 30 Nov 2026 08:00:00 +0000</pubDate>
<description>只有一句话。</description><dc:creator>作者甲</dc:creator></item>
<item><title><![CDATA[全文 &amp; 图片]]></title><link>/post/2</link><pubDate>Sun, 29 Nov 2026 08:00:00 +0000</pubDate>
<content:encoded><![CDATA[<p onclick="x()">正文<script>alert(1)</script><img data-src="/img/a.png" src="data:image/gif;base64,R0lGOD"></p><a href="/rel">相对</a>]]></content:encoded>
<enclosure url="%BASE%/a.mp3" type="audio/mpeg" length="1"/></item>
</channel></rss>`

const page = `<!doctype html><html><head><title>文章</title>
<link rel="alternate" type="application/rss+xml" href="/feed.xml"></head>
<body><nav>导航 菜单</nav><article><h1>第一篇</h1>` +
	`<p>这是一段足够长的正文，用来让正文提取认为这里是文章主体。这是一段足够长的正文，用来让正文提取认为这里是文章主体。这是一段足够长的正文，用来让正文提取认为这里是文章主体。</p>` +
	`<p>第二段同样很长，包含更多的文字内容，保证可读性算法能选中这个节点作为正文。第二段同样很长，包含更多的文字内容，保证可读性算法能选中这个节点作为正文。</p>` +
	`<p>第三段继续补充内容，第三段继续补充内容，第三段继续补充内容，第三段继续补充内容，第三段继续补充内容。</p></article><footer>版权</footer></body></html>`

func testServer(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(strings.ReplaceAll(rss2, "%BASE%", srv.URL)))
		case "/", "/post/1":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSubscribeFetchAndFullText(t *testing.T) {
	st := openStore(t)
	srv := testServer(t)
	m := New(st)
	ctx := context.Background()

	// A web page resolves to its advertised feed.
	feed, err := m.Subscribe(ctx, subscribeReq{URL: srv.URL + "/", Folder: "技术"})
	if err != nil {
		t.Fatal(err)
	}
	if feed.URL != srv.URL+"/feed.xml" || feed.Title != "示例博客" {
		t.Fatalf("feed: %+v", feed)
	}
	if _, err := m.Subscribe(ctx, subscribeReq{URL: srv.URL + "/feed.xml"}); err != store.ErrFeedExists {
		t.Fatalf("duplicate: %v", err)
	}
	list, _ := st.ListRSSArticles(store.RSSFilter{})
	if len(list) != 2 {
		t.Fatalf("articles: %d", len(list))
	}
	var short, full store.RSSArticle
	for _, a := range list {
		if a.GUID == "p1" {
			short = a
		} else {
			full = a
		}
	}
	if short.Author != "作者甲" || full.Title != "全文 & 图片" || full.URL != srv.URL+"/post/2" || full.GUID != full.URL {
		t.Fatalf("normalize: %+v / %+v", short, full)
	}
	v, err := m.Article(ctx, full.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(v.Body, "script") || strings.Contains(v.Body, "onclick") || !strings.Contains(v.Body, `src="`+srv.URL+`/img/a.png"`) || !strings.Contains(v.Body, srv.URL+"/rel") {
		t.Fatalf("sanitize: %s", v.Body)
	}
	if v.Audio != srv.URL+"/a.mp3" {
		t.Fatalf("audio %q", v.Audio)
	}
	// The short entry is completed from its web page and cached.
	v, err = m.Article(ctx, short.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.FullText || !strings.Contains(v.Body, "第二段") || strings.Contains(v.Body, "导航") {
		t.Fatalf("full text: %v %s", v.FullError, v.Body)
	}

	// Conditional fetch: 304 is success without changes.
	f, _ := st.GetRSSFeed(feed.ID)
	f.ETag = `"v1"`
	if n, err := m.fetchFeed(ctx, f); err != nil || n != 0 {
		t.Fatalf("304: %v %d", err, n)
	}
}

func TestOPMLRoundTrip(t *testing.T) {
	in := `<?xml version="1.0"?><opml version="1.0"><head><title>x</title></head><body>
<outline text="技术"><outline text="A" type="rss" xmlUrl="https://a.example/feed"/></outline>
<outline text="B" title="B 博客" xmlUrl="https://b.example/rss" htmlUrl="https://b.example"/>
</body></opml>`
	feeds, err := parseOPML([]byte(in))
	if err != nil || len(feeds) != 2 || feeds[0].Folder != "技术" || feeds[1].Title != "B 博客" {
		t.Fatalf("%v %+v", err, feeds)
	}
	out, err := buildOPML([]store.RSSFeed{
		{Kind: store.FeedKindRSS, URL: "https://a.example/feed", Title: "A", Folder: "技术"},
		{Kind: store.FeedKindQiaomu, URL: "xnews", Title: "X"},
		{Kind: store.FeedKindRSS, URL: "https://b.example/rss", Title: "B"},
	})
	if err != nil {
		t.Fatal(err)
	}
	back, err := parseOPML(out)
	if err != nil || len(back) != 2 || back[0].Folder != "技术" || back[1].URL != "https://b.example/rss" {
		t.Fatalf("%v %+v\n%s", err, back, out)
	}
}

func TestCatalogAndHelpers(t *testing.T) {
	items, total, tags := searchCatalog("darknet", "播客", 5)
	if total != 1 || items[0].Kind != "podcast" || len(tags) == 0 {
		t.Fatalf("podcasts: %d %+v", total, items)
	}
	if items, _, _ := searchCatalog("阮一峰", "", 5); len(items) == 0 {
		t.Fatal("search by name")
	}
	if got := sanitizeHTML("第一段\n\n<第二段>", nil); got != "<p>第一段</p><p>&lt;第二段&gt;</p>" {
		t.Fatalf("plain text: %s", got)
	}
	base, _ := url.Parse("https://x.example/a/")
	if got := sanitizeHTML(`<iframe src="https://evil.example/"></iframe><iframe src="https://player.bilibili.com/player.html?bvid=1"></iframe><img src="a.png" srcset="b.png 2x">`, base); strings.Contains(got, "evil") || !strings.Contains(got, "bilibili") || !strings.Contains(got, "https://x.example/a/b.png 2x") {
		t.Fatalf("embeds: %s", got)
	}
	if backoff(3, 30*60e9) != 4*60*60e9 || backoff(10, 30*60e9) != maxBackoff {
		t.Fatal("backoff")
	}
}

func TestChatAndGenerate(t *testing.T) {
	st := openStore(t)
	feedSrv := testServer(t)
	var lastBody string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		lastBody = string(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"## 译文\\n\\n内容\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer llm.Close()
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: llm.URL, Model: "m", APIKey: "k"}, false); err != nil {
		t.Fatal(err)
	}
	m := New(st)
	m.AI = ai.New(st)
	if _, err := m.Subscribe(context.Background(), subscribeReq{URL: feedSrv.URL + "/feed.xml"}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListRSSArticles(store.RSSFilter{Query: "图片"})
	id := list[0].ID
	r := chi.NewRouter()
	m.Mount(r)

	req := httptest.NewRequest("POST", "/rss/articles/"+id+"/chat", strings.NewReader(`{"messages":[{"role":"user","content":"解释一下"}],"selection":"正文片段"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"delta"`) || !strings.Contains(rec.Body.String(), `"done":true`) {
		t.Fatalf("chat stream: %s", rec.Body.String())
	}
	if !strings.Contains(lastBody, `\u003carticle\u003e`) || !strings.Contains(lastBody, "正文片段") || !strings.Contains(lastBody, `全文 \u0026 图片`) {
		t.Fatalf("prompt: %s", lastBody)
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("POST", "/rss/articles/"+id+"/generate/translation", nil))
	if !strings.Contains(rec.Body.String(), `"done":true`) {
		t.Fatalf("generate: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/rss/articles/"+id+"/versions/translation", nil))
	if !strings.Contains(rec.Body.String(), `"source":"ai"`) || !strings.Contains(rec.Body.String(), "\\u003ch2\\u003e译文") {
		t.Fatalf("cached version: %s", rec.Body.String())
	}
	if md := htmlToMarkdown(`<h2>标题</h2><p>一段 <strong>加粗</strong> <a href="https://x.example/">链接</a></p><ul><li>甲</li></ul>`); md != "## 标题\n\n一段 **加粗** [链接](https://x.example/)\n\n- 甲" {
		t.Fatalf("markdown: %q", md)
	}
}

type fakeNotes struct{ parent, title, md string }

func (f *fakeNotes) CreateFromMarkdown(parent, title, md string) (*store.Note, error) {
	f.parent, f.title, f.md = parent, title, md
	return &store.Note{ID: "n1", ParentID: parent, Title: title, Content: md}, nil
}

func TestToNote(t *testing.T) {
	st := openStore(t)
	feedSrv := testServer(t)
	m := New(st)
	sink := &fakeNotes{}
	m.Notes = sink
	if _, err := m.Subscribe(context.Background(), subscribeReq{URL: feedSrv.URL + "/feed.xml"}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListRSSArticles(store.RSSFilter{Query: "图片"})
	id := list[0].ID
	r := chi.NewRouter()
	m.Mount(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("POST", "/rss/articles/"+id+"/to-note", strings.NewReader(`{"parent_id":"p1"}`)))
	if rec.Code != 200 || sink.parent != "p1" || sink.title != "全文 & 图片" {
		t.Fatalf("to-note: %d %s %+v", rec.Code, rec.Body.String(), sink)
	}
	if !strings.HasPrefix(sink.md, "> 来源：[示例博客]("+feedSrv.URL+"/post/2)") || !strings.Contains(sink.md, "![]("+feedSrv.URL+"/img/a.png)") {
		t.Fatalf("markdown: %q", sink.md)
	}

	// A missing translation falls back to the original.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/rss/articles/"+id+"/markdown?version=translation", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"original"`) {
		t.Fatalf("markdown fallback: %d %s", rec.Code, rec.Body.String())
	}
	_ = st.SaveRSSAI(id, "translation", "## 中文译文", "m")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/rss/articles/"+id+"/markdown?version=translation", nil))
	if !strings.Contains(rec.Body.String(), `"version":"translation"`) || !strings.Contains(rec.Body.String(), "## 中文译文") {
		t.Fatalf("markdown translation: %s", rec.Body.String())
	}
}

func TestFilterByRetentionAndFetchFeedSkipsExpired(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-40 * 24 * time.Hour)
	fresh := now.Add(-2 * time.Hour)

	filtered := filterByRetention([]store.RSSArticle{
		{GUID: "old", PublishedAt: &old},
		{GUID: "fresh", PublishedAt: &fresh},
		{GUID: "nodate"},
	}, 30*24*time.Hour)
	if len(filtered) != 2 || filtered[0].GUID != "fresh" || filtered[1].GUID != "nodate" {
		t.Fatalf("filterByRetention unexpected result: %+v", filtered)
	}

	// End-to-end check: fetchFeed does not re-insert expired articles after PruneRSS deletes them.
	st := openStore(t)
	feedXML := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Retention Feed</title><link>https://example.com/</link>
<item><title>Old Post</title><link>https://example.com/old</link><guid>old-1</guid><pubDate>` + old.Format(time.RFC1123Z) + `</pubDate><description>old body</description></item>
<item><title>Fresh Post</title><link>https://example.com/fresh</link><guid>fresh-1</guid><pubDate>` + fresh.Format(time.RFC1123Z) + `</pubDate><description>fresh body</description></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(feedXML))
	}))
	t.Cleanup(srv.Close)

	m := New(st)
	feed, err := st.CreateRSSFeed(store.RSSFeed{Kind: store.FeedKindRSS, URL: srv.URL + "/feed.xml", Title: "Retention Feed"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := m.fetchFeed(context.Background(), feed)
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 {
		t.Fatalf("expected only 1 fresh article added, got %d", added)
	}
	list, err := st.ListRSSArticles(store.RSSFilter{FeedID: feed.ID})
	if err != nil || len(list) != 1 || list[0].GUID != "fresh-1" {
		t.Fatalf("expected only fresh-1 stored, got err=%v list=%+v", err, list)
	}
}
