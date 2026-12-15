package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

// Article highlights and subscription rules across two devices.
func TestRSSSync_AnnotationsAndRules(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Server-B", mods)
	devA.eng.Register(adapters.NewRSSAdapter(devA.st))
	devB.eng.Register(adapters.NewRSSAdapter(devB.st))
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

	feed, err := devA.st.CreateRSSFeed(store.RSSFeed{URL: "https://example.com/feed.xml", Title: "Feed"})
	if err != nil {
		t.Fatal(err)
	}
	arts, err := devA.st.UpsertRSSArticles(feed.ID, []store.RSSArticle{{GUID: "g1", Title: "文章", URL: "https://example.com/1", Content: "<p>hello world</p>"}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create on A: B gets both, although B never fetched the article (dangling reference).
	an, err := devA.st.CreateRSSAnnotation(arts[0].ID, store.RSSAnnotation{Exact: "hello", Suffix: " world", Color: "green", Note: "一"})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := devA.st.SaveRSSRule(store.RSSRule{Enabled: true, Scope: "feed", FeedKind: "rss", FeedURL: feed.URL, Pattern: "广告"})
	if err != nil {
		t.Fatal(err)
	}
	sync()
	got, err := devB.st.GetRSSAnnotation(an.ID)
	if err != nil || *got != *an {
		t.Fatalf("annotation on B: %+v err=%v want %+v", got, err, an)
	}
	if r, err := devB.st.GetRSSRule(rule.ID); err != nil || *r != *rule {
		t.Fatalf("rule on B: %+v err=%v want %+v", r, err, rule)
	}
	if hs, _ := devB.st.ListReadingHighlights(store.HighlightFilter{}); len(hs) != 1 || hs[0].SourceID != "" {
		t.Fatalf("highlight without its article on B: %+v", hs)
	}
	zero()

	// 2. Edit on B comes back; once B fetches the article, the highlight attaches to it.
	note := "二"
	if _, err := devB.st.UpdateRSSAnnotation(an.ID, store.BookAnnotationPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	off := *rule
	off.Enabled = false
	if _, err := devB.st.SaveRSSRule(off); err != nil {
		t.Fatal(err)
	}
	sync()
	if x, _ := devA.st.GetRSSAnnotation(an.ID); x == nil || x.Note != "二" {
		t.Fatalf("edit did not reach A: %+v", x)
	}
	if r, _ := devA.st.GetRSSRule(rule.ID); r == nil || r.Enabled {
		t.Fatalf("rule edit did not reach A: %+v", r)
	}
	feedB, err := devB.st.FindRSSFeed("rss", feed.URL)
	if err != nil {
		t.Fatal(err)
	}
	artsB, err := devB.st.UpsertRSSArticles(feedB.ID, []store.RSSArticle{{GUID: "g1", Title: "文章", Content: "<p>hello world</p>"}})
	if err != nil || len(artsB) != 1 {
		t.Fatalf("%v %d", err, len(artsB))
	}
	if l, _ := devB.st.ListRSSAnnotations(artsB[0].ID); len(l) != 1 {
		t.Fatal("highlight not attached to the fetched article")
	}
	zero()

	// 3. Offline concurrency: both edit the same highlight, and each adds one. All converge.
	red, blue := "red", "blue"
	if _, err := devA.st.UpdateRSSAnnotation(an.ID, store.BookAnnotationPatch{Color: &red}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.UpdateRSSAnnotation(an.ID, store.BookAnnotationPatch{Color: &blue}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.CreateRSSAnnotation(arts[0].ID, store.RSSAnnotation{Exact: "world"}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.CreateRSSAnnotation(artsB[0].ID, store.RSSAnnotation{Exact: "hello world"}); err != nil {
		t.Fatal(err)
	}
	sync()
	sync()
	la, _ := devA.st.ListRSSAnnotationsForSync()
	lb, _ := devB.st.ListRSSAnnotationsForSync()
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
	recs, err := adapters.NewRSSAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Fresh-C", mods)
	if res, err := adapters.NewRSSAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil || res.Skipped != 0 {
		t.Fatalf("restore: %+v %v", res, err)
	}
	lc, _ := devC.st.ListRSSAnnotationsForSync()
	rc, _ := devC.st.ListRSSRules()
	if len(lc) != 3 || lc[0] != la[0] || len(rc) != 1 || rc[0].Enabled {
		t.Fatalf("restored: %+v %+v", lc, rc)
	}

	// 5. Deletions travel too.
	if err := devB.st.DeleteRSSAnnotation(an.ID); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.DeleteRSSRule(rule.ID); err != nil {
		t.Fatal(err)
	}
	sync()
	if _, err := devA.st.GetRSSAnnotation(an.ID); err == nil {
		t.Fatal("deleted highlight still on A")
	}
	if l, _ := devA.st.ListRSSRules(); len(l) != 0 {
		t.Fatal("deleted rule still on A")
	}
	zero()
}

// A rule's outcome does not depend on the device, and never overrides a state that was synced.
func TestRSSSync_RuleActionsConverge(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{RSS: true}
	devA := newTestDevice(t, be, "A", mods)
	devB := newTestDevice(t, be, "B", mods)
	devA.eng.Register(adapters.NewRSSAdapter(devA.st))
	devB.eng.Register(adapters.NewRSSAdapter(devB.st))
	fetch := func(d *testDevice) (*store.RSSFeed, store.RSSArticle) {
		t.Helper()
		f, err := d.st.FindRSSFeed("rss", "https://example.com/f.xml")
		if err != nil {
			if f, err = d.st.CreateRSSFeed(store.RSSFeed{URL: "https://example.com/f.xml", Title: "F"}); err != nil {
				t.Fatal(err)
			}
		}
		at := fixedTime(t, "2026-12-10T08:00:00Z")
		l, err := d.st.UpsertRSSArticles(f.ID, []store.RSSArticle{{GUID: "1", Title: "周报", PublishedAt: &at}})
		if err != nil || len(l) != 1 {
			t.Fatalf("%v %d", err, len(l))
		}
		return f, l[0]
	}
	for _, d := range []*testDevice{devA, devB} {
		f, a := fetch(d)
		if ok, err := d.st.ApplyRSSRuleAction(&a, f, false, true); err != nil || !ok {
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
	f, _ := devB.st.FindRSSFeed("rss", "https://example.com/f.xml")
	a, err := devB.st.FindRSSArticleByNaturalKey("rss", f.URL, "1")
	if err != nil || !a.Later || a.LaterAt == nil || !a.LaterAt.Equal(fixedTime(t, "2026-12-10T08:00:00Z")) {
		t.Fatalf("later on B: %+v %v", a, err)
	}
	no := false
	if err := devB.st.SetRSSArticleFlags(a.ID, nil, nil, &no); err != nil {
		t.Fatal(err)
	}
	if ok, _ := devB.st.ApplyRSSRuleAction(a, f, false, true); ok {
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
