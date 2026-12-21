package rss

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
)

func openTestRSSStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "rss.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("rss", Migrations()); err != nil {
		t.Fatalf("migrate rss: %v", err)
	}
	return wb, NewStore(wb)
}

func TestRSSModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "rss",
		SampleGETRoute:       "/api/rss/feeds",
		ExpectedCapabilities: []string{"rss.extract_page.v1", "rss.html_to_markdown.v1", "rss.list_articles.v1"},
	})
}

func TestRSSSyncAdapterCompliance(t *testing.T) {
	t.Run("feed", func(t *testing.T) {
		_, stA := openTestRSSStore(t)
		wbB, stB := openTestRSSStore(t)
		const feedURL = "https://example.com/feed.xml"
		var feedID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewRSSAdapter(stA),
			DeviceB:       NewRSSAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				f, err := stA.CreateRSSFeed(RSSFeed{Kind: FeedKindRSS, URL: feedURL, Title: "Example Blog", Folder: "技术"})
				if err != nil {
					t.Fatalf("CreateRSSFeed: %v", err)
				}
				feedID = f.ID
				return "feed", RSSFeedSyncID(FeedKindRSS, feedURL)
			},
			MutateDeviceA: func(t *testing.T) {
				folder := "后端 A"
				if _, err := stA.UpdateRSSFeed(feedID, RSSFeedPatch{Folder: &folder}); err != nil {
					t.Fatalf("UpdateRSSFeed A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				f, _ := stB.FindRSSFeed(FeedKindRSS, feedURL)
				folder := "后端 B"
				if _, err := stB.UpdateRSSFeed(f.ID, RSSFeedPatch{Folder: &folder}); err != nil {
					t.Fatalf("UpdateRSSFeed B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if _, err := stA.DeleteRSSFeed(feedID); err != nil {
					t.Fatalf("DeleteRSSFeed: %v", err)
				}
			},
		})
	})

	t.Run("rule", func(t *testing.T) {
		_, stA := openTestRSSStore(t)
		wbB, stB := openTestRSSStore(t)
		var ruleID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewRSSAdapter(stA),
			DeviceB:       NewRSSAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				r, err := stA.SaveRSSRule(RSSRule{
					Enabled: true,
					Scope:   "all",
					Field:   "title",
					Match:   "contains",
					Pattern: "广告",
					Action:  "read",
				})
				if err != nil {
					t.Fatalf("SaveRSSRule: %v", err)
				}
				ruleID = r.ID
				return "rule", r.ID
			},
			MutateDeviceA: func(t *testing.T) {
				r, _ := stA.GetRSSRule(ruleID)
				r.Pattern = "推广 A"
				if _, err := stA.SaveRSSRule(*r); err != nil {
					t.Fatalf("SaveRSSRule A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				r, _ := stB.GetRSSRule(ruleID)
				r.Pattern = "推广 B"
				if _, err := stB.SaveRSSRule(*r); err != nil {
					t.Fatalf("SaveRSSRule B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteRSSRule(ruleID); err != nil {
					t.Fatalf("DeleteRSSRule: %v", err)
				}
			},
		})
	})
}
