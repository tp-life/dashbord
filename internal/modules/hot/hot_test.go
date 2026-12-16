package hot

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestCanonicalizeURLAndTitleSimilarity(t *testing.T) {
	u1 := CanonicalizeURL("https://www.github.com/etcd-io/raft/?utm_source=hn&ref=top#readme")
	u2 := CanonicalizeURL("http://m.github.com/etcd-io/raft")
	if u1 != u2 {
		t.Fatalf("expected same canonical URL, got %q vs %q", u1, u2)
	}

	simCN := TitleSimilarity("#某大厂宕机复盘# 数据库主从切换故障", "某大厂宕机复盘：数据库主从切换故障")
	if simCN < 0.7 {
		t.Fatalf("expected high CJK similarity, got %.3f", simCN)
	}
	simDiff := TitleSimilarity("Go 1.25 发布说明", "北京今日大风黄色预警")
	if simDiff > 0.1 {
		t.Fatalf("expected low similarity for unrelated Chinese titles, got %.3f", simDiff)
	}
	simEN := TitleSimilarity("PostgreSQL 18 Released with Async I/O", "PostgreSQL 18 Released Async I/O Support")
	if simEN < 0.6 {
		t.Fatalf("expected high EN similarity, got %.3f", simEN)
	}
}

// rank runs the whole pure pipeline.
func rank(in clusterInput) []ClusterView {
	if in.Now.IsZero() {
		in.Now = time.Now()
	}
	groups := groupItems(in.Items, in.Merges)
	assignClusterIDs(groups)
	return rankClusters(groups, in)
}

func item(id, source, title, link string, rank int, firstAgo, now int64) store.HotItem {
	return store.HotItem{ID: id, Source: source, Title: title, URL: link, CanonicalURL: CanonicalizeURL(link), FirstSeen: now - firstAgo, LastSeen: now, LastRank: rank}
}

func TestRankClusters(t *testing.T) {
	nowU := time.Now().Unix()
	gh := "https://github.com/org/db2"
	a1 := item("a1", "hackernews", "OpenDB 2.0 Storage Engine Rewrite", gh, 2, 7200, nowU)
	out := rank(clusterInput{
		Items: []store.HotItem{
			a1,
			item("a2", "v2ex", "OpenDB 2.0 存储引擎重写", gh, 1, 1200, nowU),
			item("b1", "weibo", "广告推广内容", "https://weibo.com/ad", 1, 300, nowU),
			item("c1", "zhihu", "并发编程实战", "https://zhihu.com/q/1", 10, 600, nowU),
		},
		Samples: map[string][]store.HotSample{"a1": {{ItemID: "a1", TS: nowU - 4000, Rank: 12}, {ItemID: "a1", TS: nowU, Rank: 2}}},
		Keywords: []store.HotKeyword{
			{ID: "k1", Word: "OpenDB", Kind: "watch"},
			{ID: "k2", Word: "广告", Kind: "block"},
		},
	})
	if len(out) != 2 {
		t.Fatalf("want 2 topics (one blocked, two merged), got %d", len(out))
	}
	top := out[0]
	if !top.CrossPlatform || len(top.Platforms) != 2 || !top.Rising || top.RankDelta != 10 {
		t.Fatalf("top topic: %+v", top)
	}
	if len(top.MatchedKeywords) != 1 || top.IsNew {
		t.Fatalf("keywords=%v new=%v", top.MatchedKeywords, top.IsNew)
	}
	if !out[1].IsNew {
		t.Fatal("an item first seen 10 minutes ago is new")
	}
}

func TestClusterIDSurvivesRepresentativeChange(t *testing.T) {
	nowU := time.Now().Unix()
	link := "https://example.com/story"
	a := item("a", "v2ex", "故事", link, 1, 9000, nowU)
	b := item("b", "juejin", "另一个标题", link, 30, 100, nowU)
	g1 := groupItems([]store.HotItem{a}, nil)
	assignClusterIDs(g1)
	a.ClusterID = g1[0][0].ClusterID
	b.LastRank = 1
	a.LastRank = 30
	for _, items := range [][]store.HotItem{{a, b}, {b, a}} {
		g := groupItems(items, nil)
		changed := assignClusterIDs(g)
		if len(g) != 1 || g[0][0].ClusterID != a.ClusterID || changed["b"] != a.ClusterID {
			t.Fatalf("cluster ID changed: %+v", g)
		}
	}
	// The earliest item left the lists: the topic keeps its ID through the other one.
	b.ClusterID = a.ClusterID
	g := groupItems([]store.HotItem{b}, nil)
	if c := assignClusterIDs(g); len(c) != 0 || g[0][0].ClusterID != a.ClusterID {
		t.Fatalf("ID lost: %+v", g)
	}
	// Split topics must not share one.
	b.CanonicalURL, b.URL = "https://example.com/other", "https://example.com/other"
	g = groupItems([]store.HotItem{a, b}, nil)
	assignClusterIDs(g)
	if len(g) != 2 || g[0][0].ClusterID == g[1][0].ClusterID {
		t.Fatalf("split topics share an ID: %+v", g)
	}
}

func TestGroupItemsMerging(t *testing.T) {
	nowU := time.Now().Unix()
	// y joins x by title; z has y's URL and nothing in common with x.
	x := item("x", "hackernews", "PostgreSQL 18 released async support", "https://a.com/1", 1, 300, nowU)
	y := item("y", "lobsters", "PostgreSQL 18 released async support", "https://b.com/2", 1, 200, nowU)
	z := item("z", "v2ex", "数据库新版本", "https://b.com/2", 1, 100, nowU)
	if g := groupItems([]store.HotItem{z, y, x}, nil); len(g) != 1 {
		t.Fatalf("want one topic, got %d", len(g))
	}
	p := item("p", "hackernews", "Completely English", "https://c.com/1", 1, 300, nowU)
	q := item("q", "zhihu", "完全中文", "https://d.com/1", 1, 200, nowU)
	if g := groupItems([]store.HotItem{p, q}, nil); len(g) != 2 {
		t.Fatal("unrelated items merged")
	}
	if g := groupItems([]store.HotItem{p, q}, map[string]string{"p": "m", "q": "m"}); len(g) != 1 {
		t.Fatal("AI merge ignored")
	}
}

func TestTrends(t *testing.T) {
	nowU := time.Now().Unix()
	var items []store.HotItem
	samples := map[string][]store.HotSample{}
	// Votes only go up: every item gains heat, none moves.
	for i := 1; i <= 20; i++ {
		id := string(rune('a' + i))
		it := item(id, "hackernews", id, "https://x.com/"+id, i, 7200, nowU)
		it.LastHeat = float64(1000 - i*10)
		items = append(items, it)
		samples[id] = []store.HotSample{{ItemID: id, TS: nowU - 3600, Rank: i, Heat: 10}, {ItemID: id, TS: nowU, Rank: i, Heat: it.LastHeat}}
	}
	for id, tr := range computeTrends(items, samples) {
		if tr.rising {
			t.Fatalf("%s is not climbing", id)
		}
	}
	// Positions in a chronological feed say nothing.
	s := item("s", "sspai", "文章", "https://sspai.com/1", 1, 7200, nowU)
	if computeTrends([]store.HotItem{s}, map[string][]store.HotSample{"s": {{TS: nowU - 3600, Rank: 9}}})["s"].rising {
		t.Fatal("chronological source marked as rising")
	}
	// A reference a few minutes old is too young.
	w := item("w", "weibo", "热搜", "https://s.weibo.com/1", 1, 600, nowU)
	if computeTrends([]store.HotItem{w}, map[string][]store.HotSample{"w": {{TS: nowU - 600, Rank: 30}}})["w"].rising {
		t.Fatal("young reference used")
	}
}

func TestNewAndPersistent(t *testing.T) {
	nowU := time.Now().Unix()
	first := item("n", "v2ex", "刚添加的源", "https://v2ex.com/t/1", 1, 60, nowU)
	if out := rank(clusterInput{Items: []store.HotItem{first}, Baseline: map[string]int64{"v2ex": first.FirstSeen}}); out[0].IsNew {
		t.Fatal("the first list of a source is not new")
	}
	stay := item("p", "v2ex", "常驻", "https://v2ex.com/t/2", 1, 30*3600, nowU)
	back := item("q", "v2ex", "去而复返", "https://v2ex.com/t/3", 2, 30*3600, nowU)
	samples := map[string][]store.HotSample{}
	for i := int64(0); i < 20; i++ {
		samples["p"] = append(samples["p"], store.HotSample{TS: nowU - (19-i)*3600, Rank: 1})
	}
	samples["q"] = samples["p"][18:]
	for _, c := range rank(clusterInput{Items: []store.HotItem{stay, back}, Samples: samples}) {
		if want := c.Title == "常驻"; c.Persistent != want {
			t.Fatalf("%s persistent=%v", c.Title, c.Persistent)
		}
	}
}

func testModule(t *testing.T) (*Module, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := New(st)
	r := chi.NewRouter()
	m.Mount(r)
	return m, r
}

func call(t *testing.T, h http.Handler, method, target, body string, want int) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	if rec.Code != want {
		t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body)
	}
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func sample(t *testing.T, m *Module, source string, ts int64, raw ...RawItem) {
	t.Helper()
	items := hotItems(source, raw, ts)
	if err := m.st.UpsertHotItemsAndSamples(items, ts); err != nil {
		t.Fatal(err)
	}
	if err := m.st.RecordHotFetchOK(source, ts, len(items)); err != nil {
		t.Fatal(err)
	}
	m.dropView()
}

func TestSourceIDsArriveUnescaped(t *testing.T) {
	m, h := testModule(t)
	call(t, h, "PUT", "/hot/sources/reddit%3Aprogramming", `{"enabled":false,"sort":3}`, 200)
	for _, sv := range m.resolvedSources() {
		if sv.Config.ID == "reddit:programming" && sv.Config.Enabled {
			t.Fatal("the switch did not reach the source")
		}
		if strings.Contains(sv.Config.ID, "%") {
			t.Fatalf("escaped source ID stored: %s", sv.Config.ID)
		}
	}
	call(t, h, "DELETE", "/hot/sources/reddit%3Aprogramming", "", 400)
	call(t, h, "PUT", "/hot/sources/reddit%3Agolang", `{"enabled":true}`, 200)
	call(t, h, "DELETE", "/hot/sources/reddit%3Agolang", "", 200)
	call(t, h, "PUT", "/hot/sources/nonsense", `{"enabled":true}`, 400)
	call(t, h, "PUT", "/hot/sources/zhihu", `{"enabled":true,"interval_s":30}`, 400)
}

func TestOffListItemsMoveToHistory(t *testing.T) {
	m, h := testModule(t)
	now := time.Now().Unix()
	old := RawItem{Title: "已经下榜的热搜", URL: "https://s.weibo.com/old"}
	stay := RawItem{Title: "还在榜上", URL: "https://s.weibo.com/stay"}
	sample(t, m, "weibo", now-1200, old, stay)
	first, err := m.clusters()
	if err != nil || len(first) != 2 {
		t.Fatalf("%v %v", first, err)
	}
	gone := first[0].ID
	if first[0].Title != old.Title {
		gone = first[1].ID
	}
	sample(t, m, "weibo", now, stay)
	list, _ := m.clusters()
	if len(list) != 1 || list[0].Title != stay.Title {
		t.Fatalf("off-list item still ranked: %+v", list)
	}
	// Its details, search and read mark still work.
	c := call(t, h, "GET", "/hot/cluster/"+gone, "", 200)["cluster"].(map[string]any)
	if c["title"] != old.Title || c["off_list"] != true {
		t.Fatalf("details: %v", c)
	}
	call(t, h, "POST", "/hot/seen", `{"ids":["`+gone+`"]}`, 200)
	hits := call(t, h, "GET", "/hot/search?q="+url.QueryEscape("下榜 热搜"), "", 200)["entries"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["seen"] != true {
		t.Fatalf("search: %v", hits)
	}
	if hits := call(t, h, "GET", "/hot/search?q=%25", "", 200)["entries"].([]any); len(hits) != 0 {
		t.Fatal("% must be literal")
	}
	day := time.Unix(now-1200, 0).Format("2006-01-02")
	if got := call(t, h, "GET", "/hot/history?date="+day, "", 200)["entries"].([]any); len(got) != 2 {
		t.Fatalf("history: %v", got)
	}
	call(t, h, "GET", "/hot/history?date=x", "", 400)
}

func TestSeenFollowsTheTopic(t *testing.T) {
	m, h := testModule(t)
	now := time.Now().Unix()
	link := "https://example.com/story"
	sample(t, m, "v2ex", now-60, RawItem{Title: "故事", URL: link})
	list, _ := m.clusters()
	call(t, h, "POST", "/hot/seen", `{"ids":["`+list[0].ID+`"]}`, 200)
	sample(t, m, "juejin", now, RawItem{Title: "另一个说法", URL: link})
	after, _ := m.clusters()
	if len(after) != 1 || after[0].ID != list[0].ID || !after[0].Seen {
		t.Fatalf("read mark or ID lost: %+v", after)
	}
	if got := call(t, h, "GET", "/hot/aggregate?unseen=1", "", 200)["clusters"].([]any); len(got) != 0 {
		t.Fatalf("unread filter: %v", got)
	}
}

func TestDueSources(t *testing.T) {
	m, _ := testModule(t)
	now := time.Now()
	count := func(all bool) (due map[string]bool, reddit int) {
		due = map[string]bool{}
		for _, sv := range m.dueSources(m.resolvedSources(), now, all) {
			due[sv.Config.ID] = true
			if strings.HasPrefix(sv.Config.ID, "reddit:") {
				reddit++
			}
		}
		return
	}
	due, reddit := count(false)
	if !due["zhihu"] || due["douyin"] || reddit != 1 {
		t.Fatalf("first round: %v", due)
	}
	// A restart must not fetch again what was sampled a minute ago.
	sample(t, m, "zhihu", now.Unix()-60, RawItem{Title: "x", URL: "https://zhihu.com/1"})
	if due, _ := count(false); due["zhihu"] {
		t.Fatal("fresh source due again")
	}
	if due, _ := count(true); !due["zhihu"] {
		t.Fatal("a manual refresh ignores the interval")
	}
	// One rate limit covers every subreddit.
	m.notBefore["reddit"] = now.Add(time.Minute)
	if _, reddit := count(true); reddit != 0 {
		t.Fatal("rate limited source fetched")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchFailuresAreVisible(t *testing.T) {
	m, h := testModule(t)
	code, body := 200, `{"data":[]}`
	m.direct = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": {"120"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	call(t, h, "POST", "/hot/refresh?source=zhihu", "", 502)
	if st, _ := m.st.ListHotSourceStates(); st["zhihu"].LastError == "" || st["zhihu"].LastOKAt != 0 {
		t.Fatalf("an empty list is a failure: %+v", st["zhihu"])
	}
	body = `{"data":[{"target":{"id":9,"title":"标题"},"detail_text":"1 万热度"}]}`
	call(t, h, "POST", "/hot/refresh?source=zhihu", "", 200)
	if st, _ := m.st.ListHotSourceStates(); st["zhihu"].LastError != "" || st["zhihu"].ItemCount != 1 {
		t.Fatalf("recovery: %+v", st["zhihu"])
	}
	code = 429
	call(t, h, "POST", "/hot/refresh?source=zhihu", "", 502)
	call(t, h, "POST", "/hot/refresh?source=zhihu", "", 429)
}

func TestParseRedditRSS(t *testing.T) {
	items, err := parseRedditRSS([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Post</title><link href="https://www.reddit.com/r/x/comments/1/post/"/><content type="html">&lt;a href=&quot;https://blog.example.com/a?x=1&amp;amp;y=2&quot;&gt;[link]&lt;/a&gt;</content></entry></feed>`))
	if err != nil || len(items) != 1 || items[0].URL != "https://blog.example.com/a?x=1&y=2" || items[0].Extra["permalink"] == "" {
		t.Fatalf("%+v %v", items, err)
	}
}

func TestAIHelpers(t *testing.T) {
	g, err := parseMergeGroups("好的：```json\n{\"groups\":[[1,4,99],[4,2],[3],[2,5]]}\n```", 5)
	if err != nil || len(g) != 2 || len(g[0]) != 2 || g[1][0] != 2 {
		t.Fatalf("%v %v", g, err)
	}
	if _, err := parseMergeGroups("无", 5); err == nil {
		t.Fatal("garbage accepted")
	}
	got := linkCitations("甲 [1] 乙 [7] 丙 [2]", []ClusterView{{URL: "https://a.com/x"}, {URL: "javascript:alert(1)"}})
	if got != "甲 [[1]](<https://a.com/x>) 乙  丙 " {
		t.Fatalf("%q", got)
	}
}

func TestSourceParsersAndLifecycle(t *testing.T) {
	lob, err := parseLobstersJSON([]byte(`[{"title":"Go Tips","url":"https://go.dev","score":42,"comment_count":5,"tags":["go"]}]`))
	if err != nil || len(lob) != 1 || lob[0].Heat != 42 {
		t.Fatalf("lobsters parse failed: %+v err=%v", lob, err)
	}
	v2, err := parseV2EXJSON([]byte(`[{"id":1,"title":"V2 Title","url":"https://v2ex.com/t/1","replies":33,"node":{"title":"Go"}}]`))
	if err != nil || len(v2) != 1 || v2[0].Heat != 33 {
		t.Fatalf("v2ex parse failed: %+v err=%v", v2, err)
	}
	zh, err := parseZhihuJSON([]byte(`{"data":[{"target":{"id":99,"title":"知乎热议","excerpt":"详情"},"detail_text":"120 万热度"}]}`))
	if err != nil || len(zh) != 1 || zh[0].Heat != 1200000 {
		t.Fatalf("zhihu parse failed: %+v err=%v", zh, err)
	}
	dh, err := parseDailyHotJSON([]byte(`{"data":[{"title":"IT之家","url":"https://ithome.com/1","hot":"5.2万"}]}`))
	if err != nil || len(dh) != 1 || dh[0].Heat != 52000 {
		t.Fatalf("dailyhot parse failed: %+v err=%v", dh, err)
	}

	dir := t.TempDir()
	c, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, _ := store.Open(filepath.Join(dir, "dashbord.db"), c)
	defer st.Close()
	m := New(st)
	m.Start()
	m.Start()
	m.Stop()
	m.Stop()
	m.Start()
	_ = m.Close()
}
