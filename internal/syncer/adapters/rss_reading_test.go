package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	modrss "github.com/tp-life/dashbord/modules/rss"
	"github.com/tp-life/workbench/syncer"
)

// Article highlights and subscription rules across two devices.
func TestRSSSync_AnnotationsAndRules(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Server-B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))
	sync := func() {
		t.Helper()
		for _, d := range []*testDevice{devA, devB, devA, devB} {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	zero := func() {
		t.Helper()
		zeroSync(t, devA, "A")
		zeroSync(t, devB, "B")
	}

	feed, err := devA.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/feed.xml", Title: "Feed"})
	if err != nil {
		t.Fatal(err)
	}
	arts, err := devA.st.RSSStore().UpsertRSSArticles(feed.ID, []modrss.RSSArticle{{GUID: "g1", Title: "文章", URL: "https://example.com/1", Content: "<p>hello world</p>"}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create on A: B gets both, although B never fetched the article (dangling reference).
	an, err := devA.st.RSSStore().CreateRSSAnnotation(arts[0].ID, modrss.RSSAnnotation{Exact: "hello", Suffix: " world", Color: "green", Note: "一"})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := devA.st.RSSStore().SaveRSSRule(modrss.RSSRule{Enabled: true, Scope: "feed", FeedKind: "rss", FeedURL: feed.URL, Pattern: "广告"})
	if err != nil {
		t.Fatal(err)
	}
	sync()
	got, err := devB.st.RSSStore().GetRSSAnnotation(an.ID)
	if err != nil || *got != *an {
		t.Fatalf("annotation on B: %+v err=%v want %+v", got, err, an)
	}
	if r, err := devB.st.RSSStore().GetRSSRule(rule.ID); err != nil || *r != *rule {
		t.Fatalf("rule on B: %+v err=%v want %+v", r, err, rule)
	}
	if hs, _ := devB.st.RSSStore().ListReadingHighlights(modrss.HighlightFilter{}); len(hs) != 1 || hs[0].SourceID != "" {
		t.Fatalf("highlight without its article on B: %+v", hs)
	}
	zero()

	// 2. Edit on B comes back; once B fetches the article, the highlight attaches to it.
	note := "二"
	if _, err := devB.st.RSSStore().UpdateRSSAnnotation(an.ID, modrss.BookAnnotationPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	off := *rule
	off.Enabled = false
	if _, err := devB.st.RSSStore().SaveRSSRule(off); err != nil {
		t.Fatal(err)
	}
	sync()
	if x, _ := devA.st.RSSStore().GetRSSAnnotation(an.ID); x == nil || x.Note != "二" {
		t.Fatalf("edit did not reach A: %+v", x)
	}
	if r, _ := devA.st.RSSStore().GetRSSRule(rule.ID); r == nil || r.Enabled {
		t.Fatalf("rule edit did not reach A: %+v", r)
	}
	feedB, err := devB.st.RSSStore().FindRSSFeed("rss", feed.URL)
	if err != nil {
		t.Fatal(err)
	}
	artsB, err := devB.st.RSSStore().UpsertRSSArticles(feedB.ID, []modrss.RSSArticle{{GUID: "g1", Title: "文章", Content: "<p>hello world</p>"}})
	if err != nil || len(artsB) != 1 {
		t.Fatalf("%v %d", err, len(artsB))
	}
	if l, _ := devB.st.RSSStore().ListRSSAnnotations(artsB[0].ID); len(l) != 1 {
		t.Fatal("highlight not attached to the fetched article")
	}
	zero()

	// 3. Offline concurrency: both edit the same highlight, and each adds one. All converge.
	red, blue := "red", "blue"
	if _, err := devA.st.RSSStore().UpdateRSSAnnotation(an.ID, modrss.BookAnnotationPatch{Color: &red}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.RSSStore().UpdateRSSAnnotation(an.ID, modrss.BookAnnotationPatch{Color: &blue}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.RSSStore().CreateRSSAnnotation(arts[0].ID, modrss.RSSAnnotation{Exact: "world"}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.RSSStore().CreateRSSAnnotation(artsB[0].ID, modrss.RSSAnnotation{Exact: "hello world"}); err != nil {
		t.Fatal(err)
	}
	sync()
	sync()
	la, _ := devA.st.RSSStore().ListRSSAnnotationsForSync()
	lb, _ := devB.st.RSSStore().ListRSSAnnotationsForSync()
	if len(la) != 3 || len(lb) != 3 {
		t.Fatalf("got %d / %d highlights, want 3", len(la), len(lb))
	}
	for i := range la {
		if la[i] != lb[i] {
			t.Fatalf("diverged: %+v / %+v", la[i], lb[i])
		}
	}
	zero()

	// 4. Snapshot round trip onto a fresh device.
	recs, err := newRSSAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", mods)
	if res, err := newRSSAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil || res.Skipped != 0 {
		t.Fatalf("restore: %+v %v", res, err)
	}
	lc, _ := devC.st.RSSStore().ListRSSAnnotationsForSync()
	rc, _ := devC.st.RSSStore().ListRSSRules()
	if len(lc) != 3 || lc[0] != la[0] || len(rc) != 1 || rc[0].Enabled {
		t.Fatalf("restored: %+v %+v", lc, rc)
	}

	// 5. Deletions travel too.
	if err := devB.st.RSSStore().DeleteRSSAnnotation(an.ID); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.RSSStore().DeleteRSSRule(rule.ID); err != nil {
		t.Fatal(err)
	}
	sync()
	if _, err := devA.st.RSSStore().GetRSSAnnotation(an.ID); err == nil {
		t.Fatal("deleted highlight still on A")
	}
	if l, _ := devA.st.RSSStore().ListRSSRules(); len(l) != 0 {
		t.Fatal("deleted rule still on A")
	}
	zero()
}

// A rule's outcome does not depend on the device, and never overrides a state that was synced.
func TestRSSSync_RuleActionsConverge(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "A", mods)
	devB := newTestDevice(t, be, "B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))
	fetch := func(d *testDevice) (*modrss.RSSFeed, modrss.RSSArticle) {
		t.Helper()
		f, err := d.st.RSSStore().FindRSSFeed("rss", "https://example.com/f.xml")
		if err != nil {
			if f, err = d.st.RSSStore().CreateRSSFeed(modrss.RSSFeed{URL: "https://example.com/f.xml", Title: "F"}); err != nil {
				t.Fatal(err)
			}
		}
		at := fixedTime(t, "2026-12-10T08:00:00Z")
		l, err := d.st.RSSStore().UpsertRSSArticles(f.ID, []modrss.RSSArticle{{GUID: "1", Title: "周报", PublishedAt: &at}})
		if err != nil || len(l) != 1 {
			t.Fatalf("%v %d", err, len(l))
		}
		return f, l[0]
	}
	for _, d := range []*testDevice{devA, devB} {
		f, a := fetch(d)
		if ok, err := d.st.RSSStore().ApplyRSSRuleAction(&a, f, false, true); err != nil || !ok {
			t.Fatalf("rule not applied: %v %v", ok, err)
		}
	}
	for _, d := range []*testDevice{devA, devB, devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	zeroSync(t, devA, "A")
	zeroSync(t, devB, "B")

	// The state is known now: running the rule again must not touch it.
	f, _ := devB.st.RSSStore().FindRSSFeed("rss", "https://example.com/f.xml")
	a, err := devB.st.RSSStore().FindRSSArticleByNaturalKey("rss", f.URL, "1")
	if err != nil || !a.Later || a.LaterAt == nil || !a.LaterAt.Equal(fixedTime(t, "2026-12-10T08:00:00Z")) {
		t.Fatalf("later on B: %+v %v", a, err)
	}
	no := false
	if err := devB.st.RSSStore().SetRSSArticleFlags(a.ID, nil, nil, &no); err != nil {
		t.Fatal(err)
	}
	if ok, _ := devB.st.RSSStore().ApplyRSSRuleAction(a, f, false, true); ok {
		t.Fatal("rule overrode the user's choice")
	}
}

func fixedTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
