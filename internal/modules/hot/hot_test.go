package hot

import (
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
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

func TestClusterAndScoreTrendMath(t *testing.T) {
	now := time.Now().UTC()
	nowU := now.Unix()
	url1 := CanonicalizeURL("https://github.com/org/db2")

	items := []store.HotItem{
		{ID: "a1", Source: "hackernews", Title: "OpenDB 2.0 Storage Engine Rewrite", URL: url1, CanonicalURL: url1, FirstSeen: nowU - 7200, LastSeen: nowU, LastRank: 2, LastHeat: 500},
		{ID: "a2", Source: "v2ex", Title: "OpenDB 2.0 存储引擎重写", URL: url1, CanonicalURL: url1, FirstSeen: nowU - 1200, LastSeen: nowU, LastRank: 1, LastHeat: 120},
		{ID: "b1", Source: "weibo", Title: "广告推广内容", URL: "https://weibo.com/ad", CanonicalURL: "https://weibo.com/ad", FirstSeen: nowU - 300, LastSeen: nowU, LastRank: 1},
		{ID: "c1", Source: "zhihu", Title: "Go 并发编程实战", URL: "https://zhihu.com/q/1", CanonicalURL: "https://zhihu.com/q/1", FirstSeen: nowU - 600, LastSeen: nowU, LastRank: 10},
	}
	samples := map[string][]store.HotSample{
		"a1": {
			{ItemID: "a1", TS: nowU - 4000, Rank: 12, Heat: 100},
			{ItemID: "a1", TS: nowU, Rank: 2, Heat: 500},
		},
	}
	keywords := []store.HotKeyword{
		{ID: "k1", Word: "OpenDB", Kind: "watch"},
		{ID: "k2", Word: "广告", Kind: "block"},
	}

	clusters := ClusterAndScore(items, samples, keywords, map[string]bool{}, func(sid string) string { return MetaFor(sid).Category }, now)
	if len(clusters) != 2 {
		t.Fatalf("expected 2 clusters (blocked item filtered, 2 URL-matching items merged), got %d", len(clusters))
	}
	top := clusters[0]
	if !top.CrossPlatform || len(top.Platforms) != 2 {
		t.Fatalf("expected cross-platform top cluster, got %+v", top)
	}
	if !top.Rising || top.RankDelta != 10 {
		t.Fatalf("expected rising delta=10, got rising=%v delta=%d", top.Rising, top.RankDelta)
	}
	if len(top.MatchedKeywords) != 1 || top.MatchedKeywords[0] != "OpenDB" {
		t.Fatalf("expected OpenDB watch keyword match, got %v", top.MatchedKeywords)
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
