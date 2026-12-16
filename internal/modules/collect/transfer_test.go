package collect

import (
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/store"
)

const sampleBookmarks = `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">
<TITLE>Bookmarks</TITLE><H1>Bookmarks</H1>
<DL><p>
    <DT><H3 ADD_DATE="1" PERSONAL_TOOLBAR_FOLDER="true">书签栏</H3>
    <DL><p>
        <DT><A HREF="https://go.dev/?utm_source=x&amp;a=1" ADD_DATE="1600000000" TAGS="lang,工具">Go &amp; friends</A>
        <DD>官方网站 &lt;3
        <DT><H3>开发</H3>
        <DL><p>
            <DT><H3>前端</H3>
            <DL><p>
                <DT><A HREF="https://react.dev/" ADD_DATE="1600000001000">React &amp;lt;b&amp;gt;</A>
                <DT><A HREF="javascript:alert(1)">小工具</A>
            </DL><p>
            <DT><A HREF="https://www.go.dev/?a=1">Go 重复</A>
        </DL><p>
        <DT><A HREF="https://have.dev/x">已有</A>
        <DT><A HREF="https://bin.dev/x">删过</A>
    </DL><p>
</DL><p>`

func TestImportExportBookmarks(t *testing.T) {
	m, h := newTestModule(t, nil)
	for _, u := range []string{"https://have.dev/x/", "https://bin.dev/x"} {
		it, _, err := m.st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: u, Title: "原标题"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(u, "bin") {
			_ = m.st.DeleteCollectItem(it.ID)
		}
	}
	want := map[string]float64{"total": 6, "imported": 2, "duplicates": 2, "trashed": 1, "invalid": 1}
	check := func(out map[string]any) {
		t.Helper()
		for k, n := range want {
			if out["result"].(map[string]any)[k] != n {
				t.Fatalf("%s: got %v want %v", k, out["result"], want)
			}
		}
	}
	prev := callAPI(t, h, "POST", "/collect/import?preview=1&folders=1", sampleBookmarks, 200)
	check(prev)
	if f := prev["folders"].([]any); len(f) != 2 {
		t.Fatalf("folders: %v", f)
	}
	if c, _ := m.st.CountCollect(); c.All != 1 {
		t.Fatal("preview wrote items")
	}
	check(callAPI(t, h, "POST", "/collect/import?folders=1", sampleBookmarks, 200))

	names := map[string]string{}
	tags, _ := m.st.ListCollectTags()
	for _, tg := range tags {
		names[tg.ID] = tg.Name
	}
	for q, w := range map[string]struct {
		title string
		unix  int64
		note  string
		tags  int
	}{
		// The duplicate in 开发 adds that folder as a tag: lang, 工具, 开发.
		"site:go.dev":    {"Go & friends", 1600000000, "官方网站 <3", 3},
		"site:react.dev": {"React &lt;b&gt;", 1600000001, "", 2},
		"site:have.dev":  {"原标题", 0, "", 0},
	} {
		var f store.CollectFilter
		store.ParseCollectQuery(q, &f)
		res, _, _ := m.st.ListCollectItems(f)
		if len(res) != 1 || res[0].Title != w.title || res[0].Note != w.note || len(res[0].TagIDs) != w.tags || (w.unix > 0 && res[0].CreatedAt.Unix() != w.unix) {
			t.Fatalf("%s: %+v (%v)", q, res, names)
		}
	}
	if res, _, _ := m.st.ListCollectItems(store.CollectFilter{Q: "friends"}); len(res) != 1 {
		t.Fatal("imported item not searchable")
	}

	// The exported file imports into an empty panel with the same content.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/collect/export?format=html", nil))
	m2, h2 := newTestModule(t, nil)
	out := callAPI(t, h2, "POST", "/collect/import", rec.Body.String(), 200)
	if out["result"].(map[string]any)["imported"] != 3.0 {
		t.Fatalf("reimport: %v\n%s", out, rec.Body.String())
	}
	if res, _, _ := m2.st.ListCollectItems(store.CollectFilter{Q: "friends"}); len(res) != 1 || len(res[0].TagIDs) != 3 || res[0].Note != "官方网站 <3" || res[0].CreatedAt.Unix() != 1600000000 {
		t.Fatalf("round trip: %+v", res)
	}
	js := callAPI(t, h, "GET", "/collect/export?format=json", "", 200)
	if js["format"] != "dashbord-collect" || len(js["items"].([]any)) != 3 {
		t.Fatalf("json export: %v", js)
	}
	callAPI(t, h, "GET", "/collect/export", "", 400)
	callAPI(t, h, "POST", "/collect/import", "not a bookmark file", 400)
}
