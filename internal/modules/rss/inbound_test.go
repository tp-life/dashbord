package rss

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func pushReq(t *testing.T, h http.Handler, slug, tok, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/inbound/v1/feeds/"+slug+"/items", strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestInboundPush(t *testing.T) {
	st := openStore(t)
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)

	feed, err := st.CreatePushFeed("ai-daily", "AI 每日要闻", "资讯")
	if err != nil {
		t.Fatal(err)
	}
	if feed.FullText != store.FullTextNever {
		t.Fatalf("push feed must never extract full text, got %q", feed.FullText)
	}
	if _, err := st.CreatePushFeed("Bad Slug", "", ""); err == nil {
		t.Fatal("invalid slug accepted")
	}
	_, own, _ := st.CreateAPIToken("daily job", []string{"inbound:ai-daily"})
	_, other, _ := st.CreateAPIToken("other", []string{"inbound:weekly"})
	_, wild, _ := st.CreateAPIToken("all", []string{"inbound:*"})

	body := `{"items":[{"external_id":"2026-12-14","title":"AI 每日要闻 · 12-14","content":"## 要点\n\n- 第一条 <script>alert(1)</script>\n\n[原文](https://example.com/a)","published_at":"2026-12-14T08:00:00+08:00"}]}`

	if rec := pushReq(t, r, "ai-daily", "", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := pushReq(t, r, "ai-daily", "dbt_notatoken", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", rec.Code)
	}
	if rec := pushReq(t, r, "ai-daily", other, body); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong scope: %d", rec.Code)
	}
	if rec := pushReq(t, r, "missing", wild, body); rec.Code != http.StatusNotFound {
		t.Fatalf("missing feed: %d", rec.Code)
	}

	rec := pushReq(t, r, "ai-daily", own, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("push: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Results []store.PushResult `json:"results"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Results) != 1 || !out.Results[0].Created {
		t.Fatalf("unexpected results %+v", out.Results)
	}
	a, err := st.GetRSSArticle(out.Results[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Content, "<h2") || strings.Contains(a.Content, "<script") || !strings.Contains(a.Content, `href="https://example.com/a"`) {
		t.Fatalf("content not rendered/sanitized: %s", a.Content)
	}
	if a.Summary == "" || a.FeedKind != store.FeedKindPush || a.Title != "AI 每日要闻 · 12-14" {
		t.Fatalf("unexpected article %+v", a)
	}

	// Re-pushing the same external id updates in place and keeps the read state.
	tr := true
	_ = st.SetRSSArticleFlags(a.ID, &tr, nil, nil)
	body2 := strings.Replace(body, "第一条", "更新后的第一条", 1)
	rec = pushReq(t, r, "ai-daily", wild, body2)
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out.Results[0].Created || !out.Results[0].Changed || out.Results[0].ID != a.ID {
		t.Fatalf("re-push: %d %+v", rec.Code, out.Results)
	}
	a2, _ := st.GetRSSArticle(a.ID)
	if !a2.Read || !strings.Contains(a2.Content, "更新后的第一条") {
		t.Fatalf("re-push lost state or content: read=%v %s", a2.Read, a2.Content)
	}

	// Single item at the top level, plain text format.
	rec = pushReq(t, r, "ai-daily", own, `{"external_id":"t1","title":"纯文本","content":"a < b\n\n第二段","content_format":"text"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("text push: %d %s", rec.Code, rec.Body.String())
	}
	arts, _ := st.ListRSSArticles(store.RSSFilter{FeedID: feed.ID})
	if len(arts) != 2 {
		t.Fatalf("expected 2 articles, got %d", len(arts))
	}

	// Validation errors.
	for _, bad := range []string{`{"items":[{"title":"no id"}]}`, `{"items":[{"external_id":"x"}]}`, `{"items":[{"external_id":"x","title":"t","content_format":"pdf"}]}`, `{"items":[{"external_id":"x","title":"t","url":"javascript:alert(1)"}]}`, `{}`} {
		if rec := pushReq(t, r, "ai-daily", own, bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, rec.Code)
		}
	}

	// Revoked tokens stop working.
	toks, _ := st.ListAPITokens()
	for _, tk := range toks {
		_ = st.DeleteAPIToken(tk.ID)
	}
	if rec := pushReq(t, r, "ai-daily", own, body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", rec.Code)
	}

	// Deleting a pushed article.
	if err := st.DeletePushItem(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetRSSArticle(a.ID); err == nil {
		t.Fatal("article still there after delete")
	}
}

// HTMLToMarkdown keeps formatting and leaves local collect file URLs relative.
func TestHTMLToMarkdownForCollect(t *testing.T) {
	m := New(openStore(t))
	md := m.HTMLToMarkdown(`<p><b>粗体</b> 和 <a href="/rel">相对链接</a></p><ul><li>一</li><li>二</li></ul><pre><code class="language-go">fmt.Println(1)</code></pre><img src="/api/collect/blobs/abc">`, "https://e.com/post")
	for _, want := range []string{"**粗体**", "[相对链接](https://e.com/rel)", "- 一", "```go", "fmt.Println(1)"} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing %q in:\n%s", want, md)
		}
	}
	md = m.HTMLToMarkdown(`<p>x</p><img src="/api/collect/blobs/abc" alt="图">`, "")
	if !strings.Contains(md, "](/api/collect/blobs/abc)") {
		t.Fatalf("local image lost:\n%s", md)
	}
}
